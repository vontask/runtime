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

	// brake ends when the operation is cancelled after commit. Only a drain hook heeds it, because the application has
	// not been stopped yet.
	brake context.Context
	halt  context.CancelCauseFunc

	mutex     sync.Mutex
	sent      moment
	committed bool
	lost      bool
}

// newLease counts from when the claim was sent, because the control plane may have issued the lease at any time since.
func newLease(ctx, work context.Context, clock Clock, sent moment) *lease {
	scope, cancel := context.WithCancelCause(ctx)
	brake, halt := context.WithCancelCause(work)

	return &lease{ctx: scope, cancel: cancel, clock: clock, brake: brake, halt: halt, sent: sent}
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
	} else if errors.Is(cause, errCancelled) {
		hold.halt(cause)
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

func newRecorder(clock Clock, masks []string) *recorder {
	return &recorder{clock: clock, secrets: redactor(masks)}
}

// record is given names, paths, and counts. The redaction only guards against text that a provider or the operating
// system wrote.
func (journey *recorder) record(stage, message string) {
	journey.add(protocol.Event{Stage: stage, Message: message})
}

// report records what one run of a hook did.
func (journey *recorder) report(passage protocol.Passage, message string) {
	journey.add(protocol.Event{Stage: "hook", Message: message, Hook: &passage})
}

// procedure records an event from an installation or upgrade procedure.
func (journey *recorder) procedure(passage protocol.ProcedurePassage, message string) {
	journey.add(protocol.Event{Stage: passage.Name, Message: message, Procedure: &passage})
}

func (journey *recorder) add(event protocol.Event) {
	journey.mutex.Lock()

	defer journey.mutex.Unlock()

	event.Sequence = len(journey.events) + 1
	event.Message = journey.secrets.Replace(event.Message)
	event.At = journey.clock.Now().UTC()

	journey.events = append(journey.events, event)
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
