package host

import (
	"sync"
	"time"
)

// Clock supplies the current time to the circuit breaker. Tests can supply a
// controlled implementation through Config.
type Clock interface {
	Now() time.Time
}

// ClockFunc adapts a function to Clock.
type ClockFunc func() time.Time

// Now returns the function's current time.
func (f ClockFunc) Now() time.Time {
	return f()
}

type systemClock struct{}

func (systemClock) Now() time.Time {
	return time.Now()
}

// BreakerState is the observable state of an activation's circuit.
type BreakerState string

const (
	BreakerClosed   BreakerState = "closed"
	BreakerOpen     BreakerState = "open"
	BreakerHalfOpen BreakerState = "half_open"
)

// BreakerStatus is a snapshot of an activation's circuit. Failures counts
// failures inside the current failure window, Total counts every failure since
// the module was opened, and Opened, Retry and Reason describe an open circuit.
type BreakerStatus struct {
	State    BreakerState
	Failures int
	Total    uint64
	Opened   time.Time
	Retry    time.Time
	Reason   string
}

type breaker struct {
	mu       sync.Mutex
	config   BreakerConfig
	clock    Clock
	state    BreakerState
	recent   []time.Time
	total    uint64
	opened   time.Time
	retry    time.Time
	reason   string
	exponent int
}

func newBreaker(config BreakerConfig, clock Clock) *breaker {
	return &breaker{config: config, clock: clock, state: BreakerClosed}
}

func (b *breaker) pruneLocked(now time.Time) {
	cutoff := now.Add(-b.config.Window)
	kept := b.recent[:0]

	for _, at := range b.recent {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}

	b.recent = kept
}

func (b *breaker) allow() (bool, bool, BreakerStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.clock.Now()
	b.pruneLocked(now)

	status := b.statusLocked(now)

	switch b.state {
	case BreakerClosed:
		return true, false, status
	case BreakerHalfOpen:
		return false, false, status
	case BreakerOpen:
		if now.Before(b.retry) {
			return false, false, status
		}

		b.state = BreakerHalfOpen

		return true, true, b.statusLocked(now)
	default:
		return false, false, status
	}
}

func (b *breaker) openLocked(now time.Time, reason string, nextExponent int) {
	b.state = BreakerOpen
	b.exponent = nextExponent
	b.opened = now
	b.retry = now.Add(b.cooldownLocked())

	if reason != "" {
		b.reason = reason
	}
}

func (b *breaker) cooldownLocked() time.Duration {
	cool := b.config.Base
	for i := 0; i < b.exponent && cool < b.config.Cap; i++ {
		cool *= 2
		if cool > b.config.Cap {
			cool = b.config.Cap
		}
	}

	return cool
}

func (b *breaker) success(trial bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == BreakerOpen {
		return
	}

	if b.state == BreakerHalfOpen && !trial {
		return
	}

	b.state = BreakerClosed
	b.recent = b.recent[:0]
	b.opened = time.Time{}
	b.retry = time.Time{}
	b.reason = ""
	b.exponent = 0
}

func (b *breaker) fail(trial bool, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.clock.Now()
	b.total++
	b.pruneLocked(now)

	if b.state == BreakerHalfOpen && trial {
		b.recent = append(b.recent, now)
		b.openLocked(now, reason, b.exponent+1)

		return
	}

	if b.state != BreakerClosed {
		return
	}

	b.recent = append(b.recent, now)
	if len(b.recent) >= b.config.Failures {
		b.openLocked(now, reason, 0)
	}
}

func (b *breaker) abandon(trial bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == BreakerHalfOpen && trial {
		b.state = BreakerOpen
	}
}

func (b *breaker) status() BreakerStatus {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := b.clock.Now()
	b.pruneLocked(now)

	return b.statusLocked(now)
}

func (b *breaker) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.state = BreakerClosed
	b.recent = nil
	b.opened = time.Time{}
	b.retry = time.Time{}
	b.reason = ""
	b.exponent = 0
}

func (b *breaker) statusLocked(now time.Time) BreakerStatus {
	failures := len(b.recent)
	status := BreakerStatus{
		State:    b.state,
		Failures: failures,
		Total:    b.total,
		Opened:   b.opened,
		Retry:    b.retry,
		Reason:   b.reason,
	}

	if b.state == BreakerClosed {
		status.Opened = time.Time{}
		status.Retry = time.Time{}
		status.Reason = ""
	}

	return status
}
