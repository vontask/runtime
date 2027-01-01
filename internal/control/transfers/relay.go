package transfers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/replica"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// holdLimit caps a request that waits below the idle timeouts of ordinary proxies.
	holdLimit = 30 * time.Second

	codeUnwanted = "part_unwanted"
)

// fresh is true for a waiting receiver whose request has not run out yet.
const fresh = "requested_at > clock_timestamp() - interval '30 seconds'"

// desk is a receiver that waits at this server for one part.
type desk struct {
	transfer uuid.UUID

	offset int64

	token uuid.UUID

	arrival chan *parcel

	left chan struct{}
}

// parcel hands the body of the sender's request to the receiver's. The result reports how that went.
type parcel struct {
	body *intake

	result chan error
}

// passage is a part on its way from a sender to whoever waits for it.
type passage struct {
	offset int64

	size int64

	digest string

	// wait is how long the sender waits for a receiver.
	wait time.Duration
}

// summon asks the sender for a part, which then arrives at the desk. The caller dismisses the desk in the end.
func (handler *Handler) summon(ctx context.Context, found *Transfer, offset int64) (*desk, error) {
	waiting := &desk{
		transfer: found.ID, offset: offset, token: uuid.New(), arrival: make(chan *parcel), left: make(chan struct{}),
	}

	handler.mutex.Lock()

	handler.desks[waiting.token] = waiting

	handler.mutex.Unlock()

	if err := handler.request(ctx, waiting, true); err != nil {
		handler.dismiss(ctx, waiting)

		return nil, err
	}

	return waiting, nil
}

// request records that a desk waits, or that it still does. Only a first request takes the place of another desk.
func (handler *Handler) request(ctx context.Context, waiting *desk, first bool) error {
	const statement = `
		INSERT INTO transfer_relays (transfer_id, position, token, address) VALUES ($1, $2, $3, $4)
		ON CONFLICT (transfer_id, position) DO UPDATE SET token = $3, address = $4, requested_at = clock_timestamp()
			WHERE $5 OR transfer_relays.token = $3 OR NOT transfer_relays.` + fresh

	return pgx.BeginFunc(ctx, handler.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, statement, waiting.transfer, waiting.offset, waiting.token, handler.address, first)

		if err != nil {
			return fmt.Errorf("request part: %w", err)
		}

		if err := notify(ctx, tx, waiting.transfer); err != nil {
			return err
		}

		return notifySource(ctx, tx, waiting.transfer)
	})
}

// notifySource wakes the agent of the source end, so that it claims a part request without waiting for its next poll.
func notifySource(ctx context.Context, tx pgx.Tx, transfer uuid.UUID) error {
	const statement = "SELECT agent_id FROM transfer_ends WHERE transfer_id = $1 AND side = 'source' AND kind = 'agent'"

	var agent *uuid.UUID

	err := tx.QueryRow(ctx, statement, transfer).Scan(&agent)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("find source agent: %w", err)
	}

	if agent == nil {
		return nil
	}

	return notify(ctx, tx, *agent)
}

func (handler *Handler) dismiss(ctx context.Context, waiting *desk) {
	const statement = "DELETE FROM transfer_relays WHERE transfer_id = $1 AND position = $2 AND token = $3"

	handler.mutex.Lock()

	delete(handler.desks, waiting.token)

	handler.mutex.Unlock()

	close(waiting.left)

	ctx = context.WithoutCancel(ctx)

	if _, err := handler.pool.Exec(ctx, statement, waiting.transfer, waiting.offset, waiting.token); err != nil {
		handler.logger.WarnContext(ctx, "A request for a part could not be withdrawn.", "error", err)
	}
}

// accept holds the request of a receiver until the part arrives, and answers with it.
func (handler *Handler) accept(w http.ResponseWriter, r *http.Request, found *Transfer, offset int64) error {
	size, exists := found.partAt(offset)

	if !exists {
		return missized(value(found.PartSize))
	}

	ctx := r.Context()
	waiting, err := handler.summon(ctx, found, offset)

	if err != nil {
		return err
	}

	defer handler.dismiss(ctx, waiting)

	timer := time.NewTimer(holdLimit)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-handler.closing:
	case <-timer.C:
	case parcel := <-waiting.arrival:
		forward(w, parcel, size)

		return nil
	}

	w.WriteHeader(http.StatusNoContent)

	return nil
}

// forward copies a part from one connection to another. The response breaks off when the part is wrong, because the
// intake hands out the last bytes only after it has verified all of them.
func forward(w http.ResponseWriter, parcel *parcel, size int64) {
	control := http.NewResponseController(w)
	header := w.Header()

	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.FormatInt(size, 10))
	header.Set("Cache-Control", "no-store")
	header.Set(protocol.HeaderDigest, protocol.FormatDigest(parcel.body.expected))

	w.WriteHeader(http.StatusOK)

	// A client repeats a request by itself when the connection ends without any answer, and would never hear of damage.
	_ = control.Flush()

	buffer := make([]byte, bufferSize)

	for {
		count, err := parcel.body.Read(buffer)

		if count > 0 {
			_ = control.SetWriteDeadline(time.Now().Add(stallLimit))

			if _, failure := w.Write(buffer[:count]); failure != nil {
				parcel.result <- unwanted()

				panic(http.ErrAbortHandler)
			}
		}

		if errors.Is(err, io.EOF) {
			// The sender hears of success only after the last byte has left this server.
			if err := control.Flush(); err != nil {
				parcel.result <- unwanted()

				panic(http.ErrAbortHandler)
			}

			parcel.result <- nil

			return
		}

		if err != nil {
			parcel.result <- err

			panic(http.ErrAbortHandler)
		}
	}
}

// carry sends the body of a request to the receiver that waits for the part, wherever that is.
func (handler *Handler) carry(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	found *Transfer,
	passage passage,
) error {
	const locate = "SELECT token, address FROM transfer_relays WHERE transfer_id = $1 AND position = $2 AND " + fresh

	const take = "DELETE FROM transfer_relays WHERE transfer_id = $1 AND position = $2 AND token = $3"

	leave, err := handler.queue(found.ID)

	if err != nil {
		return err
	}

	defer leave()

	signal, quit := handler.signals.join(found.ID)

	defer quit()

	control := http.NewResponseController(w)
	deadline := time.Now().Add(passage.wait)

	for {
		// The body stays unread until somebody wants it, which holds the sender.
		_ = control.SetReadDeadline(time.Now().Add(2 * stallLimit))

		var token uuid.UUID
		var address string

		err := handler.pool.QueryRow(ctx, locate, found.ID, passage.offset).Scan(&token, &address)

		if err == nil {
			release, err := handler.Occupy(ctx, found.Class, found.Workspace, found.ID)

			if err != nil {
				return handler.starve(ctx, found, err)
			}

			defer release()

			taken, err := handler.pool.Exec(ctx, take, found.ID, passage.offset, token)

			if err != nil {
				return fmt.Errorf("take request for part: %w", err)
			}

			if taken.RowsAffected() == 0 {
				return unwanted()
			}

			return handler.dispatch(ctx, w, r, found, passage, token, address)
		}

		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("find receiver of part: %w", err)
		}

		held, err := handler.held(ctx, found, passage.offset)

		if err != nil {
			return err
		}

		if held {
			drain(r.Body)

			return nil
		}

		again, err := handler.wait(ctx, signal, deadline)

		if err != nil {
			return err
		}

		if !again {
			return unwanted()
		}
	}
}

// held reports whether the receiver already has a part, in which case sending it again has succeeded.
func (handler *Handler) held(ctx context.Context, found *Transfer, offset int64) (bool, error) {
	current, err := find(ctx, handler.pool, found.Workspace, found.ID, false)

	if err != nil {
		return false, err
	}

	if err := ended(current); err != nil {
		return false, err
	}

	for _, span := range current.spans {
		if offset >= span.Offset && offset < span.Offset+span.Size {
			return true, nil
		}
	}

	return false, nil
}

func (handler *Handler) dispatch(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	found *Transfer,
	passage passage,
	token uuid.UUID,
	address string,
) error {
	body := handler.newIntake(ctx, w, r, passage.size, passage.digest)

	handler.mutex.Lock()

	waiting := handler.desks[token]

	handler.mutex.Unlock()

	if waiting != nil {
		return waiting.receive(ctx, body)
	}

	if address == "" || address == handler.address {
		return fault.Unavailable("relay_elsewhere", "Another server holds the receiver of this part. Try again.", nil)
	}

	return handler.transmit(ctx, found, passage, token, address, body)
}

func (desk *desk) receive(ctx context.Context, body *intake) error {
	parcel := &parcel{body: body, result: make(chan error, 1)}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-desk.left:
		return unwanted()
	case desk.arrival <- parcel:
	}

	// The body belongs to this request, so nobody may still read it when the request ends.
	select {
	case <-ctx.Done():
		_ = body.close()

		<-parcel.result //nolint:errcheck // Why the receiver stopped no longer matters, only that it has.

		return ctx.Err()
	case err := <-parcel.result:
		_ = body.close()

		return err
	}
}

// transmit passes a part on to the server that holds the receiver.
func (handler *Handler) transmit(
	ctx context.Context,
	found *Transfer,
	passage passage,
	token uuid.UUID,
	address string,
	body *intake,
) error {
	proof, err := handler.signer.Sign(found.ID, token)

	if err != nil {
		return err
	}

	path := fmt.Sprintf("%s%s/%s/parts/%d", address, PathReplica, found.ID, passage.offset)
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, path, struct{ io.Reader }{body})

	if err != nil {
		return fmt.Errorf("address server: %w", err)
	}

	request.ContentLength = passage.size

	request.Header.Set(replica.Header, proof)
	request.Header.Set(protocol.HeaderDigest, protocol.FormatDigest(passage.digest))

	response, err := handler.client.Do(request)

	if response != nil {
		defer response.Body.Close()
	}

	// Why the part could not be read explains more than what the other server made of it.
	if failure := body.close(); failure != nil {
		return failure
	}

	if err != nil {
		return fault.Unavailable("relay_elsewhere", "The server that holds the receiver cannot be reached. Try again.", err)
	}

	if response.StatusCode == http.StatusNoContent {
		return nil
	}

	var refused struct {
		Error struct {
			Code string `json:"code"`

			Message string `json:"message"`
		} `json:"error"`
	}

	err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&refused)

	// An answer from anything but the other server says nothing about the part.
	if err != nil || refused.Error.Code == "" || response.StatusCode == http.StatusUnauthorized {
		return fault.Unavailable("relay_elsewhere", "The server that holds the receiver cannot be used. Try again.", err)
	}

	return fault.New(response.StatusCode, refused.Error.Code, refused.Error.Message)
}

// ServeReplica accepts a part from another server, which has authorised its sender, for a receiver that waits here.
func (handler *Handler) ServeReplica(w http.ResponseWriter, r *http.Request) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	if err := handler.serveReplica(w, r); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) serveReplica(w http.ResponseWriter, r *http.Request) error {
	id, token, err := handler.signer.Verify(r.Header.Get(replica.Header))

	if err != nil {
		return err
	}

	digest, err := protocol.ParseDigest(r.Header.Get(protocol.HeaderDigest))

	if err != nil || r.ContentLength <= 0 || r.PathValue("id") != id.String() {
		return fault.Invalid("The part is not described.")
	}

	handler.mutex.Lock()

	waiting := handler.desks[token]

	handler.mutex.Unlock()

	if waiting == nil || waiting.transfer != id {
		return unwanted()
	}

	return waiting.receive(r.Context(), handler.newIntake(r.Context(), w, r, r.ContentLength, digest))
}

func unwanted() error {
	return fault.Conflict(codeUnwanted, "Nobody waits for this part at present. Ask which parts are wanted.")
}
