// Package channel carries many independent streams over one WebSocket. Both ends of an agent's session channel use it,
// and so do two servers that pass a session on.
package channel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// FrameLimit bounds the payload of one frame, so that no stream holds up the others for long.
	FrameLimit = 32 << 10

	// Window is how much a sender may have in flight, and so how much one stream can make its receiver store.
	Window = 256 << 10

	// MessageLimit bounds one JSON message.
	MessageLimit = 4 << 20

	header = 5

	heartbeat = 10 * time.Second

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

	ctx    context.Context
	cancel context.CancelCauseFunc

	// writing is held for one frame at a time, so waiting senders take turns.
	writing sync.Mutex

	urgent chan []byte

	mutex    sync.Mutex
	streams  map[uint32]*Stream
	last     uint32
	handlers sync.WaitGroup
}

// New wraps a connected socket. Limit bounds the streams that may be open at once.
func New(socket *websocket.Conn, limit int, accept func(stream *Stream)) *Link {
	ctx, cancel := context.WithCancelCause(context.Background())

	socket.SetReadLimit(FrameLimit + header)

	return &Link{
		socket: socket, accept: accept, limit: limit, ctx: ctx, cancel: cancel,
		urgent: make(chan []byte, backlog), streams: make(map[uint32]*Stream),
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
	for {
		kind, content, err := link.socket.Read(link.ctx)

		if err != nil {
			return err
		}

		if kind != websocket.MessageBinary || len(content) < header {
			return ErrViolation
		}

		if err := link.dispatch(content[0], binary.BigEndian.Uint32(content[1:header]), content[header:]); err != nil {
			return err
		}
	}
}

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

	if link.accept == nil || len(link.streams) >= link.limit {
		return link.queue(id, Fault{Code: CodeLimit, Message: "The agent has too many open sessions."})
	}

	stream := newStream(link, id, payload)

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
	case link.urgent <- frame(frameEnd, id, content):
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
		case content := <-link.urgent:
			_ = link.transmit(content)
		}
	}
}

func (link *Link) beat() {
	ticker := time.NewTicker(heartbeat)

	defer ticker.Stop()

	for {
		select {
		case <-link.ctx.Done():
			return
		case <-ticker.C:
		}

		limited, cancel := context.WithTimeout(link.ctx, patience)
		err := link.socket.Ping(limited)

		cancel()

		if err != nil {
			link.cancel(errors.Join(ErrClosed, err))

			return
		}
	}
}

func (link *Link) forget(id uint32) {
	link.mutex.Lock()

	defer link.mutex.Unlock()

	delete(link.streams, id)
}

func (link *Link) send(kind byte, id uint32, payload []byte) error {
	return link.transmit(frame(kind, id, payload))
}

func (link *Link) transmit(content []byte) error {
	link.writing.Lock()

	defer link.writing.Unlock()

	// The socket may still accept a write now, and the peer would take the loss of the link for an ordinary end.
	if link.ctx.Err() != nil {
		return ErrClosed
	}

	// A context that ends during a write also closes the socket, so no stream's own context may be used here.
	limited, cancel := context.WithTimeout(link.ctx, patience)

	defer cancel()

	if err := link.socket.Write(limited, websocket.MessageBinary, content); err != nil {
		link.cancel(errors.Join(ErrClosed, err))

		return ErrClosed
	}

	return nil
}

func frame(kind byte, id uint32, payload []byte) []byte {
	content := make([]byte, header, header+len(payload))

	content[0] = kind

	binary.BigEndian.PutUint32(content[1:], id)

	return append(content, payload...)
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
