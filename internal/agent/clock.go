package agent

import (
	"context"
	"math/rand/v2"
	"time"
)

// Clock supplies time to everything that waits, so tests can advance it.
type Clock interface {
	Now() time.Time

	// Elapsed never goes backwards, whatever happens to the time Now returns.
	Elapsed() time.Duration

	After(delay time.Duration) <-chan time.Time
}

type realtime struct {
	origin time.Time
}

func (realtime) Now() time.Time {
	return time.Now()
}

func (clock realtime) Elapsed() time.Duration {
	return time.Since(clock.origin)
}

func (realtime) After(delay time.Duration) <-chan time.Time {
	return time.After(delay)
}

// moment is an instant on both clocks.
type moment struct {
	elapsed time.Duration
	wall    time.Time
}

func mark(clock Clock) moment {
	return moment{elapsed: clock.Elapsed(), wall: clock.Now().Round(0)}
}

// age returns the larger of the two measurements. The monotonic clock ignores changes to the system clock, and the
// system clock includes time the machine spent suspended.
func (earlier moment) age(clock Clock) time.Duration {
	return max(clock.Elapsed()-earlier.elapsed, clock.Now().Round(0).Sub(earlier.wall))
}

// backoff doubles its delay up to a cap. Jitter stops a fleet from returning together after an outage.
type backoff struct {
	base     time.Duration
	limit    time.Duration
	attempts int
}

func newBackoff() *backoff {
	return &backoff{base: 500 * time.Millisecond, limit: 30 * time.Second}
}

func (delay *backoff) next() time.Duration {
	span := delay.limit

	if shifted := delay.base << min(delay.attempts, 16); shifted < span {
		span = shifted
	}

	delay.attempts++

	return span/2 + rand.N(span/2+1)
}

func (delay *backoff) reset() {
	delay.attempts = 0
}

// pause returns false when ctx ends first.
func pause(ctx context.Context, clock Clock, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-clock.After(delay):
		return ctx.Err() == nil
	}
}
