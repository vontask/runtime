// Package channel carries many independent streams over one WebSocket. Both ends of an agent's session channel use it,
// and so do two servers that pass a session on.
package channel

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	// FrameLimit bounds the payload of one frame, so that no stream holds up the others for long.
	FrameLimit = 32 << 10

	// MessageLimit bounds one JSON message.
	MessageLimit = 4 << 20

	header = 5

	// light is the largest frame in bytes that may overtake the content of transfers.
	light = 4 << 10

	heartbeat = 10 * time.Second

	// allowance limits how much of a round trip may be time spent in queues. Transfers fill these themselves, so without
	// a limit each larger window would call for the next. With none at all, other traffic would keep windows small.
	allowance = 50 * time.Millisecond

	// patience bounds a write to the socket and the wait for a heartbeat's answer.
	patience = 15 * time.Second

	// stagnation is how long a sender waits for its receiver to read anything.
	stagnation = 30 * time.Second

	// backlog bounds frames that wait to be sent on behalf of the reader.
	backlog = 1024
)

const (
	frameOpen byte = iota + 1
	frameData
	frameCredit
	frameFinish
	frameEnd
)

var (
	// ErrClosed reports a link that has ended together with all its streams.
	ErrClosed = errors.New("the session channel closed")

	// ErrStalled reports a receiver that stopped reading.
	ErrStalled = errors.New("the receiver of a stream stopped reading")

	// ErrViolation reports a peer that broke the protocol.
	ErrViolation = errors.New("the peer broke the session protocol")
)

// Fault is the reason that a peer gave for ending a stream.
type Fault struct {
	Code string `json:"code"`

	Message string `json:"message"`

	Details map[string]any `json:"details,omitempty"`
}

func (fault *Fault) Error() string {
	return fmt.Sprintf("the stream ended: %s: %s", fault.Code, fault.Message)
}

// Link owns one socket. Run must be called for anything to arrive.
type Link struct {
	socket *websocket.Conn

	// accept handles a stream that the peer opened. A link without it refuses them.
	accept func(stream *Stream)

	limit int

	// share bounds the windows of this link, and budget those of all links that were given the same one.
	share  *Budget
	budget *Budget

	// ceiling is how far a window may grow, which depends on what the peer understands.
	ceiling int

	// trip is the last round trip in nanoseconds, with at most the allowance for time spent in queues.
	trip atomic.Int64

	ctx    context.Context
	cancel context.CancelCauseFunc

	// writing is held for one frame at a time. Senders of large frames first take turns for heavy, so a small frame
	// waits for one of them at most.
	heavy   sync.Mutex
	writing sync.Mutex

	// outgoing holds the frame that is being written.
	outgoing []byte

	refusals chan refusal

	mutex    sync.Mutex
	streams  map[uint32]*Stream
	last     uint32
	handlers sync.WaitGroup
}

// refusal answers a stream that was not accepted.
type refusal struct {
	id uint32

	content []byte
}

// New wraps a socket from Accept or Dial. Limit bounds the streams that may be open at once, and the budget what they
// may store together with those of other links.
func New(socket *websocket.Conn, limit int, budget *Budget, accept func(stream *Stream)) *Link {
	ctx, cancel := context.WithCancelCause(context.Background())

	socket.SetReadLimit(FrameLimit + header)

	ceiling := Window

	if socket.Subprotocol() == Subprotocol {
		ceiling = StreamLimit
	}

	return &Link{
		socket: socket, accept: accept, limit: limit, share: NewBudget(LinkLimit), budget: budget, ceiling: ceiling,
		ctx: ctx, cancel: cancel, refusals: make(chan refusal, backlog), streams: make(map[uint32]*Stream),
	}
}

// Run receives until the context ends or the connection fails. It returns once every handler has.
func (link *Link) Run(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { link.cancel(context.Cause(ctx)) })

	defer stop()

	var background sync.WaitGroup

	background.Go(link.beat)
	background.Go(link.relay)

	err := link.receive()

	link.cancel(errors.Join(ErrClosed, err))

	link.mutex.Lock()

	for id, stream := range link.streams {
		stream.fail(ErrClosed)
		delete(link.streams, id)
	}

	link.mutex.Unlock()

	_ = link.socket.CloseNow()

	background.Wait()
	link.handlers.Wait()

	return err
}

// Close ends the link and every stream on it.
func (link *Link) Close() {
	link.cancel(ErrClosed)
}

// Done is closed when the link has ended.
func (link *Link) Done() <-chan struct{} {
	return link.ctx.Done()
}

// Open starts a stream that ends with the context.
func (link *Link) Open(ctx context.Context, opening any) (*Stream, error) {
	content, err := json.Marshal(opening)

	if err != nil {
		return nil, fmt.Errorf("encode session: %w", err)
	}

	if len(content) > FrameLimit {
		return nil, fmt.Errorf("%w: the opening message is too large", ErrViolation)
	}

	link.mutex.Lock()

	if link.ctx.Err() != nil {
		link.mutex.Unlock()

		return nil, ErrClosed
	}

	if len(link.streams) >= link.limit {
		link.mutex.Unlock()

		return nil, &Fault{Code: CodeLimit, Message: "The agent has too many open sessions."}
	}

	if !link.reserve() {
		link.mutex.Unlock()

		return nil, &Fault{Code: CodeLimit, Message: "Too many sessions are open."}
	}

	link.last++

	stream := newStream(link, link.last, content)

	link.streams[stream.id] = stream

	link.mutex.Unlock()

	if err := link.send(frameOpen, stream.id, content); err != nil {
		stream.Close()

		return nil, err
	}

	stream.attach(context.AfterFunc(ctx, stream.Close))

	return stream, nil
}

func (link *Link) receive() error {
	// The library needs a message to be read to its end, which takes one byte more than the largest one has.
	buffer := make([]byte, header+FrameLimit+1)

	for {
		kind, reader, err := link.socket.Reader(link.ctx)

		if err != nil {
			return err
		}

		count, err := io.ReadFull(reader, buffer)

		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return err
		}

		content := buffer[:count]

		if kind != websocket.MessageBinary || count < header || count > header+FrameLimit {
			return ErrViolation
		}

		if err := link.dispatch(content[0], binary.BigEndian.Uint32(content[1:header]), content[header:]); err != nil {
			return err
		}
	}
}

// dispatch must copy whatever it keeps of the payload.
func (link *Link) dispatch(kind byte, id uint32, payload []byte) error {
	if kind == frameOpen {
		return link.admit(id, payload)
	}

	link.mutex.Lock()

	stream := link.streams[id]

	link.mutex.Unlock()

	// The peer may still have been sending when the stream ended here.
	if stream == nil {
		return nil
	}

	switch kind {
	case frameData:
		return stream.take(payload)
	case frameCredit:
		if len(payload) != 4 {
			return ErrViolation
		}

		return stream.allow(int(binary.BigEndian.Uint32(payload)))
	case frameFinish:
		stream.conclude()
	case frameEnd:
		var fault Fault

		if json.Unmarshal(payload, &fault) != nil {
			return ErrViolation
		}

		stream.abandon(&fault)
		link.forget(id)
	default:
		return ErrViolation
	}

	return nil
}

func (link *Link) admit(id uint32, payload []byte) error {
	link.mutex.Lock()

	defer link.mutex.Unlock()

	if link.streams[id] != nil {
		return ErrViolation
	}

	if link.accept == nil || len(link.streams) >= link.limit || !link.reserve() {
		return link.queue(id, Fault{Code: CodeLimit, Message: "The agent has too many open sessions."})
	}

	stream := newStream(link, id, bytes.Clone(payload))

	link.streams[id] = stream

	link.handlers.Go(func() {
		defer stream.Close()

		link.accept(stream)
	})

	return nil
}

// queue sends a refusal without making the reader wait for the socket, which could stop both ends.
func (link *Link) queue(id uint32, fault Fault) error {
	content, err := json.Marshal(fault)

	if err != nil {
		return err
	}

	select {
	case link.refusals <- refusal{id: id, content: content}:
		return nil
	default:
		return fmt.Errorf("%w: too many refused streams", ErrViolation)
	}
}

func (link *Link) relay() {
	for {
		select {
		case <-link.ctx.Done():
			return
		case refusal := <-link.refusals:
			_ = link.send(frameEnd, refusal.id, refusal.content)
		}
	}
}

// beat shows that the peer is there and measures the round trip, for the first time before most content is sent.
func (link *Link) beat() {
	shortest := time.Duration(math.MaxInt64) - allowance
	ticker := time.NewTicker(heartbeat)

	defer ticker.Stop()

	for {
		limited, cancel := context.WithTimeout(link.ctx, patience)
		began := time.Now()
		err := link.socket.Ping(limited)

		cancel()

		if err != nil {
			link.cancel(errors.Join(ErrClosed, err))

			return
		}

		trip := time.Since(began)

		shortest = min(shortest, trip)

		link.trip.Store(int64(max(1, min(trip, shortest+allowance))))

		select {
		case <-link.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (link *Link) forget(id uint32) {
	link.mutex.Lock()

	defer link.mutex.Unlock()

	delete(link.streams, id)
}

func (link *Link) send(kind byte, id uint32, payload []byte) error {
	if len(payload) > light {
		link.heavy.Lock()

		defer link.heavy.Unlock()
	}

	link.writing.Lock()

	defer link.writing.Unlock()

	// The socket may still accept a write now, and the peer would take the loss of the link for an ordinary end.
	if link.ctx.Err() != nil {
		return ErrClosed
	}

	// A context that ends during a write also closes the socket, so no stream's own context may be used here.
	limited, cancel := context.WithTimeout(link.ctx, patience)

	defer cancel()

	link.outgoing = append(link.outgoing[:0], kind)
	link.outgoing = binary.BigEndian.AppendUint32(link.outgoing, id)
	link.outgoing = append(link.outgoing, payload...)

	if err := link.socket.Write(limited, websocket.MessageBinary, link.outgoing); err != nil {
		link.cancel(errors.Join(ErrClosed, err))

		return ErrClosed
	}

	return nil
}

// WriteMessage sends one JSON message, which ReadMessage returns whole.
func WriteMessage(writer io.Writer, message any) error {
	content, err := json.Marshal(message)

	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}

	if len(content) > MessageLimit {
		return fmt.Errorf("%w: a message is too large", ErrViolation)
	}

	_, err = writer.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(content))), content...))

	return err
}

// ReadMessage decodes the next JSON message and leaves whatever follows it unread.
func ReadMessage(reader io.Reader, target any) error {
	var length [4]byte

	if _, err := io.ReadFull(reader, length[:]); err != nil {
		return err
	}

	size := binary.BigEndian.Uint32(length[:])

	if size > MessageLimit {
		return fmt.Errorf("%w: a message is too large", ErrViolation)
	}

	content := make([]byte, size)

	if _, err := io.ReadFull(reader, content); err != nil {
		return err
	}

	if err := json.Unmarshal(content, target); err != nil {
		return fmt.Errorf("%w: a message is not valid", ErrViolation)
	}

	return nil
}
