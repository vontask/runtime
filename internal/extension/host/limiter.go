package host

import (
	"context"
	"sync"
)

type limiter struct {
	slots   chan struct{}
	mu      sync.Mutex
	waiting int
	queue   int
}

func newLimiter(concurrent, queue int) *limiter {
	return &limiter{
		slots: make(chan struct{}, concurrent),
		queue: queue,
	}
}

// acquire takes a slot, waiting while the number of waiting callers is below
// the queue bound and the context remains live. The returned function releases
// the slot and is safe to call once.
func (l *limiter) acquire(ctx context.Context) (func(), error) {
	select {
	case l.slots <- struct{}{}:
		return l.release, nil
	default:
	}

	l.mu.Lock()
	if l.waiting >= l.queue {
		l.mu.Unlock()

		return nil, hostError(KindBusy, "invoke", "concurrency queue is full (%d waiting)", l.queue)
	}

	l.waiting++
	l.mu.Unlock()

	defer func() {
		l.mu.Lock()
		l.waiting--
		l.mu.Unlock()
	}()

	select {
	case l.slots <- struct{}{}:
		return l.release, nil
	case <-ctx.Done():
		return nil, contextError(ctx)
	}
}

func (l *limiter) release() {
	<-l.slots
}

func contextError(ctx context.Context) *Error {
	err := ctx.Err()
	if err == context.DeadlineExceeded {
		return &Error{Kind: KindDeadline, Op: "invoke", Message: "deadline exceeded while waiting for a concurrency slot", Cause: err}
	}

	return &Error{Kind: KindCancelled, Op: "invoke", Message: "cancelled while waiting for a concurrency slot", Cause: err}
}
