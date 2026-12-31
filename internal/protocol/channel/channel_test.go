package channel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/vontask/runtime/internal/protocol/channel/channeltest"
)

// connect joins two links over a real socket. The second one accepts streams.
func connect(t *testing.T, limit int, accept func(*Stream)) (*Link, *Link) {
	t.Helper()
	return bridge(t, channeltest.Route{}, limit, accept)
}

// bridge joins two links over a route. The one that accepts streams dialled, as an agent does.
func bridge(t testing.TB, route channeltest.Route, limit int, accept func(*Stream)) (*Link, *Link) {
	t.Helper()

	accepted := make(chan *websocket.Conn, 1)
	finish := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := Accept(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		accepted <- socket
		<-finish
	}))
	address := server.URL
	if route != (channeltest.Route{}) {
		address = "http://" + channeltest.Relay(t, server.Listener.Addr().String(), route)
	}
	socket, err := Dial(t.Context(), address, http.DefaultClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	opener, acceptor := New(<-accepted, 100, NewBudget(1<<30), nil), New(socket, limit, NewBudget(1<<30), accept)
	var running sync.WaitGroup
	running.Go(func() { _ = opener.Run(context.Background()) })
	running.Go(func() { _ = acceptor.Run(context.Background()) })
	t.Cleanup(func() {
		opener.Close()
		acceptor.Close()
		running.Wait()
		close(finish)
		server.Close()
	})
	return opener, acceptor
}

// loose is a link without a socket, for tests that call a stream directly.
func loose(ctx context.Context) *Link {
	return &Link{ctx: ctx, streams: map[uint32]*Stream{}, ceiling: Window, share: NewBudget(LinkLimit), budget: NewBudget(1 << 30)}
}

func TestStreamsCarryContentBothWays(t *testing.T) {
	opener, _ := connect(t, 100, func(stream *Stream) {
		var name string
		if err := stream.Opening(&name); err != nil {
			t.Error(err)
		}
		_ = WriteMessage(stream, map[string]string{"hello": name})
		_, _ = io.Copy(stream, stream)
		_ = stream.Finish()
	})
	content := bytes.Repeat([]byte("0123456789abcdef"), 200_000)
	var running sync.WaitGroup
	for range 20 {
		running.Go(func() {
			stream, err := opener.Open(t.Context(), "ada")
			if err != nil {
				t.Error(err)
				return
			}
			defer stream.Close()
			go func() {
				_, _ = stream.Write(content)
				_ = stream.Finish()
			}()
			var reply map[string]string
			if err := ReadMessage(stream, &reply); err != nil || reply["hello"] != "ada" {
				t.Errorf("reply = %v, %v", reply, err)
			}
			hash := sha256.New()
			if _, err := io.Copy(hash, stream); err != nil || !bytes.Equal(hash.Sum(nil), sum(content)) {
				t.Errorf("the content changed: %v", err)
			}
		})
	}
	running.Wait()
}

func sum(content []byte) []byte {
	digest := sha256.Sum256(content)
	return digest[:]
}

func TestFinishedContentSurvivesTheEnd(t *testing.T) {
	opener, _ := connect(t, 10, func(stream *Stream) {
		_, _ = stream.Write(make([]byte, 100_000))
		_ = stream.Finish()
	})
	for range 50 {
		stream, err := opener.Open(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if content, err := io.ReadAll(stream); err != nil || len(content) != 100_000 {
			t.Fatalf("received %d bytes, %v", len(content), err)
		}
		stream.Close()
	}
}

func TestSlowReaderHoldsBackOnlyItsOwnStream(t *testing.T) {
	sent := make(chan int, 1)
	opener, _ := connect(t, 10, func(stream *Stream) {
		var flood bool
		_ = stream.Opening(&flood)
		if !flood {
			_, _ = stream.Write([]byte("quick"))
			_ = stream.Finish()
			return
		}
		count, _ := stream.Write(make([]byte, 10*Window))
		sent <- count
	})
	slow, err := opener.Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		quick, err := opener.Open(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if content, err := io.ReadAll(quick); err != nil || string(content) != "quick" {
			t.Fatalf("content = %q, %v", content, err)
		}
		quick.Close()
	}
	slow.mutex.Lock()
	stored := slow.stored
	slow.mutex.Unlock()
	if stored > Window {
		t.Errorf("%d bytes are stored for a reader that reads nothing", stored)
	}
	slow.Close()
	if count := <-sent; count > Window {
		t.Errorf("%d bytes were sent without credit", count)
	}
}

func TestReasonsAndLimits(t *testing.T) {
	block := make(chan struct{})
	opener, _ := connect(t, 1, func(stream *Stream) {
		var refuse bool
		if _ = stream.Opening(&refuse); refuse {
			stream.End("instance_busy", "Busy.")
			return
		}
		<-block
		<-stream.Context().Done()
	})
	refused, err := opener.Open(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	var fault *Fault
	if _, err := refused.Read(make([]byte, 1)); !errors.As(err, &fault) || fault.Code != "instance_busy" {
		t.Errorf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var held *Stream
	for {
		held, err = opener.Open(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		extra, err := opener.Open(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := extra.Read(make([]byte, 1)); errors.As(err, &fault) && fault.Code == CodeLimit {
			break
		}
	}
	close(block)
	cancel()
	<-held.Context().Done()
}

func TestLostLinkEndsEveryStream(t *testing.T) {
	ended := make(chan struct{})
	opener, acceptor := connect(t, 10, func(stream *Stream) {
		_ = WriteMessage(stream, 1)
		<-stream.Context().Done()
		close(ended)
	})
	stream, err := opener.Open(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var number int
	if err := ReadMessage(stream, &number); err != nil {
		t.Fatal(err)
	}
	acceptor.Close()
	<-ended
	if _, err := stream.Read(make([]byte, 1)); !errors.Is(err, ErrClosed) {
		t.Errorf("err = %v", err)
	}
	<-opener.Done()
	if _, err := opener.Open(t.Context(), 1); !errors.Is(err, ErrClosed) {
		t.Errorf("err = %v", err)
	}
}

func TestEndedStreamWakesItsSender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())

		defer cancel(nil)

		stream := newStream(loose(ctx), 1, nil)

		stream.credit = 0

		// The link has no socket, so the explanation to the peer must not be attempted.
		stream.concluded = true

		done := make(chan error, 1)

		go func() {
			_, err := stream.reserve(1)

			done <- err
		}()

		synctest.Wait()

		select {
		case err := <-done:
			t.Fatalf("the sender did not wait for credit: %v", err)
		default:
		}

		stream.fail(ErrClosed)

		if err := <-done; !errors.Is(err, ErrClosed) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestPeerThatIgnoresCreditEndsTheLink(t *testing.T) {
	stream := newStream(loose(t.Context()), 1, nil)
	var err error
	for count := 0; count <= Window/FrameLimit && err == nil; count++ {
		err = stream.take(make([]byte, FrameLimit))
	}
	if !errors.Is(err, ErrViolation) {
		t.Errorf("err = %v", err)
	}
	if !errors.Is(stream.allow(1), ErrViolation) {
		t.Error("credit beyond the window was accepted")
	}
}

// A server that passes a session on closes the link with its only stream. The peer's reason must survive that, even when
// something is being sent at that moment.
func TestReasonOutlivesTheLink(t *testing.T) {
	sends := map[string]func(*Stream) error{
		"write":  func(stream *Stream) error { _, err := stream.Write([]byte("request")); return err },
		"finish": (*Stream).Finish,
	}

	for name, send := range sends {
		t.Run(name, func(t *testing.T) {
			opener, _ := connect(t, 1, func(stream *Stream) { <-stream.Context().Done() })
			stream, err := opener.Open(t.Context(), "session")
			if err != nil {
				t.Fatal(err)
			}

			context.AfterFunc(stream.Context(), opener.Close)
			opener.writing.Lock()

			result := make(chan error, 1)
			go func() { result <- send(stream) }()

			for busy := false; !busy; time.Sleep(time.Millisecond) {
				stream.mutex.Lock()
				busy = stream.finished || stream.credit < Window
				stream.mutex.Unlock()
			}

			err = opener.dispatch(frameEnd, stream.id, []byte(`{"code":"path_invalid","message":"No."}`))
			<-opener.Done()
			opener.writing.Unlock()

			var fault *Fault
			if sent := <-result; err != nil || !errors.As(sent, &fault) || fault.Code != "path_invalid" {
				t.Fatalf("dispatched: %v, sent: %v", err, sent)
			}
		})
	}
}
