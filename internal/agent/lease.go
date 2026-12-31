package agent

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

// retrying is the longest renewal interval after a failed attempt. It allows more tries before the lease expires.
const retrying = 3 * time.Second

var (
	errCancelled = errors.New("the operation was cancelled")

	errLost = errors.New("another attempt holds the operation")

	errExpired = errors.New("the lease expired before the operation began")
)

// lease holds the right to begin one attempt. Cancelling its context only affects work before commit.
type lease struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	clock  Clock

	mutex     sync.Mutex
	sent      moment
	committed bool
	lost      bool
}

// newLease counts from when the claim was sent, because the control plane may have issued the lease at any time since.
func newLease(ctx context.Context, clock Clock, sent moment) *lease {
	scope, cancel := context.WithCancelCause(ctx)

	return &lease{ctx: scope, cancel: cancel, clock: clock, sent: sent}
}

// commit marks the point after which the operation runs to completion. Stopping halfway would leave the application
// down, which is worse than finishing work another attempt will repeat. An expired lease cannot commit.
func (hold *lease) commit() error {
	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	hold.expire()

	if hold.ctx.Err() != nil {
		return context.Cause(hold.ctx)
	}

	hold.committed = true

	return nil
}

// expire requires the mutex. It returns how long the lease still lasts, which is zero once nothing can expire.
func (hold *lease) expire() time.Duration {
	if hold.committed || hold.ctx.Err() != nil {
		return 0
	}

	remaining := protocol.LeaseDuration - hold.sent.age(hold.clock)

	if remaining <= 0 {
		hold.cancel(errExpired)

		return 0
	}

	return remaining
}

func (hold *lease) extend(sent moment) {
	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	hold.sent = sent
}

func (hold *lease) revoke(cause error) {
	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	if errors.Is(cause, errLost) {
		hold.lost = true
	}

	if !hold.committed {
		hold.cancel(cause)
	}
}

func (hold *lease) revoked() bool {
	hold.mutex.Lock()

	defer hold.mutex.Unlock()

	return hold.lost
}

func (hold *lease) expired() bool {
	return errors.Is(context.Cause(hold.ctx), errExpired)
}

// guard ends preparation when the lease expires, so that it does not continue for nothing.
func (hold *lease) guard(ctx context.Context) {
	for {
		hold.mutex.Lock()

		remaining := hold.expire()

		hold.mutex.Unlock()

		if remaining == 0 || !pause(ctx, hold.clock, remaining) {
			return
		}
	}
}

// renew keeps the lease until ctx ends. It starts at once, because waiting for the claim may have used most of the
// lease. After the operation has begun it only delivers progress and learns about other attempts.
func (agent *Agent) renew(ctx context.Context, operation protocol.Operation, hold *lease, journey *recorder) {
	for !hold.expired() {
		events := journey.pending()
		renewal := protocol.Renewal{Attempt: operation.Attempt, Placement: operation.Placement, Events: events}
		sent := mark(agent.clock)
		directive, err := agent.client.Renew(ctx, operation.ID, renewal)

		if hasCode(err, codeLost) {
			agent.logger.Warn("The lease was lost.", "operation", operation.ID, "attempt", operation.Attempt)

			hold.revoke(errLost)

			return
		}

		wait := protocol.RenewInterval

		if err != nil {
			wait = retrying/2 + rand.N(retrying/2)
		} else {
			hold.extend(sent)
			journey.acknowledge(len(events))
		}

		if directive.Cancel {
			hold.revoke(errCancelled)
		}

		if !pause(ctx, agent.clock, wait) {
			return
		}
	}
}

// recorder collects progress events and keeps secret values out of them.
type recorder struct {
	clock   Clock
	secrets *strings.Replacer

	mutex  sync.Mutex
	events []protocol.Event
	sent   int
}

func newRecorder(clock Clock, secrets map[string]string) *recorder {
	var pairs []string

	for _, value := range secrets {
		if value != "" {
			pairs = append(pairs, value, "[redacted]")
		}
	}

	return &recorder{clock: clock, secrets: strings.NewReplacer(pairs...)}
}

// record is given names, paths, and counts. The redaction only guards against text that a provider or the operating
// system wrote.
func (journey *recorder) record(stage, message string) {
	journey.mutex.Lock()

	defer journey.mutex.Unlock()

	journey.events = append(journey.events, protocol.Event{
		Sequence: len(journey.events) + 1,
		Stage:    stage,
		Message:  journey.secrets.Replace(message),
		At:       journey.clock.Now().UTC(),
	})
}

func (journey *recorder) pending() []protocol.Event {
	journey.mutex.Lock()

	defer journey.mutex.Unlock()

	return append([]protocol.Event(nil), journey.events[journey.sent:]...)
}

func (journey *recorder) acknowledge(count int) {
	journey.mutex.Lock()

	defer journey.mutex.Unlock()

	journey.sent += count
}

func (journey *recorder) all() []protocol.Event {
	journey.mutex.Lock()

	defer journey.mutex.Unlock()

	return append([]protocol.Event(nil), journey.events...)
}
