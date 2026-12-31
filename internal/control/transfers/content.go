package transfers

import (
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// formatDigest names how Go saves the state of SHA-256. A server that does not know a format starts again.
	formatDigest = "go-sha256"

	// finishLimit covers storage that copies every part of a large object to finish it.
	finishLimit = 15 * time.Minute

	storeLimit = 2 * time.Minute

	// clientAway is how long a client may send nothing before the transfer counts as waiting for it.
	clientAway = time.Minute
)

// Part is one part that a client sends.
type Part struct {
	Offset int64

	// Digest is empty only for clients from before parts had one.
	Digest string

	// Strict refuses a part that is not exactly the next one, instead of waiting for its turn or ignoring a repetition.
	Strict bool

	// save records what an origin needs to continue at an offset, together with the part before it.
	save func(ctx context.Context, tx pgx.Tx, offset int64) error
}

// Write accepts one part from the author of a transfer and returns the transfer afterwards.
func (handler *Handler) Write(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	part Part,
) (*Transfer, error) {
	ctx := r.Context()

	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	found, err := handler.possess(ctx, workspace, id)

	if err != nil {
		return nil, err
	}

	if err := handler.confirm(ctx, found); err != nil {
		return nil, err
	}

	if err := ended(found); err != nil {
		return nil, err
	}

	if found.Source.Kind != KindClient {
		return nil, fault.Conflict("transfer_unsupported", "This transfer does not receive its content from a client.")
	}

	// Every part of complete content has arrived, so this is a repetition.
	if found.Verifying() {
		drain(r.Body)

		return found, nil
	}

	size, exists := found.partAt(part.Offset)

	// What arrived straight in storage is recorded only once the store has been asked.
	if part.Strict && found.Route != routeStorage && found.Received != part.Offset {
		return nil, incomplete(found.Received)
	}

	if !exists {
		return nil, missized(value(found.PartSize))
	}

	if r.ContentLength >= 0 && r.ContentLength != size {
		return nil, missized(size)
	}

	if found.Target.Kind == KindAgent {
		err = handler.pass(w, r, found, part, size)
	} else {
		err = handler.store(w, r, found, part, size)
	}

	if err != nil {
		return nil, err
	}

	return find(ctx, handler.pool, workspace, id, false)
}

// pass sends a part to the agent that waits for it.
func (handler *Handler) pass(w http.ResponseWriter, r *http.Request, found *Transfer, part Part, size int64) error {
	ctx := r.Context()

	if err := handler.attend(ctx, found); err != nil {
		return err
	}

	ctx, stop := handler.keep(ctx, claimHold{interval: protocol.RenewInterval, renew: func(ctx context.Context) error {
		return handler.attend(ctx, found)
	}})

	defer stop()

	return handler.carry(ctx, w, r, found, passage{offset: part.Offset, size: size, digest: part.Digest, wait: stallLimit})
}

// attend notes that the client of a transfer is taking part.
func (handler *Handler) attend(ctx context.Context, found *Transfer) error {
	return handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		return attend(ctx, tx, transfer)
	})
}

func attend(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	const statement = `
		UPDATE transfer_ends SET claimed_at = coalesce(claimed_at, clock_timestamp()),
			claimed_until = clock_timestamp() + $2::interval WHERE transfer_id = $1 AND kind = 'client'`

	client, other := &transfer.Source, &transfer.Target

	if client.Kind != KindClient {
		client, other = other, client
	}

	if client.Kind != KindClient {
		return nil
	}

	if _, err := tx.Exec(ctx, statement, transfer.ID, clientAway); err != nil {
		return fmt.Errorf("note client of transfer: %w", err)
	}

	if client.claimed {
		return nil
	}

	client.claimed = true

	if other.Kind == KindAgent {
		if err := notify(ctx, tx, other.Agent); err != nil {
			return err
		}
	}

	return enliven(ctx, tx, transfer)
}

// enliven moves a waiting transfer to running once both ends take part.
func enliven(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	if transfer.State != stateWaiting {
		return nil
	}

	for _, side := range []protocol.TransferSide{protocol.TransferSource, protocol.TransferTarget} {
		if transfer.needs(side) && !transfer.end(side).live() {
			return move(ctx, tx, transfer, stateWaiting, reasonAway)
		}
	}

	return move(ctx, tx, transfer, stateRunning, "")
}

// store writes a part to storage after the parts before it. Until then its body stays unread, which holds the sender.
func (handler *Handler) store(w http.ResponseWriter, r *http.Request, found *Transfer, part Part, size int64) error {
	leave, err := handler.queue(found.ID)

	if err != nil {
		return err
	}

	defer leave()

	ctx := r.Context()
	control := http.NewResponseController(w)
	signal, quit := handler.signals.join(found.ID)

	defer quit()

	var release func()

	defer func() {
		if release != nil {
			release()
		}
	}()

	received := found.Received
	patience := time.Now().Add(stallLimit)

	for {
		_ = control.SetReadDeadline(time.Now().Add(2 * stallLimit))

		if found.Received > part.Offset && (!part.Strict || found.Route != routeStorage) {
			drain(r.Body)

			return nil
		}

		offset := part.Offset

		// Such an object is read back anyway, so its parts need no order.
		if found.Route == routeStorage {
			offset = anywhere
		}

		if offset == anywhere || found.Received == offset {
			// The place is taken only when the part can move, so that waiting parts hold none.
			if release == nil {
				release, err = handler.Occupy(ctx, found.Class, found.Workspace, found.ID)

				if err != nil {
					return handler.starve(ctx, found, err)
				}
			}

			claim, err := handler.reserve(ctx, found, offset)

			if err == nil {
				return handler.receive(w, r, claim, part, size)
			}

			if part.Strict || !isCode(err, codeBusy) {
				return err
			}
		}

		if found.Received != received {
			received, patience = found.Received, time.Now().Add(stallLimit)
		}

		again, err := handler.wait(ctx, signal, patience)

		if err != nil {
			return err
		}

		if !again {
			return busy(time.Second)
		}

		found, err = find(ctx, handler.pool, found.Workspace, found.ID, false)

		if err == nil {
			err = ended(found)
		}

		if err != nil {
			return err
		}
	}
}

// starve shows that a transfer waits for a place, unless another of its parts is moving.
func (handler *Handler) starve(ctx context.Context, found *Transfer, cause error) error {
	if !isCode(cause, "transfer_limit") {
		return cause
	}

	err := handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.State != stateWaiting && (transfer.State != stateRunning || time.Since(transfer.progressed) < slotWait) {
			return nil
		}

		return move(ctx, tx, transfer, stateWaiting, reasonSlot)
	})

	if err != nil {
		return err
	}

	return cause
}

// queue bounds the requests of one transfer that wait at this server.
func (handler *Handler) queue(id uuid.UUID) (func(), error) {
	handler.mutex.Lock()

	defer handler.mutex.Unlock()

	if handler.queues[id] >= max(8, 2*handler.limits.Parts) {
		return nil, busy(time.Second)
	}

	handler.queues[id]++

	return func() {
		handler.mutex.Lock()

		defer handler.mutex.Unlock()

		handler.queues[id]--

		if handler.queues[id] == 0 {
			delete(handler.queues, id)
		}
	}, nil
}

// receive writes a part for which this request holds the claim.
func (handler *Handler) receive(w http.ResponseWriter, r *http.Request, claim *claim, part Part, size int64) error {
	ctx, stop := handler.keep(r.Context(), claim.hold(handler))

	defer stop()

	write := handler.advance

	if claim.transfer.Route == routeStorage {
		write = handler.supplement
	}

	err := write(ctx, w, r, claim, part, size)

	if err != nil {
		handler.release(ctx, claim)
	}

	return err
}

func (handler *Handler) advance(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	claim *claim,
	part Part,
	size int64,
) error {
	const record = `
		INSERT INTO transfer_parts (transfer_id, position, size, digest, tag) VALUES ($1, $2, $3, nullif($4, ''), $5)`

	const extend = `
		UPDATE transfers SET received = received + $2, progress = $3, progress_format = $4, progressed_at = now(),
			rate = $5, expires_at = greatest(expires_at, now() + $6::interval) WHERE id = $1`

	transfer := claim.transfer
	_, store, err := handler.locate(ctx, transfer)

	if err != nil {
		return err
	}

	whole, err := resume(transfer, transfer.Received)

	if err != nil {
		return errors.Join(handler.restart(ctx, claim, false), incomplete(0))
	}

	if transfer.session == nil {
		if err := handler.open(ctx, claim, store); err != nil {
			return err
		}
	}

	started := time.Now()
	tag, err := handler.feed(ctx, w, r, claim, store, part, size, whole)

	if err != nil {
		return err
	}

	progress, err := whole.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return fmt.Errorf("save digest: %w", err)
	}

	// The part is stored, so a client that has just left finds it recorded.
	ctx = context.WithoutCancel(ctx)

	return handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, record, current.ID, part.Offset, size, part.Digest, tag); err != nil {
			return fmt.Errorf("record part: %w", err)
		}

		if part.save != nil {
			if err := part.save(ctx, tx, part.Offset+size); err != nil {
				return err
			}
		}

		speed := smooth(current.rate, size, time.Since(started))

		_, err := tx.Exec(ctx, extend, current.ID, size, progress, formatDigest, speed, handler.limits.Expiry)

		if err != nil {
			return fmt.Errorf("advance transfer: %w", err)
		}

		if err := attend(ctx, tx, current); err != nil {
			return err
		}

		return errors.Join(unclaim(ctx, tx, claim), notify(ctx, tx, current.ID))
	})
}

// feed streams a part from the request to storage. Whole continues the digest of the file, or is nil.
func (handler *Handler) feed(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	claim *claim,
	store asset.Store,
	part Part,
	size int64,
	whole hash.Hash,
) (string, error) {
	limited, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	source := handler.newIntake(limited, w, r, size, part.Digest)
	source.whole, source.permit = whole, claim.valid
	source.watch = time.AfterFunc(2*stallLimit, func() { cancel(errStalled) })

	defer source.watch.Stop()

	tag, err := store.Stream(limited, claim.transfer.piece(part.Offset), size, part.Digest, source)

	// The reason why the part could not be read explains more than what storage made of it.
	if failure := source.close(); failure != nil {
		return "", failure
	}

	if errors.Is(err, asset.ErrSession) {
		return "", errors.Join(handler.restart(ctx, claim, true), incomplete(0))
	}

	if err != nil {
		return "", unavailable(err)
	}

	return tag, nil
}

// piece names the part of an object that begins at an offset.
func (transfer *Transfer) piece(offset int64) asset.Part {
	return asset.Part{
		Key: *transfer.key, Session: value(transfer.session), Number: int(offset / *transfer.PartSize) + 1, Offset: offset,
	}
}

// open begins the upload in storage. The key was recorded with the transfer, so cleanup finds it after a crash.
func (handler *Handler) open(ctx context.Context, claim *claim, store asset.Store) error {
	const record = "UPDATE transfers SET session = $2 WHERE id = $1"

	limited, cancel := context.WithTimeout(ctx, storeLimit)

	defer cancel()

	session, err := store.Begin(limited, *claim.transfer.key)

	if err != nil {
		return unavailable(err)
	}

	claim.transfer.session = &session

	return handler.alter(ctx, claim.transfer.Workspace, claim.transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		_, err := tx.Exec(ctx, record, current.ID, session)

		return err
	})
}

// restart forgets every part, because storage lost them or because a digest cannot be continued without reading them.
func (handler *Handler) restart(ctx context.Context, claim *claim, lost bool) error {
	const forget = `
		UPDATE transfers SET received = 0, progress = NULL, progress_format = NULL,
			session = CASE WHEN $2 THEN NULL ELSE session END WHERE id = $1`

	const remove = "DELETE FROM transfer_parts WHERE transfer_id = $1"

	return handler.alter(ctx, claim.transfer.Workspace, claim.transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, forget, current.ID, lost); err != nil {
			return fmt.Errorf("restart transfer: %w", err)
		}

		if _, err := tx.Exec(ctx, remove, current.ID); err != nil {
			return fmt.Errorf("restart transfer: %w", err)
		}

		return notify(ctx, tx, current.ID)
	})
}

// resume continues the digest of the file, whose state was saved at the offset.
func resume(transfer *Transfer, offset int64) (hash.Hash, error) {
	whole := sha256.New()

	if offset == 0 {
		return whole, nil
	}

	if value(transfer.format) != formatDigest {
		return nil, fmt.Errorf("the digest was saved as %q", value(transfer.format))
	}

	if err := whole.(encoding.BinaryUnmarshaler).UnmarshalBinary(transfer.progress); err != nil {
		return nil, fmt.Errorf("resume digest: %w", err)
	}

	return whole, nil
}

// Complete verifies the content of an upload and publishes it. An agent finishes a file for an instance by itself once
// it knows the digest. Repeating a completion returns the first result.
func (handler *Handler) Complete(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	digest string,
) (*Transfer, error) {
	ctx := r.Context()

	control := http.NewResponseController(w)

	_ = control.SetReadDeadline(time.Time{})
	_ = control.SetWriteDeadline(time.Now().Add(finishLimit + stallLimit))

	found, err := handler.possess(ctx, workspace, id)

	if err != nil {
		return nil, err
	}

	if err := handler.confirm(ctx, found); err != nil {
		return nil, err
	}

	if found.Succeeded() || found.Verifying() {
		return found, nil
	}

	if err := ended(found); err != nil {
		return nil, err
	}

	if found.Target.Kind == KindClient {
		return handler.approve(ctx, found, digest)
	}

	if found.Source.Kind != KindClient {
		return nil, fault.Conflict("transfer_unsupported", "The agents complete this transfer themselves.")
	}

	err = handler.declare(ctx, found, digest)

	if err == nil && found.Target.Kind == KindObject {
		// A proxy or the caller may give up before storage finishes. A repeated request then finds the result.
		err = handler.conclude(context.WithoutCancel(ctx), found)
	}

	if err != nil && !isCode(err, "transfer_ended") {
		return nil, err
	}

	current, failure := find(ctx, handler.pool, workspace, id, false)

	// Another request may have completed the transfer after this one had read it.
	if failure == nil && err != nil && !current.Succeeded() && !current.Verifying() {
		return nil, err
	}

	return current, failure
}

// declare records the digest of the whole file, which may be named once.
func (handler *Handler) declare(ctx context.Context, found *Transfer, digest string) error {
	const record = "UPDATE transfers SET digest = $2 WHERE id = $1"

	if digest == "" && found.Digest == nil {
		return fault.Invalid("The digest of the whole file is required.").Detailed(map[string]any{"field": "digest"})
	}

	if found.Digest != nil {
		if digest != "" && digest != *found.Digest {
			return fault.Invalid("The transfer was declared with another digest.").Detailed(map[string]any{"field": "digest"})
		}

		return nil
	}

	return handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		if transfer.Digest != nil && *transfer.Digest != digest {
			return fault.Invalid("The transfer was declared with another digest.").Detailed(map[string]any{"field": "digest"})
		}

		if _, err := tx.Exec(ctx, record, transfer.ID, digest); err != nil {
			return fmt.Errorf("declare digest: %w", err)
		}

		found.Digest = &digest

		if transfer.Target.Kind == KindAgent {
			if err := notify(ctx, tx, transfer.Target.Agent); err != nil {
				return err
			}
		}

		return notify(ctx, tx, transfer.ID)
	})
}

// conclude verifies an object and hands it to its publisher.
func (handler *Handler) conclude(ctx context.Context, found *Transfer) error {
	const record = "UPDATE transfers SET calculated = $2 WHERE id = $1"

	if found.Route == routeStorage {
		return handler.assemble(ctx, found)
	}

	if !found.complete() {
		return incomplete(found.Received)
	}

	publisher, store, err := handler.locate(ctx, found)

	if err != nil {
		return err
	}

	whole, err := resume(found, found.Received)

	if err != nil {
		claim, failure := handler.reserve(ctx, found, found.Received)

		if failure != nil {
			return failure
		}

		return errors.Join(handler.restart(ctx, claim, false), incomplete(0))
	}

	calculated := hex.EncodeToString(whole.Sum(nil))

	if calculated != *found.Digest {
		return handler.reject(ctx, found, calculated)
	}

	claim, err := handler.reserve(ctx, found, found.Received)

	if err != nil {
		return err
	}

	ctx, stop := handler.keep(ctx, claim.hold(handler))

	defer stop()

	err = handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := claim.check(transfer); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, record, transfer.ID, calculated); err != nil {
			return fmt.Errorf("record digest: %w", err)
		}

		return move(ctx, tx, transfer, stateVerifying, "")
	})

	if err == nil {
		err = handler.deliver(ctx, claim, publisher, store)
	}

	if err != nil {
		handler.release(ctx, claim)
	}

	if withdrawn(err) {
		return handler.confirm(ctx, found)
	}

	return err
}

// reject ends a transfer whose content is not what its author declared, because no further part could correct it.
func (handler *Handler) reject(ctx context.Context, found *Transfer, calculated string) error {
	err := handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		return mismatch(ctx, tx, transfer, calculated)
	})

	if err != nil {
		return err
	}

	return fault.Unprocessable(
		"digest_mismatch", "The received content does not have the declared digest. Start again.",
	)
}

func mismatch(ctx context.Context, tx pgx.Tx, transfer *Transfer, calculated string) error {
	const record = "UPDATE transfers SET calculated = $2 WHERE id = $1"

	if _, err := tx.Exec(ctx, record, transfer.ID, calculated); err != nil {
		return fmt.Errorf("record digest: %w", err)
	}

	return finish(ctx, tx, transfer, stateFailed, "digest_mismatch")
}

func (handler *Handler) deliver(ctx context.Context, claim *claim, publisher Publisher, store asset.Store) error {
	const adopt = "UPDATE transfers SET object_key = NULL WHERE id = $1"

	transfer := claim.transfer

	// The sender has transferred every byte, so using content the workspace already had tells them nothing.
	known, err := publisher.Present(ctx, handler.pool, transfer)

	if err != nil {
		return err
	}

	for {
		if !known {
			if err := handler.seal(ctx, transfer, store); err != nil {
				return err
			}
		}

		err := handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, current *Transfer) error {
			if err := claim.check(current); err != nil {
				return err
			}

			if err := handler.authorise(ctx, tx, current); err != nil {
				return err
			}

			adopted, err := publisher.Publish(ctx, tx, current, !known)

			if err != nil {
				return err
			}

			if adopted {
				if _, err := tx.Exec(ctx, adopt, current.ID); err != nil {
					return fmt.Errorf("release object: %w", err)
				}
			}

			return errors.Join(unclaim(ctx, tx, claim), finish(ctx, tx, current, stateSucceeded, ""))
		})

		if !errors.Is(err, ErrReplaced) {
			return err
		}

		if !known {
			return contested()
		}

		known = false
	}
}

func (handler *Handler) seal(ctx context.Context, transfer *Transfer, store asset.Store) error {
	const list = "SELECT tag FROM transfer_parts WHERE transfer_id = $1 ORDER BY position"

	tags, err := collect(ctx, handler.pool, pgx.RowTo[string], list, transfer.ID)

	if err != nil {
		return err
	}

	limited, cancel := context.WithTimeout(ctx, finishLimit)

	defer cancel()

	err = store.Finish(limited, asset.Whole{
		Key: *transfer.key, Session: value(transfer.session), Tags: tags, Size: *transfer.Size,
	})

	if err != nil {
		return unavailable(err)
	}

	return nil
}

// smooth returns the recent speed in bytes for each second.
func smooth(before int64, size int64, elapsed time.Duration) int64 {
	current := int64(float64(size) / max(elapsed.Seconds(), 0.001))

	if before == 0 {
		return current
	}

	return (before*2 + current) / 3
}

func incomplete(received int64) error {
	return fault.Conflict("transfer_incomplete", "Send the parts that the transfer has not received.").
		Detailed(map[string]any{"received": received})
}

func unavailable(err error) error {
	var known *fault.Error

	if errors.As(err, &known) {
		return err
	}

	return fault.Unavailable("storage_unavailable", "Storage could not complete the request. Try again.", err)
}
