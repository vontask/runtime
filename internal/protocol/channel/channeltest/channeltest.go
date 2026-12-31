// Package channeltest places a slower network between two ends of a connection in a test.
package channeltest

import (
	"net"
	"sync"
	"testing"
	"time"
)

const (
	// segment is how much passes at once, so that a limited rate stays smooth.
	segment = 16 << 10

	// reach bounds what is on its way when the rate has no limit.
	reach = 256 << 20

	// excess is how much a full queue adds to the delay when the rate is limited.
	excess = 50 * time.Millisecond
)

// Route describes the network between a client and a server.
type Route struct {
	// Delay is the time from sending a byte to receiving the answer to it.
	Delay time.Duration

	// Rate limits each direction in bytes for each second. Zero sets no limit.
	Rate int
}

// parcel is content that arrives at a certain time.
type parcel struct {
	content []byte

	due time.Time
}

// Relay returns an address that leads to the target through the route until the test ends. It delays what TCP has
// delivered, so it shows the limits of the protocol above TCP and none of TCP itself.
func Relay(t testing.TB, target string, route Route) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	var mutex sync.Mutex
	var running sync.WaitGroup
	var opened []net.Conn

	closed := false

	keep := func(connections ...net.Conn) bool {
		mutex.Lock()

		defer mutex.Unlock()

		opened = append(opened, connections...)

		return !closed
	}

	running.Go(func() {
		for {
			near, err := listener.Accept()

			if err != nil {
				return
			}

			far, err := net.Dial("tcp", target)

			if err != nil {
				_ = near.Close()

				continue
			}

			if !keep(near, far) {
				_ = near.Close()
				_ = far.Close()

				return
			}

			running.Go(func() { carry(far, near, route) })
			running.Go(func() { carry(near, far, route) })
		}
	})

	t.Cleanup(func() {
		_ = listener.Close()

		mutex.Lock()

		closed = true

		for _, connection := range opened {
			_ = connection.Close()
		}

		mutex.Unlock()

		running.Wait()
	})

	return listener.Addr().String()
}

// carry moves content in one direction until either end fails, and then closes both.
func carry(target net.Conn, source net.Conn, route Route) {
	capacity := reach / segment

	if route.Rate > 0 {
		held := (route.Delay/2 + excess).Seconds() * float64(route.Rate)

		capacity = int(held)/segment + 1
	}

	parcels := make(chan parcel, capacity)

	var delivering sync.WaitGroup

	delivering.Go(func() {
		for parcel := range parcels {
			time.Sleep(time.Until(parcel.due))

			if _, err := target.Write(parcel.content); err != nil {
				_ = source.Close()
			}
		}
	})

	var free time.Time

	for {
		content := make([]byte, segment)
		count, err := source.Read(content)

		if count > 0 {
			if now := time.Now(); free.Before(now) {
				free = now
			}

			if route.Rate > 0 {
				free = free.Add(time.Duration(count) * time.Second / time.Duration(route.Rate))
			}

			parcels <- parcel{content: content[:count], due: free.Add(route.Delay / 2)}
		}

		if err != nil {
			break
		}
	}

	close(parcels)
	delivering.Wait()

	_ = target.Close()
	_ = source.Close()
}
