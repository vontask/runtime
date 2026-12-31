package transfers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vontask/runtime/internal/control/fault"
)

var (
	errClosed = errors.New("the part is no longer read")

	errStalled = errors.New("the receiver of the part stopped reading")
)

// intake reads one part from a request exactly once. It checks the size and the digest before it hands out the last
// bytes, so nobody ever holds a complete part that is wrong.
type intake struct {
	ctx context.Context

	body io.Reader

	control *http.ResponseController

	throttle func(ctx context.Context, count int) error

	// permit fails once this server may no longer write the part.
	permit func() error

	size int64

	remaining int64

	// received is true once nothing is left to read.
	received atomic.Bool

	// closing stops further reads before close sets the failure.
	closing atomic.Bool

	// ended is true once the body was consumed, after which net/http watches the connection in the background.
	ended atomic.Bool

	expected string

	digest hash.Hash

	// whole continues the digest of the file. It is nil when the receiver calculates it.
	whole hash.Hash

	watch *time.Timer

	mutex sync.Mutex

	// deadlines serialises changes to the read deadline with the read that may reach the end of the body.
	deadlines sync.Mutex

	failure error
}

func (handler *Handler) newIntake(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	size int64,
	digest string,
) *intake {
	return &intake{
		ctx: ctx, body: r.Body, control: http.NewResponseController(w), throttle: handler.Throttle, size: size,
		remaining: size, expected: digest, digest: sha256.New(),
	}
}

func (intake *intake) Read(target []byte) (int, error) {
	intake.mutex.Lock()

	defer intake.mutex.Unlock()

	if intake.failure != nil {
		return 0, intake.failure
	}

	if intake.closing.Load() {
		return 0, errClosed
	}

	if intake.watch != nil {
		intake.watch.Reset(2 * stallLimit)
	}

	if intake.remaining == 0 {
		return 0, io.EOF
	}

	if len(target) == 0 {
		return 0, nil
	}

	count, err := intake.receive(target[:min(int64(len(target)), intake.remaining, bufferSize)])

	if err != nil {
		intake.failure = err

		return 0, err
	}

	return count, nil
}

func (intake *intake) receive(target []byte) (int, error) {
	if intake.permit != nil {
		if err := intake.permit(); err != nil {
			return 0, err
		}
	}

	// The final read may reach the end of the body, after which net/http reads the connection in the background. A
	// deadline change then looks like a client that has left and cancels the next request on the reused connection.
	final := int64(len(target)) == intake.remaining

	intake.deadlines.Lock()

	if intake.closing.Load() {
		intake.deadlines.Unlock()

		return 0, errClosed
	}

	// The server's own deadline suits small requests, and a fixed one cannot suit every line.
	_ = intake.control.SetReadDeadline(time.Now().Add(stallLimit))

	if !final {
		intake.deadlines.Unlock()
	}

	count, err := intake.body.Read(target)

	if final {
		if int64(count) == intake.remaining || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			intake.ended.Store(true)
		}

		intake.deadlines.Unlock()
	} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		intake.deadlines.Lock()
		intake.ended.Store(true)
		intake.deadlines.Unlock()
	}

	if count == 0 && err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, missized(intake.size)
		}

		return 0, fault.Invalid("The part could not be read.")
	}

	_, _ = intake.digest.Write(target[:count])

	if intake.whole != nil {
		_, _ = intake.whole.Write(target[:count])
	}

	intake.remaining -= int64(count)

	if intake.remaining == 0 {
		intake.ended.Store(true)

		if err := intake.verify(); err != nil {
			return 0, err
		}

		intake.received.Store(true)
	}

	return count, intake.throttle(intake.ctx, count)
}

func (intake *intake) verify() error {
	if intake.expected != "" && hex.EncodeToString(intake.digest.Sum(nil)) != intake.expected {
		return mismatched()
	}

	// A body without a declared length may go on after the part.
	if count, _ := io.ReadFull(intake.body, make([]byte, 1)); count > 0 {
		return missized(intake.size)
	}

	return nil
}

// close makes sure that nobody reads the request any more, and returns why reading failed, if it did.
func (intake *intake) close() error {
	intake.closing.Store(true)

	// Interrupt a read that is still waiting for bytes, but only while the body cannot reach its end. Once it can,
	// the read that finishes the body owns the connection's read deadline, because net/http starts its background read
	// as soon as the body ends and a deadline change would look like a client that has left.
	intake.deadlines.Lock()

	if !intake.ended.Load() {
		_ = intake.control.SetReadDeadline(time.Now())
	}

	intake.deadlines.Unlock()

	intake.mutex.Lock()

	defer intake.mutex.Unlock()

	failure := intake.failure

	if failure == nil {
		intake.failure = errClosed
	}

	// The server reads a little of what is left, so that a sender learns the answer.
	if !intake.ended.Load() {
		intake.deadlines.Lock()
		_ = intake.control.SetReadDeadline(time.Now().Add(5 * time.Second))
		intake.deadlines.Unlock()
	}

	return failure
}

func mismatched() error {
	return fault.Unprocessable("part_mismatch", "The part differs from its digest. Send it again.")
}

func missized(size int64) error {
	return fault.Unprocessable("part_size", "Every part but the last must have exactly the transfer's part size.").
		Detailed(map[string]any{"expected": size})
}
