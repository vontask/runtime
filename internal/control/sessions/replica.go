package sessions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/replica"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const replicaPurpose = "vontask runtime replica sessions v1"

// forward opens the session through the server that holds the agent's channel. Each session has a connection of its
// own, so a stalled one cannot hold up another.
func (exchange *Exchange) forward(
	ctx context.Context,
	address string,
	agent uuid.UUID,
	connection uuid.UUID,
	session protocol.Session,
) (*channel.Stream, error) {
	proof, err := exchange.signer.Sign(agent, connection)

	if err != nil {
		return nil, err
	}

	limited, cancel := context.WithTimeout(ctx, dialTimeout)

	defer cancel()

	socket, err := channel.Dial(limited, address+PathReplica, exchange.client, http.Header{replica.Header: {proof}})

	if err != nil {
		return nil, unreachable(fmt.Errorf("reach the server that holds the agent's channel: %w", err))
	}

	if !exchange.begin() {
		_ = socket.CloseNow()

		return nil, stopping()
	}

	link := channel.New(socket, 1, exchange.budget, nil)

	go func() {
		defer exchange.working.Done()

		_ = link.Run(ctx)
	}()

	stream, err := link.Open(ctx, session)

	if err != nil {
		link.Close()

		return nil, err
	}

	context.AfterFunc(stream.Context(), link.Close)

	return stream, nil
}

// ServeReplica passes sessions from another server on to an agent. The other server has authorised and audited them.
func (exchange *Exchange) ServeReplica(w http.ResponseWriter, r *http.Request) {
	agent, connection, err := exchange.signer.Verify(r.Header.Get(replica.Header))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	line := exchange.lookup(agent, connection)

	if line == nil {
		httpapi.Fail(w, r, unreachable(nil))

		return
	}

	if !exchange.begin() {
		httpapi.Fail(w, r, stopping())

		return
	}

	defer exchange.working.Done()

	socket, err := channel.Accept(w, r)

	if err != nil {
		return
	}

	link := channel.New(socket, 1, exchange.budget, func(near *channel.Stream) {
		var session protocol.Session

		if near.Opening(&session) != nil || session.AgentID != agent.String() {
			near.End("session_failed", "The session is not valid.")

			return
		}

		far, err := line.link.Open(near.Context(), session)

		if err != nil {
			endBoth(err, near)

			return
		}

		defer far.Close()

		connect(near, far)
	})

	// The agent's channel closes when this server stops, which must end this connection too.
	go func() {
		select {
		case <-line.link.Done():
			link.Close()
		case <-link.Done():
		}
	}()

	_ = link.Run(r.Context())
}

// connect copies in both directions until each side has finished or one of them fails.
func connect(near *channel.Stream, far *channel.Stream) {
	var copying sync.WaitGroup

	copying.Go(func() { relay(far, near) })

	relay(near, far)

	copying.Wait()
}

func relay(target *channel.Stream, source *channel.Stream) {
	_, err := io.Copy(target, source)

	switch {
	case err == nil:
		_ = target.Finish()
	case errors.Is(err, io.ErrClosedPipe):
		// The target has answered without reading everything. Its answer may still be on its way.
	default:
		endBoth(err, target, source)
	}
}

// endBoth passes the reason for a failure on in every direction.
func endBoth(err error, streams ...*channel.Stream) {
	reason := &channel.Fault{Code: codeLost, Message: "The connection to the agent was lost."}

	errors.As(err, &reason)

	for _, stream := range streams {
		stream.EndDetailed(reason.Code, reason.Message, reason.Details)
	}
}
