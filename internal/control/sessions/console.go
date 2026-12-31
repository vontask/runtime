package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	consoleLifetime = 12 * time.Hour

	// requestLifetime bounds a session that serves one short request.
	requestLifetime = time.Minute

	lineDefault = 200

	// commandLimit is in bytes, which the contract cannot express.
	commandLimit = 4096

	// pulseInterval keeps proxies from closing a console that has nothing to say.
	pulseInterval = 15 * time.Second

	writeTimeout = 15 * time.Second
)

// StreamConsole follows the output of an application.
func (handler *Handler) StreamConsole(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.StreamConsoleParams,
) {
	// The server's read deadline would otherwise end the request. A connection without deadlines needs none.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})

	ctx := r.Context()
	request := protocol.ConsoleRequest{Tail: optional(params.Tail, lineDefault), Follow: true}

	if params.LastEventID != nil && *params.LastEventID != "" {
		position, err := strconv.ParseInt(*params.LastEventID, 10, 64)

		if err != nil {
			httpapi.Fail(w, r, fault.Invalid("The value of Last-Event-ID is not valid."))

			return
		}

		request.After = &position
	}

	admitted, err := handler.admit(ctx, workspace, instance, access.ConsoleRead)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	opened, first, err := handler.listen(r, admitted, consoleLifetime, request)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	defer opened.Close()

	entry := audit.Record{Action: "console.opened", Kind: "console"}

	if err := handler.record(ctx, admitted, entry); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Accel-Buffering", "no")

	w.WriteHeader(http.StatusOK)

	reason := handler.follow(w, opened, first)

	if ctx.Err() != nil {
		reason = nil
	}

	handler.conclude(ctx, admitted, reason)
}

// listen opens a console and returns its first message, so that a refusal can still be an ordinary response.
func (handler *Handler) listen(
	r *http.Request,
	admitted visit,
	lifetime time.Duration,
	request protocol.ConsoleRequest,
) (*passage, protocol.Output, error) {
	var first protocol.Output

	opened, err := handler.open(r, admitted, lifetime, protocol.Session{
		Access: protocol.AccessConsoleRead, Console: &request,
	})

	if err != nil {
		return nil, first, err
	}

	err = opened.Finish()

	if err == nil {
		err = channel.ReadMessage(opened, &first)
	}

	if err != nil {
		err = opened.explain(err)

		opened.Close()

		return nil, first, err
	}

	return opened, first, nil
}

// follow sends output until the session ends. It returns nil when the client left.
func (handler *Handler) follow(w http.ResponseWriter, opened *passage, output protocol.Output) *fault.Error {
	arrived := make(chan protocol.Output)
	failed := make(chan error, 1)

	// The caller closes the passage, which ends this goroutine.
	go func() {
		for {
			var next protocol.Output

			if err := channel.ReadMessage(opened, &next); err != nil {
				failed <- err

				return
			}

			select {
			case arrived <- next:
			case <-opened.ctx.Done():
				return
			}
		}
	}()

	pulse := time.NewTicker(pulseInterval)

	defer pulse.Stop()

	if send(w, output) != nil {
		return nil
	}

	for {
		var err error

		select {
		case output = <-arrived:
			err = send(w, output)
		case <-pulse.C:
			err = transmit(w, []byte(": still open\n\n"))
		case failure := <-failed:
			return finish(w, opened, failure)
		case <-opened.ctx.Done():
			return finish(w, opened, opened.ctx.Err())
		}

		if err != nil {
			return nil
		}
	}
}

// finish tells the client why the stream ends.
func finish(w http.ResponseWriter, opened *passage, err error) *fault.Error {
	var reason *fault.Error

	if !errors.As(opened.explain(err), &reason) {
		reason = &fault.Error{Code: codeLost, Message: "The connection to the agent was lost."}
	}

	content, err := json.Marshal(generated.SessionEnd{Code: reason.Code, Message: reason.Message})

	if err == nil {
		_ = transmit(w, fmt.Appendf(nil, "event: end\ndata: %s\n\n", content))
	}

	return reason
}

func (handler *Handler) conclude(ctx context.Context, admitted visit, reason *fault.Error) {
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)

	defer cancel()

	entry := audit.Record{Action: "console.closed", Kind: "console", Details: map[string]any{"reason": "client_closed"}}

	if reason != nil {
		entry.Details["reason"] = reason.Code
	}

	if err := handler.record(limited, admitted, entry); err != nil {
		handler.Logger.ErrorContext(
			limited, "The end of a console session could not be audited.", "session", admitted.id, "error", err,
		)
	}
}

func send(w http.ResponseWriter, output protocol.Output) error {
	content, err := json.Marshal(describeOutput(output))

	if err != nil {
		return err
	}

	var message bytes.Buffer

	fmt.Fprintf(&message, "id: %d\nevent: output\ndata: %s\n\n", output.Next, content)

	return transmit(w, message.Bytes())
}

func transmit(w http.ResponseWriter, message []byte) error {
	control := http.NewResponseController(w)

	// A writer without deadlines needs none.
	_ = control.SetWriteDeadline(time.Now().Add(writeTimeout))

	if _, err := w.Write(message); err != nil {
		return err
	}

	return control.Flush()
}

// ReadConsole returns stored output.
func (handler *Handler) ReadConsole(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
	params generated.ReadConsoleParams,
) {
	output, err := handler.recall(r, workspace, instance, protocol.ConsoleRequest{
		Before: params.Before, Tail: optional(params.Limit, lineDefault), Search: optional(params.Search, ""),
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, describeOutput(output))
}

func (handler *Handler) recall(
	r *http.Request,
	workspace uuid.UUID,
	instance uuid.UUID,
	request protocol.ConsoleRequest,
) (protocol.Output, error) {
	admitted, err := handler.admit(r.Context(), workspace, instance, access.ConsoleRead)

	if err != nil {
		return protocol.Output{}, err
	}

	opened, output, err := handler.listen(r, admitted, requestLifetime, request)

	if err != nil {
		return protocol.Output{}, err
	}

	defer opened.Close()

	entry := audit.Record{
		Action: "console.history_read", Kind: "console", Details: map[string]any{"searched": request.Search != ""},
	}

	return output, handler.record(r.Context(), admitted, entry)
}

// SendConsoleCommand passes one line on to an application. Its text must never reach a log, an error, or a record.
func (handler *Handler) SendConsoleCommand(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	instance generated.InstancePath,
) {
	var body generated.ConsoleCommand

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.command(r, workspace, instance, body.Command); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// internalSessionKey marks a session opened by background work rather than by an HTTP request. Its permissions are
// still rechecked while it is open, but there is no caller credential to authenticate again.
type internalSessionKey struct{}

// SendCommand passes one line to an application through the ordinary console command mechanism, in the name of the
// principal in the context. It is used by workflow steps and other background work.
func (handler *Handler) SendCommand(ctx context.Context, workspace uuid.UUID, instance uuid.UUID, line string) error {
	ctx = context.WithValue(ctx, internalSessionKey{}, true)
	request := (&http.Request{Header: make(http.Header)}).WithContext(ctx)

	return handler.command(request, workspace, instance, line)
}

func (handler *Handler) command(r *http.Request, workspace uuid.UUID, instance uuid.UUID, line string) error {
	admitted, err := handler.admit(r.Context(), workspace, instance, access.ConsoleWrite)

	if err != nil {
		return err
	}

	if len(line) > commandLimit || bytes.ContainsAny([]byte(line), "\r\n\x00") {
		return fault.Invalid("A command is one line of at most 4,096 bytes.")
	}

	// The record comes first, so no command reaches an application without one.
	entry := audit.Record{Action: "console.command_sent", Kind: "console"}

	if err := handler.record(r.Context(), admitted, entry); err != nil {
		return err
	}

	opened, err := handler.open(r, admitted, requestLifetime, protocol.Session{
		Access: protocol.AccessConsoleWrite, Console: &protocol.ConsoleRequest{Command: line},
	})

	if err != nil {
		return err
	}

	defer opened.Close()

	var reply struct{}

	err = opened.Finish()

	if err == nil {
		err = channel.ReadMessage(opened, &reply)
	}

	if err != nil {
		return opened.explain(err)
	}

	return nil
}

func describeOutput(output protocol.Output) generated.ConsoleOutput {
	lines := make([]generated.ConsoleLine, len(output.Lines))

	for index, line := range output.Lines {
		lines[index] = generated.ConsoleLine{
			Position: line.Position, At: line.At, Stream: generated.ConsoleStdout, Text: line.Text, Dropped: line.Dropped,
		}

		if line.Stream == "stderr" {
			lines[index].Stream = generated.ConsoleStderr
		}
	}

	return generated.ConsoleOutput{Lines: lines, Next: output.Next, Lost: output.Lost, Earlier: output.Earlier}
}

func optional[Value any](value *Value, fallback Value) Value {
	if value == nil {
		return fallback
	}

	return *value
}
