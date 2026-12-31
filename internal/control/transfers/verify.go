package transfers

import (
	"context"
	"encoding"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
)

const (
	// verifiers is how many objects one server reads back at once.
	verifiers = 2

	// verifyClass comes after everything that somebody waits for.
	verifyClass = 3

	verifyInterval = 5 * time.Second

	// verifyRetry is how long a verification rests after a failure, which is usually one of the store.
	verifyRetry = 30 * time.Second

	saveInterval = 2 * time.Second

	// segmentSize is what one place in the queue is good for, so that a large object lets others in between.
	segmentSize = 16 << 20
)

// verify reads back objects that clients sent straight to storage, one after the other, until the context ends.
func (handler *Handler) verify(ctx context.Context) {
	ticker := time.NewTicker(verifyInterval)

	defer ticker.Stop()

	for ctx.Err() == nil {
		found, err := handler.pick(ctx)

		if err == nil && found != nil {
			err = handler.inspect(ctx, found)
		}

		if err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "An uploaded object could not be verified yet.", "error", err)
		}

		if err == nil && found != nil {
			continue
		}

		select {
		case <-ctx.Done():
		case <-handler.arrivals:
		case <-ticker.C:
		}
	}
}

// pick returns an object that nobody is verifying, or nil. A server that disappears leaves a claim that lapses.
func (handler *Handler) pick(ctx context.Context) (*Transfer, error) {
	const statement = `
		SELECT t.id, t.workspace_id FROM transfers t JOIN transfer_ends e ON e.transfer_id = t.id AND e.side = 'target'
		WHERE t.state = 'verifying' AND t.verified IS NOT NULL
			AND (e.claimed_until IS NULL OR e.claimed_until < clock_timestamp())
			AND (e.retry_at IS NULL OR e.retry_at < clock_timestamp())
		ORDER BY e.retry_at NULLS FIRST, t.id LIMIT 1`

	found, err := collect(ctx, handler.pool, scanReference, statement)

	if err != nil || len(found) == 0 {
		return nil, err
	}

	return find(ctx, handler.pool, found[0].workspace, found[0].id, false)
}

// inspect continues the verification of one object and decides what becomes of it.
func (handler *Handler) inspect(ctx context.Context, found *Transfer) error {
	const postpone = `
		UPDATE transfer_ends SET retry_at = clock_timestamp() + $3::interval
		WHERE transfer_id = $1 AND side = 'target' AND attempt = $2`

	claim, err := handler.reserve(ctx, found, anywhere)

	// Another server may have been quicker.
	if isCode(err, codeBusy) || isCode(err, "transfer_ended") {
		return nil
	}

	if err != nil {
		return err
	}

	defer handler.release(ctx, claim)

	kept, stop := handler.keep(ctx, claim.hold(handler))

	defer stop()

	if !claim.transfer.Verifying() {
		return nil
	}

	err = handler.compare(kept, claim)

	// A server that stops leaves the rest to the others at once.
	if err == nil || ctx.Err() != nil {
		return err
	}

	_, failure := handler.pool.Exec(ctx, postpone, claim.transfer.ID, claim.attempt, verifyRetry)

	return errors.Join(fmt.Errorf("transfer %s: %w", claim.transfer.ID, err), failure)
}

// compare checks the content against what its author declared.
func (handler *Handler) compare(ctx context.Context, claim *claim) error {
	const record = "UPDATE transfers SET calculated = $2, verified = size, received = size WHERE id = $1"

	const adopt = "UPDATE transfers SET object_key = NULL WHERE id = $1"

	transfer := claim.transfer
	publisher, store, err := handler.locate(ctx, transfer)

	if err != nil {
		return err
	}

	verifier, able := publisher.(Verifier)

	if !able {
		return fmt.Errorf("transfers for %q cannot be verified", transfer.Purpose)
	}

	calculated, err := handler.reread(ctx, claim, store)
	gone := errors.Is(err, asset.ErrMissing)

	if err != nil && !gone {
		return err
	}

	// The audit log names the author, who alone vouched for the content.
	ctx = access.Attach(ctx, transfer.Author)

	return handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		if gone {
			if err := verifier.Reject(ctx, tx, current, "content_missing"); err != nil {
				return err
			}

			return finish(ctx, tx, current, stateFailed, "content_missing")
		}

		if calculated != *current.Digest {
			if err := verifier.Reject(ctx, tx, current, "digest_mismatch"); err != nil {
				return err
			}

			return mismatch(ctx, tx, current, calculated)
		}

		if _, err := tx.Exec(ctx, record, current.ID, calculated); err != nil {
			return fmt.Errorf("record digest: %w", err)
		}

		adopted, err := verifier.Confirm(ctx, tx, current)

		if err != nil {
			return err
		}

		if adopted {
			if _, err := tx.Exec(ctx, adopt, current.ID); err != nil {
				return fmt.Errorf("release object: %w", err)
			}
		}

		return finish(ctx, tx, current, stateSucceeded, "")
	})
}

// reread calculates the digest of an object from where the last server stopped.
func (handler *Handler) reread(ctx context.Context, claim *claim, store asset.Store) (string, error) {
	transfer := claim.transfer
	offset := *transfer.verified
	whole, err := resume(transfer, offset)

	// Another version of the server may have saved the state in a form that this one does not know.
	if err != nil {
		offset = 0
		whole, _ = resume(transfer, 0)
	}

	ctx, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	body, err := store.Open(ctx, *transfer.key, offset)

	if err != nil {
		return "", err
	}

	defer body.Close()

	watch := time.AfterFunc(2*stallLimit, func() { cancel(errStalled) })

	defer watch.Stop()

	buffer := make([]byte, bufferSize)
	saved, before := time.Now(), offset

	for offset < *transfer.Size {
		segment := min(segmentSize, *transfer.Size-offset)

		watch.Stop()

		release, err := handler.queueUp(ctx, transfer)

		if err != nil {
			return "", err
		}

		watch.Reset(2 * stallLimit)

		err = handler.absorb(ctx, whole, body, segment, buffer, watch)

		release()

		if err != nil {
			return "", err
		}

		offset += segment

		if time.Since(saved) < saveInterval || offset == *transfer.Size {
			continue
		}

		if err := handler.save(ctx, claim, whole, offset, offset-before, time.Since(saved)); err != nil {
			return "", err
		}

		saved, before = time.Now(), offset
	}

	return hex.EncodeToString(whole.Sum(nil)), nil
}

// queueUp waits for a place for as long as it takes, because nobody waits for the answer.
func (handler *Handler) queueUp(ctx context.Context, transfer *Transfer) (func(), error) {
	for {
		release, err := handler.Occupy(ctx, verifyClass, transfer.Workspace, transfer.ID)

		if err == nil {
			return release, nil
		}

		if !isCode(err, "transfer_limit") {
			return nil, err
		}
	}
}

// absorb adds one segment to the digest.
func (handler *Handler) absorb(
	ctx context.Context,
	whole hash.Hash,
	body io.Reader,
	size int64,
	buffer []byte,
	watch *time.Timer,
) error {
	for size > 0 {
		count, err := body.Read(buffer[:min(int64(len(buffer)), size)])

		if count > 0 {
			watch.Reset(2 * stallLimit)

			_, _ = whole.Write(buffer[:count])

			size -= int64(count)

			if err := handler.Throttle(ctx, count); err != nil {
				return err
			}
		}

		if size > 0 && err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}

			return fmt.Errorf("read object: %w", err)
		}
	}

	return nil
}

// save records the state of the calculation, from which any server can continue.
func (handler *Handler) save(
	ctx context.Context,
	claim *claim,
	whole hash.Hash,
	offset int64,
	size int64,
	elapsed time.Duration,
) error {
	const statement = `
		UPDATE transfers SET verified = $2, progress = $3, progress_format = $4, rate = $5, progressed_at = now()
		WHERE id = $1`

	progress, err := whole.(encoding.BinaryMarshaler).MarshalBinary()

	if err != nil {
		return fmt.Errorf("save digest: %w", err)
	}

	return handler.alter(ctx, claim.transfer.Workspace, claim.transfer.ID, func(tx pgx.Tx, current *Transfer) error {
		if err := claim.check(current); err != nil {
			return err
		}

		speed := smooth(current.rate, size, elapsed)

		if _, err := tx.Exec(ctx, statement, current.ID, offset, progress, formatDigest, speed); err != nil {
			return fmt.Errorf("save verification: %w", err)
		}

		return nil
	})
}
