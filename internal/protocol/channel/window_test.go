package channel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/vontask/runtime/internal/protocol/channel/channeltest"
)

const trip = 100 * time.Millisecond

// pass receives and reads as much as the window holds, spread over a time. It returns the credit that was given back.
func pass(t *testing.T, stream *Stream, lasting time.Duration, waiting bool) int {
	t.Helper()
	returned := 0
	size := stream.window.size
	buffer := make([]byte, FrameLimit)
	if waiting {
		if count, _, err := stream.drain(buffer); count != 0 || err != nil {
			t.Fatalf("drain = %d, %v", count, err)
		}
	}
	time.Sleep(lasting)
	for range size / FrameLimit {
		if err := stream.take(buffer); err != nil {
			t.Fatal(err)
		}
		_, owed, err := stream.drain(buffer)
		if err != nil {
			t.Fatal(err)
		}
		returned += owed
	}
	return returned
}

func adaptive(ctx context.Context) *Link {
	link := loose(ctx)
	link.ceiling = StreamLimit
	link.trip.Store(int64(trip))
	return link
}

func TestWindowFollowsTheRoundTrip(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := adaptive(t.Context())
		if !link.reserve() {
			t.Fatal("no room")
		}
		stream := newStream(link, 1, nil)
		size := func() int { return stream.window.size }

		pass(t, stream, trip, false)
		if size() != Window {
			t.Errorf("a reader that never waited has a window of %d", size())
		}
		pass(t, stream, 3*trip, true)
		if size() != Window {
			t.Errorf("a slow sender has a window of %d", size())
		}

		credit, received := Window, 0
		for size() < StreamLimit {
			before := size()
			received += before
			credit += pass(t, stream, trip, true)
			if size() != 2*before {
				t.Fatalf("the window went from %d to %d", before, size())
			}
			// Whatever the sender may still send must fit in the window.
			if credit-received != size()-stream.owed {
				t.Fatalf("the sender may send %d into a window of %d with %d owed", credit-received, size(), stream.owed)
			}
		}
		pass(t, stream, trip, true)
		if size() != StreamLimit || link.share.used != StreamLimit || link.budget.used != StreamLimit {
			t.Errorf("window %d, link %d, process %d", size(), link.share.used, link.budget.used)
		}

		for range 100 {
			if returned := pass(t, stream, time.Minute, true); returned == 0 {
				t.Fatal("the sender heard nothing")
			}
		}
		if size() != Window || link.share.used != Window || link.budget.used != Window {
			t.Errorf("after slowing down: window %d, link %d, process %d", size(), link.share.used, link.budget.used)
		}
	})
}

func TestWindowsShareTheirLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := NewBudget(96 << 20)
		var links []*Link
		var streams []*Stream
		for range 3 {
			link := adaptive(t.Context())
			link.budget = budget
			links = append(links, link)
			for id := range uint32(16) {
				if !link.reserve() {
					t.Fatal("no room")
				}
				streams = append(streams, newStream(link, id, nil))
			}
		}
		for range 10 {
			for _, stream := range streams {
				pass(t, stream, trip, true)
			}
		}
		total := 0
		for _, stream := range streams {
			total += stream.window.size
		}
		if total != budget.used || total > budget.limit/2 {
			t.Errorf("%d bytes are allowed and %d counted, with a limit of %d", total, budget.used, budget.limit)
		}
		for _, link := range links {
			if link.share.used > LinkLimit/2 {
				t.Errorf("the windows of one link hold %d", link.share.used)
			}
		}
		// Growth leaves room for new streams, which are refused only at the limit itself.
		opened := 0
		for link := links[0]; link.reserve(); opened++ {
			if link.share.used > LinkLimit {
				t.Fatalf("the windows of one link hold %d", link.share.used)
			}
		}
		if opened < 64 {
			t.Errorf("only %d streams found room", opened)
		}
	})
}

func TestOnlyAgreeingPeersGrow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		link := adaptive(t.Context())
		link.ceiling = Window
		stream := newStream(link, 1, nil)
		for range 5 {
			pass(t, stream, trip, true)
		}
		if stream.window.size != Window {
			t.Errorf("the window for an old peer is %d", stream.window.size)
		}
	})
}

// open returns the only stream of a link that is open.
func open(link *Link) *Stream {
	link.mutex.Lock()
	defer link.mutex.Unlock()
	for _, stream := range link.streams {
		return stream
	}
	return nil
}

func used(budget *Budget) int {
	budget.mutex.Lock()
	defer budget.mutex.Unlock()
	return budget.used
}

func TestTransferOutgrowsTheFirstWindow(t *testing.T) {
	route := channeltest.Route{Delay: 40 * time.Millisecond}
	opener, acceptor := bridge(t, route, 10, answer(64))
	for _, access := range []string{"download", "upload"} {
		receiver := opener
		if access == "upload" {
			receiver = acceptor
		}
		largest := 0
		done := make(chan error, 1)
		began := time.Now()
		go func() { done <- transfer(t.Context(), opener, access, 64) }()
		for running := true; running; {
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
				running = false
			case <-time.After(5 * time.Millisecond):
				if stream := open(receiver); stream != nil {
					stream.mutex.Lock()
					largest = max(largest, stream.window.size)
					stream.mutex.Unlock()
				}
			}
		}
		// The first window alone needs 256 round trips, which is more than ten seconds.
		if elapsed := time.Since(began); largest <= Window || largest > StreamLimit || elapsed > 8*time.Second {
			t.Errorf("%s: a window of %d after %s", access, largest, elapsed)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); used(opener.budget)+used(acceptor.budget) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("closed streams still hold their windows")
		}
	}
	if used(opener.share)+used(acceptor.share) != 0 {
		t.Error("closed streams still hold the link's share")
	}
}

// stranger is a peer that writes frames itself. The link accepts streams.
func stranger(t *testing.T, subprotocols []string, accept func(*Stream)) (*websocket.Conn, *Link, <-chan error) {
	t.Helper()
	links := make(chan *Link, 1)
	ended := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := Accept(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		link := New(socket, 10, NewBudget(1<<30), accept)
		links <- link
		ended <- link.Run(context.Background())
	}))
	//nolint:bodyclose // The library owns the body of an upgraded connection.
	socket, _, err := websocket.Dial(t.Context(), server.URL, &websocket.DialOptions{Subprotocols: subprotocols})
	if err != nil {
		t.Fatal(err)
	}
	link := <-links
	t.Cleanup(func() {
		_ = socket.CloseNow()
		link.Close()
		server.Close()
	})
	return socket, link, ended
}

func put(t *testing.T, socket *websocket.Conn, kind byte, id uint32, payload []byte) error {
	t.Helper()
	content := append(binary.BigEndian.AppendUint32([]byte{kind}, id), payload...)
	return socket.Write(t.Context(), websocket.MessageBinary, content)
}

func TestPeerWithoutTheSubprotocolStillWorks(t *testing.T) {
	received := make(chan int64, 1)
	socket, link, _ := stranger(t, nil, func(stream *Stream) {
		count, _ := io.Copy(io.Discard, stream)
		received <- count
	})
	if link.ceiling != Window {
		t.Fatalf("windows may grow to %d", link.ceiling)
	}
	if err := put(t, socket, frameOpen, 1, []byte("1")); err != nil {
		t.Fatal(err)
	}
	const total = 20 * Window
	credit, sent := Window, 0
	for sent < total {
		if credit >= FrameLimit {
			if err := put(t, socket, frameData, 1, make([]byte, FrameLimit)); err != nil {
				t.Fatal(err)
			}
			sent += FrameLimit
			credit -= FrameLimit
			continue
		}
		_, content, err := socket.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if content[0] == frameCredit {
			credit += int(binary.BigEndian.Uint32(content[header:]))
		}
		// An older peer ends the link when it is given more than this.
		if credit > Window {
			t.Fatalf("the peer was given %d", credit)
		}
	}
	if err := put(t, socket, frameFinish, 1, nil); err != nil {
		t.Fatal(err)
	}
	if count := <-received; count != total {
		t.Errorf("%d bytes arrived", count)
	}
}

func TestHostilePeerEndsOnlyItsLink(t *testing.T) {
	for name, attack := range map[string]func(*websocket.Conn) error{
		"content beyond the window": func(socket *websocket.Conn) error {
			var err error
			for count := 0; count <= Window/FrameLimit && err == nil; count++ {
				err = put(t, socket, frameData, 1, make([]byte, FrameLimit))
			}
			return err
		},
		"credit beyond the limit": func(socket *websocket.Conn) error {
			return put(t, socket, frameCredit, 1, binary.BigEndian.AppendUint32(nil, StreamLimit-Window+1))
		},
		"an oversized frame": func(socket *websocket.Conn) error {
			return put(t, socket, frameData, 1, make([]byte, FrameLimit+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			socket, link, ended := stranger(t, []string{Subprotocol}, func(stream *Stream) {
				<-stream.Context().Done()
			})
			if err := put(t, socket, frameOpen, 1, []byte("1")); err != nil {
				t.Fatal(err)
			}
			if err := attack(socket); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-ended:
				if !errors.Is(err, ErrViolation) && !errors.Is(err, websocket.ErrMessageTooBig) {
					t.Errorf("the link ended with %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the link goes on")
			}
			if held := used(link.budget); held != 0 {
				t.Errorf("the ended link still holds %d", held)
			}
		})
	}
}

func TestConsoleBesideTransfersAndStalledReader(t *testing.T) {
	// The transfers fill this connection. Without turns, the console would wait for megabytes.
	route := channeltest.Route{Delay: 20 * time.Millisecond, Rate: 25_000_000}
	opener, _ := bridge(t, route, 100, answer(1<<20))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	stalled, err := opener.Open(ctx, "download")
	if err != nil {
		t.Fatal(err)
	}
	defer stalled.Close()
	const transfers = 4
	var counts [transfers]int64
	var running sync.WaitGroup
	for index := range counts {
		stream, err := opener.Open(ctx, "download")
		if err != nil {
			t.Fatal(err)
		}
		running.Go(func() { counts[index], _ = io.Copy(io.Discard, stream) })
	}
	console, err := opener.Open(ctx, "echo")
	if err != nil {
		t.Fatal(err)
	}
	var times []time.Duration
	line := make([]byte, 80)
	for began := time.Now(); time.Since(began) < 3*time.Second; {
		asked := time.Now()
		if _, err := console.Write(line); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(console, line); err != nil {
			t.Fatal(err)
		}
		times = append(times, time.Since(asked))
	}
	stalled.mutex.Lock()
	stored := stalled.stored
	stalled.mutex.Unlock()
	cancel()
	running.Wait()

	slices.Sort(times)
	if median := times[len(times)/2]; median > 300*time.Millisecond {
		t.Errorf("a line takes %s beside transfers", median)
	}
	if stored != Window {
		t.Errorf("%d bytes are stored for a reader that reads nothing", stored)
	}
	least, most := slices.Min(counts[:]), slices.Max(counts[:])
	if least < 1<<20 || most > 10*least {
		t.Errorf("transfers moved between %d and %d bytes", least, most)
	}
	t.Logf("median %s, longest %s, transfers %v", times[len(times)/2], times[len(times)-1], counts)
}
