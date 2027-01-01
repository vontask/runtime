package channel

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

// CodeLimit is the reason for refusing a stream when too many are open.
const CodeLimit = "session_limit"

// Stream is one session. One goroutine may read while another writes.
type Stream struct {
	id      uint32
	link    *Link
	opening []byte
	ctx     context.Context
	cancel  context.CancelCauseFunc

	// release detaches the stream from the context it was opened with.
	release func() bool

	mutex sync.Mutex

	// chunks holds what has arrived and was not read yet, and stored counts its bytes.
	chunks [][]byte
	stored int

	// owed counts bytes that were read here and that the peer does not know of yet.
	owed   int
	credit int

	window window

	failure error

	// concluded is true when the peer has sent everything, and finished when this end has.
	concluded bool
	finished  bool
	closed    bool

	// arrived and allowed are signalled after any change that a reader or a writer waits for.
	arrived chan struct{}
	allowed chan struct{}
}

func newStream(link *Link, id uint32, opening []byte) *Stream {
	ctx, cancel := context.WithCancelCause(link.ctx)

	return &Stream{
		id: id, link: link, opening: opening, ctx: ctx, cancel: cancel, credit: Window,
		window:  window{size: Window, began: time.Now()},
		release: func() bool { return true },
		arrived: make(chan struct{}, 1), allowed: make(chan struct{}, 1),
	}
}

// attach keeps what detaches the stream from the context it was opened with. That context may already have ended it.
func (stream *Stream) attach(release func() bool) {
	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	stream.release = release
}

// Context ends with the stream, for whatever reason.
func (stream *Stream) Context() context.Context {
	return stream.ctx
}

// Opening decodes the message that the stream was opened with.
func (stream *Stream) Opening(target any) error {
	if json.Unmarshal(stream.opening, target) != nil {
		return ErrViolation
	}

	return nil
}

// Read returns io.EOF once the peer has finished, and a Fault when it gave a reason for ending the stream.
func (stream *Stream) Read(target []byte) (int, error) {
	if len(target) == 0 {
		return 0, nil
	}

	for {
		count, owed, err := stream.drain(target)

		if owed > 0 {
			_ = stream.link.send(frameCredit, stream.id, binary.BigEndian.AppendUint32(nil, uint32(owed)))
		}

		if count > 0 || err != nil {
			return count, err
		}

		<-stream.arrived
	}
}

func (stream *Stream) drain(target []byte) (int, int, error) {
	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	if stream.failure != nil {
		notify(stream.arrived)

		return 0, 0, stream.failure
	}

	if len(stream.chunks) == 0 {
		if stream.concluded {
			return 0, 0, io.EOF
		}

		stream.window.waited = true

		return 0, 0, nil
	}

	count := copy(target, stream.chunks[0])

	stream.chunks[0] = stream.chunks[0][count:]

	if len(stream.chunks[0]) == 0 {
		stream.chunks[0] = nil
		stream.chunks = stream.chunks[1:]
	}

	stream.stored -= count
	stream.owed += count
	stream.window.read += count

	owed := 0

	// Returning credit in larger steps keeps small reads from doubling the number of frames. The steps stay the same
	// when the window grows, so that a sender hears from a slow reader before it gives up.
	if stream.owed >= Window/2 && !stream.concluded && !stream.closed {
		stream.adapt()

		owed, stream.owed = stream.owed, 0
	}

	return count, owed, nil
}

// Write waits for credit. It fails when the receiver reads nothing for too long.
func (stream *Stream) Write(content []byte) (int, error) {
	written := 0

	for written < len(content) {
		size, err := stream.reserve(min(len(content)-written, FrameLimit))

		if err != nil {
			return written, err
		}

		if err := stream.link.send(frameData, stream.id, content[written:written+size]); err != nil {
			return written, stream.explain(err)
		}

		written += size
	}

	return written, nil
}

func (stream *Stream) reserve(wanted int) (int, error) {
	var patience *time.Timer

	for {
		stream.mutex.Lock()

		if stream.failure != nil || stream.finished {
			failure := stream.failure

			stream.mutex.Unlock()

			if failure == nil {
				failure = io.ErrClosedPipe
			}

			return 0, failure
		}

		size := min(wanted, stream.credit)

		stream.credit -= size

		stream.mutex.Unlock()

		if size > 0 {
			return size, nil
		}

		if patience == nil {
			patience = time.NewTimer(stagnation)

			defer patience.Stop()
		}

		select {
		case <-stream.allowed:
		case <-stream.ctx.Done():
		case <-patience.C:
			stream.End("session_stalled", "Nothing was read from the session for too long.")

			return 0, ErrStalled
		}
	}
}

// Finish tells the peer that nothing more follows. Reading continues.
func (stream *Stream) Finish() error {
	stream.mutex.Lock()

	ended := stream.failure != nil || stream.finished

	stream.finished = true

	stream.mutex.Unlock()

	if ended {
		return nil
	}

	return stream.explain(stream.link.send(frameFinish, stream.id, nil))
}

// explain prefers the reason that the peer gave to the error of a write. A link that serves one stream closes as soon
// as that stream ends, which may be while something is still being sent on it.
func (stream *Stream) explain(err error) error {
	var fault *Fault

	if err == nil {
		return nil
	}

	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	if errors.As(stream.failure, &fault) {
		return fault
	}

	return err
}

// End stops both directions and tells the peer why.
func (stream *Stream) End(code string, message string) {
	stream.EndDetailed(code, message, nil)
}

// EndDetailed ends a stream with a refusal that carries safe machine-readable details.
func (stream *Stream) EndDetailed(code string, message string, details map[string]any) {
	stream.mutex.Lock()

	if stream.closed {
		stream.mutex.Unlock()

		return
	}

	stream.closed = true

	// The window does not change any more, so it is given back once.
	stream.link.release(stream.window.size)

	settled := stream.failure != nil || (stream.finished && stream.concluded)
	release := stream.release

	stream.mutex.Unlock()

	release()
	stream.fail(&Fault{Code: code, Message: message, Details: details})
	stream.link.forget(stream.id)

	if settled {
		return
	}

	content, err := json.Marshal(Fault{Code: code, Message: message, Details: details})

	if err == nil {
		_ = stream.link.send(frameEnd, stream.id, content)
	}
}

// Close ends the stream without an explanation. It may be repeated.
func (stream *Stream) Close() {
	stream.End("session_closed", "The session closed.")
}

func (stream *Stream) take(payload []byte) error {
	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	if stream.failure != nil {
		return nil
	}

	if stream.concluded || stream.stored+stream.owed+len(payload) > stream.window.size {
		return ErrViolation
	}

	if len(payload) > 0 {
		stream.store(payload)
	}

	notify(stream.arrived)

	return nil
}

// store copies a payload. It joins small ones, whose bookkeeping would otherwise outweigh them.
func (stream *Stream) store(payload []byte) {
	last := len(stream.chunks) - 1

	if last >= 0 && len(stream.chunks[last])+len(payload) <= FrameLimit/8 {
		stream.chunks[last] = append(stream.chunks[last], payload...)
	} else {
		stream.chunks = append(stream.chunks, bytes.Clone(payload))
	}

	stream.stored += len(payload)
}

func (stream *Stream) allow(count int) error {
	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	if count < 0 || count > stream.link.ceiling-stream.credit {
		return ErrViolation
	}

	stream.credit += count

	notify(stream.allowed)

	return nil
}

func (stream *Stream) conclude() {
	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	stream.concluded = true

	notify(stream.arrived)
}

// abandon handles a peer that ended the stream. What it had finished sending can still be read.
func (stream *Stream) abandon(fault *Fault) {
	stream.mutex.Lock()

	complete := stream.concluded && stream.failure == nil

	if complete {
		stream.finished = true

		notify(stream.allowed)
	}

	stream.mutex.Unlock()

	if !complete {
		stream.fail(fault)
	}
}

func (stream *Stream) fail(reason error) {
	stream.mutex.Lock()

	defer stream.mutex.Unlock()

	if stream.failure == nil {
		stream.failure = reason
		stream.chunks = nil
	}

	stream.cancel(stream.failure)
	notify(stream.arrived)
	notify(stream.allowed)
}

func notify(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}
