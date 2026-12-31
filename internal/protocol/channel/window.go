package channel

import (
	"sync"
	"time"
)

const (
	// Window is how much a sender may have in flight when a stream opens. It never becomes less.
	Window = 256 << 10

	// StreamLimit is how far the window of one stream may grow.
	StreamLimit = 16 << 20

	// LinkLimit bounds the windows of all streams of one link together.
	LinkLimit = 64 << 20

	// precision is added to the round trip, because goroutines take turns no faster than this.
	precision = time.Millisecond
)

// Budget bounds the windows of every stream that shares it, and so what peers can make this process store.
type Budget struct {
	limit int

	mutex sync.Mutex

	used int
}

// NewBudget takes a number of bytes. Growth uses at most half of them, so that new streams still find room.
func NewBudget(limit int) *Budget {
	return &Budget{limit: limit}
}

func (budget *Budget) reserve(size int) bool {
	budget.mutex.Lock()

	defer budget.mutex.Unlock()

	if size > budget.limit-budget.used {
		return false
	}

	budget.used += size

	return true
}

// extend serves growth. Nobody gets more than half of what is left for it, so the first streams cannot take it all.
func (budget *Budget) extend(size int) bool {
	budget.mutex.Lock()

	defer budget.mutex.Unlock()

	if size > (budget.limit/2-budget.used)/2 {
		return false
	}

	budget.used += size

	return true
}

func (budget *Budget) release(size int) {
	budget.mutex.Lock()

	defer budget.mutex.Unlock()

	budget.used -= size
}

// window is how much one stream may make this end store. It is judged in rounds, each of which ends when as much as
// the window holds has been read. The stream's mutex guards it.
type window struct {
	size int

	// read counts the bytes of this round, and waited is true once the reader found nothing to read.
	read   int
	waited bool

	began time.Time

	// shrinking gives back part of what is read during this round.
	shrinking bool
}

// demand returns twice what arrives within a round trip, at the rate of a round. The excess keeps the sender busy when
// credit is late, and anything more would only wait in the queues that all streams share. It never returns more than
// twice the size, because a single round says little about a much larger window.
func demand(size int, elapsed time.Duration, trip time.Duration) int {
	return int(2 * float64(size) * min(1, float64(trip)/float64(max(elapsed, 1))))
}

// adapt changes the window and the credit that is owed for it by the same amount. A sender that has to wait for credit
// needs a whole round trip for each window, so a round that took hardly longer shows that the window is too small. A
// reader that never waited needs no more than it has. A peer that delays its heartbeats gains growth up to the limits
// and nothing else.
func (stream *Stream) adapt() {
	window := &stream.window
	link := stream.link

	if window.read >= window.size {
		elapsed := time.Since(window.began)
		trip := time.Duration(link.trip.Load())
		growth := 0

		if trip > 0 && window.waited {
			growth = min(demand(window.size, elapsed, trip+precision), link.ceiling) - window.size
		}

		if growth > window.size/8 && link.extend(growth) {
			window.size += growth
			stream.owed += growth
		}

		window.shrinking = trip > 0 && elapsed > 4*(trip+precision)
		window.read = 0
		window.waited = false
		window.began = time.Now()
	}

	if !window.shrinking {
		return
	}

	// Half of the credit is still returned, because the sender would otherwise take the stream for stalled.
	surplus := min(stream.owed/2, window.size-Window)

	window.size -= surplus
	stream.owed -= surplus

	link.release(surplus)
}

// reserve takes the first window of a stream from both budgets.
func (link *Link) reserve() bool {
	if !link.share.reserve(Window) {
		return false
	}

	if !link.budget.reserve(Window) {
		link.share.release(Window)

		return false
	}

	return true
}

func (link *Link) extend(size int) bool {
	if !link.share.extend(size) {
		return false
	}

	if !link.budget.extend(size) {
		link.share.release(size)

		return false
	}

	return true
}

func (link *Link) release(size int) {
	link.share.release(size)
	link.budget.release(size)
}
