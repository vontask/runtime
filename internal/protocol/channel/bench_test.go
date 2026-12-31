package channel

import (
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol/channel/channeltest"
)

// The routes delay content above TCP. To include TCP, run the cases without a delay where the network has one, such as
// a Linux container with NET_ADMIN after:
//
//	ip link set lo mtu 1500
//	tc qdisc add dev lo root netem delay 25ms rate 1gbit limit 8000
var routes = []channeltest.Route{
	{},
	{Delay: 10 * time.Millisecond},
	{Delay: 50 * time.Millisecond},
	{Delay: 150 * time.Millisecond},
	{Delay: 50 * time.Millisecond, Rate: 12_500_000},
}

const chunk = 1 << 20

// send writes a number of mebibytes the way a file is copied.
func send(stream *Stream, count int) error {
	content := make([]byte, 32<<10)
	for range count * (chunk / len(content)) {
		if _, err := stream.Write(content); err != nil {
			return err
		}
	}
	return stream.Finish()
}

func receive(stream *Stream, count int) error {
	copied, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, stream, make([]byte, 32<<10))
	if err == nil && copied != int64(count)*chunk {
		err = fmt.Errorf("%d bytes arrived", copied)
	}
	return err
}

// answer serves a transfer as an agent does. The opening message names what it does with the stream.
func answer(count int) func(*Stream) {
	return func(stream *Stream) {
		var access string
		_ = stream.Opening(&access)
		switch access {
		case "download":
			_ = send(stream, count)
		case "upload":
			if receive(stream, count) == nil {
				_ = WriteMessage(stream, true)
				_ = stream.Finish()
			}
		default:
			_, _ = io.Copy(stream, stream)
		}
	}
}

func transfer(ctx context.Context, link *Link, access string, count int) error {
	stream, err := link.Open(ctx, access)
	if err != nil {
		return err
	}
	defer stream.Close()
	if access == "download" {
		return receive(stream, count)
	}
	if err := send(stream, count); err != nil {
		return err
	}
	var done bool
	return ReadMessage(stream, &done)
}

// forward passes streams on as one server does for another.
func forward(link *Link) func(*Stream) {
	return func(near *Stream) {
		var access string
		_ = near.Opening(&access)
		far, err := link.Open(near.Context(), access)
		if err != nil {
			return
		}
		defer far.Close()
		var copying sync.WaitGroup
		copying.Go(func() { _, _ = io.Copy(far, near); _ = far.Finish() })
		_, _ = io.Copy(near, far)
		_ = near.Finish()
		copying.Wait()
	}
}

func name(route channeltest.Route) string {
	return fmt.Sprintf("rtt=%s/mbit=%d", route.Delay, route.Rate*8/1_000_000)
}

// BenchmarkTransfer moves one mebibyte for each iteration through one stream, including the start of the transfer.
func BenchmarkTransfer(b *testing.B) {
	for _, path := range []string{"upload", "download", "forwarded"} {
		for _, route := range routes {
			b.Run(path+"/"+name(route), func(b *testing.B) {
				link, _ := bridge(b, route, 100, answer(b.N))
				access := path
				if path == "forwarded" {
					access = "upload"
					link, _ = bridge(b, route, 100, forward(link))
				}
				b.SetBytes(chunk)
				b.ReportAllocs()
				b.ResetTimer()
				if err := transfer(b.Context(), link, access, b.N); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
			})
		}
	}
}

// BenchmarkConsole measures the exchange of a short line while other streams send all they can.
func BenchmarkConsole(b *testing.B) {
	for _, route := range routes {
		for _, transfers := range []int{0, 1, 8} {
			b.Run(fmt.Sprintf("%s/transfers=%d", name(route), transfers), func(b *testing.B) {
				link, _ := bridge(b, route, 100, answer(1<<20))
				ctx, cancel := context.WithCancel(b.Context())
				var running sync.WaitGroup
				for range transfers {
					running.Go(func() { _ = transfer(ctx, link, "download", 1<<20) })
				}
				console, err := link.Open(ctx, "echo")
				if err != nil {
					b.Fatal(err)
				}
				time.Sleep(3 * time.Second)
				times := make([]time.Duration, 0, b.N)
				line := make([]byte, 80)
				b.ResetTimer()
				for range b.N {
					began := time.Now()
					if _, err := console.Write(line); err != nil {
						b.Fatal(err)
					}
					if _, err := io.ReadFull(console, line); err != nil {
						b.Fatal(err)
					}
					times = append(times, time.Since(began))
				}
				b.StopTimer()
				cancel()
				running.Wait()
				slices.Sort(times)
				b.ReportMetric(float64(times[len(times)/2].Microseconds())/1000, "p50-ms")
				b.ReportMetric(float64(times[len(times)*99/100].Microseconds())/1000, "p99-ms")
			})
		}
	}
}

// BenchmarkConnection copies through a bare TCP connection, to tell the limits of the network from those of a link.
func BenchmarkConnection(b *testing.B) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer listener.Close()
	near, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	defer near.Close()
	far, err := listener.Accept()
	if err != nil {
		b.Fatal(err)
	}
	defer far.Close()
	b.SetBytes(chunk)
	b.ResetTimer()
	go func() {
		content := make([]byte, chunk)
		for range b.N {
			_, _ = far.Write(content)
		}
	}()
	if _, err := io.CopyN(struct{ io.Writer }{io.Discard}, near, int64(b.N)*chunk); err != nil {
		b.Fatal(err)
	}
}
