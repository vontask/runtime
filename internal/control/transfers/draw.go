package transfers

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
)

const (
	// drawAttempts is how often a part is read before the transfer waits for a later visit.
	drawAttempts = 5

	drawDelay = time.Second

	reasonRetrying = "retrying"
)

const (
	// CodeMissing ends a transfer whose source is gone.
	CodeMissing Rejection = "object_missing"

	// CodeMismatch ends a transfer whose source has another size or digest than expected.
	CodeMismatch Rejection = "object_mismatch"
)

// Origin supplies the content of a transfer that the server itself reads, and checks it by a digest of its own.
type Origin interface {
	// Open reads the content from an offset until its end.
	Open(ctx context.Context, offset int64) (io.ReadCloser, error)

	// Write receives the content in order. A part that is read again is received again, after another Resume.
	Write(content []byte) (int, error)

	// Resume continues the origin's own digest at an offset, and reports whether it can. It always can at zero.
	Resume(offset int64) bool

	// Save records the origin's own digest in the transaction that records the part before the offset.
	Save(ctx context.Context, tx pgx.Tx, offset int64) error

	// Judge compares the origin's own digest once everything was read. It prepares what the publisher needs in the
	// transaction that declares the content.
	Judge(ctx context.Context, tx pgx.Tx, digest string) error
}

// Rejection is the code of a transfer that ends because its origin can never supply the content.
type Rejection string

func (rejection Rejection) Error() string {
	return "the source cannot supply the content: " + string(rejection)
}

// Draw reads the content of a transfer from its origin until the transfer has ended, and returns it. An error means
// that it can be continued later, by any server. The caller makes sure that only one server works on it.
func (handler *Handler) Draw(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	origin Origin,
) (*Transfer, error) {
	pump := &pump{origin: origin}

	defer pump.stop()

	received := int64(-1)
	failures := 0

	for {
		found, err := find(ctx, handler.pool, workspace, id, false)

		if err != nil || found.Ended() {
			return found, err
		}

		if found.Received != received {
			received, failures = found.Received, 0
		}

		err = handler.draw(ctx, found, pump)

		var rejection Rejection

		if errors.As(err, &rejection) {
			err = handler.fail(ctx, found, string(rejection))
		}

		if err == nil || isCode(err, "transfer_ended") {
			continue
		}

		if ctx.Err() != nil || isCode(err, "transfer_paused") || isCode(err, "transfer_limit") {
			return nil, err
		}

		pump.stop()

		failures++

		if failures == drawAttempts {
			return nil, errors.Join(err, handler.postpone(ctx, found))
		}

		// Servers that lost the same store at the same moment should not return to it together.
		pause(ctx, drawDelay<<(failures-1)/2+rand.N(drawDelay<<(failures-1)))
	}
}

// draw moves one part, or finishes a transfer that has all of them.
func (handler *Handler) draw(ctx context.Context, found *Transfer, pump *pump) error {
	if err := handler.confirm(ctx, found); err != nil {
		return err
	}

	if err := ended(found); err != nil {
		return err
	}

	if !pump.origin.Resume(found.Received) {
		claim, err := handler.reserve(ctx, found, found.Received)

		if err != nil {
			return err
		}

		defer handler.release(ctx, claim)

		return handler.restart(ctx, claim, false)
	}

	if found.complete() {
		return handler.attest(ctx, found, pump.origin)
	}

	release, err := handler.Occupy(ctx, found.Class, found.Workspace, found.ID)

	if err != nil {
		return handler.starve(ctx, found, err)
	}

	defer release()

	size, _ := found.partAt(found.Received)

	if err := pump.begin(ctx, found.Received, size, *found.Size); err != nil {
		return err
	}

	claim, err := handler.reserve(ctx, found, found.Received)

	if err != nil {
		return err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPut, "/", pump)

	if err != nil {
		return fmt.Errorf("prepare part: %w", err)
	}

	part := Part{Offset: found.Received, save: pump.origin.Save}

	return errors.Join(pump.failure, handler.receive(silence{}, request, claim, part, size))
}

// attest declares the digest that the server calculated once the origin has confirmed the content, and publishes it.
func (handler *Handler) attest(ctx context.Context, found *Transfer, origin Origin) error {
	const record = "UPDATE transfers SET digest = $2 WHERE id = $1"

	if found.Digest == nil {
		whole, err := resume(found, found.Received)

		if err != nil {
			claim, failure := handler.reserve(ctx, found, found.Received)

			if failure != nil {
				return failure
			}

			defer handler.release(ctx, claim)

			return errors.Join(handler.restart(ctx, claim, false), incomplete(0))
		}

		digest := hex.EncodeToString(whole.Sum(nil))

		err = handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
			if err := ended(transfer); err != nil {
				return err
			}

			if transfer.Received != found.Received || transfer.Digest != nil {
				return contested()
			}

			if _, err := tx.Exec(ctx, record, transfer.ID, digest); err != nil {
				return fmt.Errorf("declare digest: %w", err)
			}

			return origin.Judge(ctx, tx, digest)
		})

		if err != nil {
			return err
		}

		found.Digest = &digest
	}

	return handler.conclude(ctx, found)
}

// fail ends a transfer whose content can never arrive.
func (handler *Handler) fail(ctx context.Context, found *Transfer, code string) error {
	return handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		return finish(ctx, tx, transfer, stateFailed, code)
	})
}

// postpone shows that a transfer waits for its next attempt.
func (handler *Handler) postpone(ctx context.Context, found *Transfer) error {
	return handler.alter(ctx, found.Workspace, found.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if err := ended(transfer); err != nil {
			return err
		}

		return move(ctx, tx, transfer, stateWaiting, reasonRetrying)
	})
}

// pump is the body of the parts of one origin. It keeps one connection for as long as the parts follow each other.
type pump struct {
	origin Origin

	body io.ReadCloser

	cancel context.CancelFunc

	// offset is where the body continues, and remaining what is left of the current part.
	offset int64

	remaining int64

	// last says that the content must end with the current part.
	last bool

	failure error
}

// begin prepares the part at an offset.
func (pump *pump) begin(ctx context.Context, offset int64, size int64, total int64) error {
	if pump.body == nil || pump.offset != offset {
		pump.stop()

		limited, cancel := context.WithCancel(ctx)
		watch := time.AfterFunc(stallLimit, cancel)
		body, err := pump.origin.Open(limited, offset)

		if err != nil {
			watch.Stop()
			cancel()

			var known *fault.Error
			var rejection Rejection

			if errors.As(err, &known) || errors.As(err, &rejection) {
				return err
			}

			return fmt.Errorf("open source: %w", err)
		}

		watch.Stop()

		pump.body, pump.cancel, pump.offset = body, cancel, offset
	}

	pump.remaining, pump.last, pump.failure = size, offset+size == total, nil

	return nil
}

func (pump *pump) stop() {
	if pump.body == nil {
		return
	}

	pump.cancel()

	_ = pump.body.Close()

	pump.body = nil
}

// Read ends with the part, although the body goes on.
func (pump *pump) Read(target []byte) (int, error) {
	if pump.remaining == 0 || len(target) == 0 {
		return 0, io.EOF
	}

	watch := time.AfterFunc(stallLimit, pump.cancel)

	defer watch.Stop()

	count, err := pump.body.Read(target[:min(int64(len(target)), pump.remaining)])

	pump.offset += int64(count)
	pump.remaining -= int64(count)

	if _, failure := pump.origin.Write(target[:count]); failure != nil {
		return 0, pump.reject(failure)
	}

	if pump.remaining == 0 && pump.last {
		if excess, _ := io.ReadFull(pump.body, make([]byte, 1)); excess > 0 {
			return 0, pump.reject(CodeMismatch)
		}

		return count, nil
	}

	if errors.Is(err, io.EOF) && pump.remaining > 0 {
		return 0, pump.reject(CodeMismatch)
	}

	if err != nil && !errors.Is(err, io.EOF) {
		return 0, pump.reject(fmt.Errorf("read source: %w", err))
	}

	return count, nil
}

func (pump *pump) reject(err error) error {
	pump.failure = err

	return err
}

// silence stands in for the response of a request that nobody sent.
type silence struct{}

func (silence) Header() http.Header {
	return http.Header{}
}

func (silence) Write(content []byte) (int, error) {
	return len(content), nil
}

func (silence) WriteHeader(int) {}
