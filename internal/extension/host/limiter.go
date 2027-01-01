package host

import (
	"context"
	"sync"
)

// limiter bounds concurrent calls, queued callers and, for the global limiter, the total guest memory
// reserved by running calls. memoryLimit zero leaves memory unbounded, as for a per-module limiter
// whose calls are already bounded by the global one.
type limiter struct {
	mu          sync.Mutex
	changed     chan struct{}
	limit       int
	queue       int
	waiting     int
	active      int
	memoryLimit int64
	memoryUsed  int64
}

func newLimiter(concurrent, queue int) *limiter {
	return &limiter{
		changed: make(chan struct{}),
		limit:   concurrent,
		queue:   queue,
	}
}

func newMemoryLimiter(concurrent, queue int, memoryLimit int64) *limiter {
	return &limiter{
		changed:     make(chan struct{}),
		limit:       concurrent,
		queue:       queue,
		memoryLimit: memoryLimit,
	}
}

// acquire takes one call slot without reserving guest memory.
func (l *limiter) acquire(ctx context.Context) (func(), error) {
	return l.acquireMemory(ctx, 0)
}

// acquireMemory takes one call slot and reserves memory for the call. While the limit or the memory
// budget is exhausted the caller waits in the queue, which is bounded by the queue limit. The returned
// function releases the slot and reservation and is safe to call once.
func (l *limiter) acquireMemory(ctx context.Context, memory int64) (func(), error) {
	if l.memoryLimit > 0 && memory > l.memoryLimit {
		return nil, hostError(KindBusy, "invoke", "call requires %d bytes of guest memory, more than the global budget of %d bytes", memory, l.memoryLimit)
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, contextError(ctx)
		}

		l.mu.Lock()
		if l.active < l.limit && (l.memoryLimit <= 0 || l.memoryUsed+memory <= l.memoryLimit) {
			l.active++
			l.memoryUsed += memory
			l.mu.Unlock()

			return l.release(memory), nil
		}

		if l.waiting >= l.queue {
			l.mu.Unlock()

			return nil, hostError(KindBusy, "invoke", "concurrency queue is full (%d waiting)", l.queue)
		}

		l.waiting++
		changed := l.changed
		l.mu.Unlock()

		select {
		case <-ctx.Done():
			l.mu.Lock()
			l.waiting--
			l.mu.Unlock()

			return nil, contextError(ctx)
		case <-changed:
			l.mu.Lock()
			l.waiting--
			l.mu.Unlock()
		}
	}
}

func (l *limiter) release(memory int64) func() {
	return func() {
		l.mu.Lock()
		l.active--
		l.memoryUsed -= memory
		close(l.changed)
		l.changed = make(chan struct{})
		l.mu.Unlock()
	}
}

func contextError(ctx context.Context) *Error {
	err := ctx.Err()
	if err == context.DeadlineExceeded {
		return &Error{Kind: KindDeadline, Op: "invoke", Message: "deadline exceeded while waiting for a concurrency slot", Cause: err}
	}

	return &Error{Kind: KindCancelled, Op: "invoke", Message: "cancelled while waiting for a concurrency slot", Cause: err}
}
