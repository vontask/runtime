package transfers

import (
	"context"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
)

func accessContext(ctx context.Context, principal access.Principal) context.Context {
	return access.Attach(ctx, principal)
}

const objectWait = 300 * time.Millisecond

// receiveObjectPart writes one part that an agent sends to an object target. Parts arrive in order because the server
// requests the next offset only after the previous one is stored, which works with local and S3-compatible profiles.
func (handler *Handler) receiveObjectPart(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	found *Transfer,
	offset int64,
	digest string,
) error {
	size, exists := found.partAt(offset)

	if !exists {
		return missized(value(found.PartSize))
	}

	if r.ContentLength >= 0 && r.ContentLength != size {
		return missized(size)
	}

	var last error

	for attempt := 0; attempt < 100; attempt++ {
		current, err := find(ctx, handler.pool, found.Workspace, found.ID, false)

		if err != nil {
			return err
		}

		if err := ended(current); err != nil {
			return err
		}

		// The sender repeated a part that is already stored.
		if current.Received > offset {
			_, _ = io.Copy(io.Discard, r.Body)

			return nil
		}

		if current.Received != offset {
			return fault.Conflict(codeUnwanted, "Send the part at the offset that is still wanted.")
		}

		claim, err := handler.reserve(ctx, current, offset)

		if err != nil {
			if isCode(err, codeBusy) {
				last = err

				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(30 * time.Millisecond):
				}

				continue
			}

			return err
		}

		err = handler.receive(w, r, claim, Part{Offset: offset, Digest: digest}, size)

		if err == nil {
			return nil
		}

		last = err

		if !isCode(err, codeBusy) && !isCode(err, "transfer_lost") {
			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}

	if last != nil {
		return last
	}

	return contested()
}

// objectWanted asks for the next offset of an agent-to-object transfer.
func (handler *Handler) objectWanted(
	ctx context.Context,
	transfer *Transfer,
	sending []int64,
) ([]int64, error) {
	if transfer.PartSize == nil || *transfer.PartSize <= 0 || transfer.key == nil || transfer.profile == nil {
		return nil, nil
	}

	if transfer.Size != nil && transfer.Received >= *transfer.Size {
		return nil, nil
	}

	offset := transfer.Received

	if len(sending) > 0 && slices.Contains(sending, offset) {
		time.Sleep(40 * time.Millisecond)

		return nil, nil
	}

	return []int64{offset}, nil
}

// objectLoop completes agent-to-object transfers once every byte has arrived.
func (handler *Handler) objectLoop(ctx context.Context) {
	ticker := time.NewTicker(objectWait)

	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if err := handler.finishObjects(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Object transfers could not be completed.", "error", err)
		}
	}
}

func (handler *Handler) finishObjects(ctx context.Context) error {
	const statement = `
		SELECT t.id, t.workspace_id FROM transfers t
		JOIN transfer_ends e ON e.transfer_id = t.id AND e.side = 'target'
		WHERE t.finished_at IS NULL AND e.kind = 'object' AND t.verified IS NULL
			AND t.size IS NOT NULL AND t.digest IS NOT NULL AND t.received = t.size
			AND t.state IN ('waiting', 'running')
		LIMIT 20`

	found, err := collect(ctx, handler.pool, scanReference, statement)

	if err != nil {
		return err
	}

	for _, item := range found {
		transfer, err := find(ctx, handler.pool, item.workspace, item.id, false)

		if err != nil || transfer.Target.Kind != KindObject || transfer.Source.Kind != KindAgent {
			continue
		}

		author := transfer.Author

		if err := handler.conclude(accessContext(ctx, author), transfer); err != nil && !isCode(err, "transfer_incomplete") &&
			!isCode(err, "transfer_busy") {
			handler.logger.WarnContext(ctx, "An object transfer waits to be completed.", "transfer", item.id, "error", err)
		}
	}

	return nil
}
