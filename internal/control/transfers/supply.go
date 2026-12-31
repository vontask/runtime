package transfers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/control/access"
)

const (
	landInterval = 5 * time.Second

	// landRetry is how long a complete object rests after storage could not finish it.
	landRetry = 30 * time.Second
)

// lacking returns the next parts of an object that no request is sending yet. Storage takes them in order, so they are
// the ones closest to what it has.
func (handler *Handler) lacking(transfer *Transfer, sending []int64) []int64 {
	offsets := []int64{}
	count := int64(max(handler.limits.Parts, 1))

	if transfer.Size == nil {
		return offsets
	}

	for index := range count {
		offset := transfer.Received + index*(*transfer.PartSize)

		if offset >= *transfer.Size {
			break
		}

		if !slices.Contains(sending, offset) {
			offsets = append(offsets, offset)
		}
	}

	return offsets
}

// accumulate writes a part from an agent to storage, and has the object finished after the last one.
func (handler *Handler) accumulate(
	w http.ResponseWriter,
	r *http.Request,
	found *Transfer,
	part Part,
	size int64,
) error {
	if err := handler.store(w, r, found, part, size); err != nil {
		return err
	}

	if part.Offset+size < value(found.Size) {
		return nil
	}

	select {
	case handler.landings <- struct{}{}:
	default:
	}

	return nil
}

// land finishes objects whose last part an agent has sent, one after the other, until the context ends.
func (handler *Handler) land(ctx context.Context) {
	ticker := time.NewTicker(landInterval)

	defer ticker.Stop()

	for ctx.Err() == nil {
		landed, err := handler.landNext(ctx)

		if err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "An object from an agent could not be finished yet.", "error", err)
		}

		if landed {
			continue
		}

		select {
		case <-ctx.Done():
		case <-handler.landings:
		case <-ticker.C:
		}
	}
}

// landNext verifies and publishes one object, and returns false when none was due. A failure leaves the object for a
// later visit, so that it does not hold up the others.
func (handler *Handler) landNext(ctx context.Context) (bool, error) {
	const statement = `
		SELECT t.id, t.workspace_id FROM transfers t
		JOIN transfer_ends s ON s.transfer_id = t.id AND s.side = 'source' AND s.kind = 'agent'
		JOIN transfer_ends e ON e.transfer_id = t.id AND e.side = 'target' AND e.kind = 'object'
		WHERE t.finished_at IS NULL AND t.state <> 'paused' AND t.received = t.size AND t.digest IS NOT NULL
			AND (e.claimed_until IS NULL OR e.claimed_until < clock_timestamp())
			AND (e.retry_at IS NULL OR e.retry_at < clock_timestamp())
		ORDER BY e.retry_at NULLS FIRST, t.id LIMIT 1`

	const postpone = `
		UPDATE transfer_ends SET retry_at = clock_timestamp() + $2::interval WHERE transfer_id = $1 AND side = 'target'`

	due, err := collect(ctx, handler.pool, scanReference, statement)

	if err != nil || len(due) == 0 {
		return false, err
	}

	found, err := find(ctx, handler.pool, due[0].workspace, due[0].id, false)

	if err != nil {
		return false, err
	}

	// The audit log names the author of the transfer, as it does when a client completes one.
	err = handler.conclude(access.Attach(ctx, found.Author), found)

	// Another server may have been quicker, and content with the wrong digest has ended the transfer.
	if err == nil || ctx.Err() != nil || isCode(err, "transfer_ended") || isCode(err, "digest_mismatch") {
		return true, nil //nolint:nilerr // The outcome is recorded with the transfer.
	}

	_, failure := handler.pool.Exec(ctx, postpone, found.ID, landRetry)

	if isCode(err, codeBusy) || isCode(err, "transfer_paused") {
		return true, failure
	}

	return true, errors.Join(fmt.Errorf("transfer %s: %w", found.ID, err), failure)
}
