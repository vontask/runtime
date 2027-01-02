package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// spread separates the first reconnection attempts of agents that lost the control plane at the same moment.
	spread = 5 * time.Second

	// volume is how many records one batch may hold.
	volume = 100

	// drains is how many batches are sent before other work resumes. A longer journal drains alongside it.
	drains = 10

	// blocked is how long claiming waits before it checks a full or unwritable journal again.
	blocked = 5 * time.Second
)

// errStalled marks a fault that new contact with the control plane would not solve.
var errStalled = errors.New("evidence cannot be delivered")

// contact remembers whether the control plane answers, and records when that changes for longer than a lease.
type contact struct {
	clock   Clock
	journal *Journal
	reached atomic.Bool

	mutex sync.Mutex
	last  moment
	lost  bool
}

func (contact *contact) hear(reached bool) {
	contact.mutex.Lock()

	defer contact.mutex.Unlock()

	contact.reached.Store(reached)

	record := protocol.Record{Phase: protocol.PhaseObserved}

	switch {
	case reached && contact.lost:
		record.Action = protocol.ActionRegained
	case !reached && !contact.lost && contact.last.age(contact.clock) >= protocol.LeaseDuration:
		record.Action = protocol.ActionLost
	}

	if reached {
		contact.last = mark(contact.clock)
	}

	if record.Action != "" {
		contact.lost = !reached

		// A record that cannot be kept is already counted as lost.
		_ = contact.journal.Append(record, ordinary)
	}
}

// barrier holds back claims, reports, and results until the agent has caught up with the control plane.
type barrier struct {
	mutex   sync.Mutex
	open    bool
	passage chan struct{}
}

func newBarrier() *barrier {
	return &barrier{passage: make(chan struct{})}
}

func (barrier *barrier) lift() {
	barrier.mutex.Lock()

	defer barrier.mutex.Unlock()

	if !barrier.open {
		barrier.open = true

		close(barrier.passage)
	}
}

func (barrier *barrier) shut() {
	barrier.mutex.Lock()

	defer barrier.mutex.Unlock()

	if barrier.open {
		barrier.open = false
		barrier.passage = make(chan struct{})
	}
}

// pass waits until the barrier is open and returns false when ctx ends first.
func (barrier *barrier) pass(ctx context.Context) bool {
	barrier.mutex.Lock()

	passage := barrier.passage

	barrier.mutex.Unlock()

	select {
	case <-ctx.Done():
		return false
	case <-passage:
		return ctx.Err() == nil
	}
}

// link repeats the reconnection order whenever contact was interrupted.
func (agent *Agent) link(ctx context.Context) {
	delay := newBackoff()

	for {
		// An interruption reported before this attempt says nothing about its outcome.
		select {
		case <-agent.severed:
		default:
		}

		wait := time.Duration(0)

		if agent.synchronise(ctx) {
			agent.barrier.lift()

			began := mark(agent.clock)

			select {
			case <-ctx.Done():
				return
			case <-agent.severed:
			}

			agent.barrier.shut()

			if began.age(agent.clock) >= protocol.LeaseDuration {
				delay.reset()
			}

			wait = rand.N(spread)
		}

		if !pause(ctx, agent.clock, wait+delay.next()) {
			return
		}
	}
}

// sever sends the agent back through the reconnection order.
func (agent *Agent) sever() {
	agent.barrier.shut()

	notify(agent.severed)
}

// synchronise obtains current policy, then delivers evidence, held results, a complete report, and live changes. It
// returns false when contact failed.
func (agent *Agent) synchronise(ctx context.Context) bool {
	err := agent.consult(ctx)

	if errors.Is(err, errUnheard) {
		agent.complain(ctx, err)

		return false
	}

	// The agent keeps the bundle that it has, and asks again later.
	if err != nil {
		agent.complain(ctx, err)

		notify(agent.outdated)
	}

	for range drains {
		progress, err := agent.testify(ctx)

		if unreachable(err) {
			agent.complain(ctx, err)

			return false
		}

		// Evidence the control plane refuses is kept and retried, but does not hold back everything else.
		if err != nil || !progress {
			break
		}
	}

	if !agent.flush(ctx) {
		return false
	}

	err = agent.publish(ctx)

	if err == nil {
		_, err = agent.submit(ctx)
	}

	if err == nil {
		return true
	}

	agent.complain(ctx, err)

	return !isTransient(err)
}

func (agent *Agent) complain(ctx context.Context, err error) {
	if ctx.Err() == nil {
		agent.logger.Warn("Synchronising with the Runtime server failed and will be retried.", "error", err)
	}
}

func unreachable(err error) bool {
	return err != nil && isTransient(err) && !errors.Is(err, errStalled)
}

// drain sends new evidence as it is recorded.
func (agent *Agent) drain(ctx context.Context) {
	delay := newBackoff()
	delay.limit = auditing

	for agent.barrier.pass(ctx) {
		progress, err := agent.testify(ctx)

		if unreachable(err) {
			agent.sever()

			continue
		}

		if err != nil {
			agent.logger.Error("Evidence was not accepted. It is kept and will be retried.", "error", err)

			if !pause(ctx, agent.clock, delay.next()) {
				return
			}

			continue
		}

		delay.reset()

		if progress {
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-agent.journal.arrived:
		}
	}
}

// testify sends the oldest batch and reports whether the control plane accepted anything.
func (agent *Agent) testify(ctx context.Context) (bool, error) {
	// Batches sent at the same time would repeat each other.
	agent.testifying.Lock()

	defer agent.testifying.Unlock()

	batch, exists, err := agent.journal.Batch(volume)

	if err != nil {
		return false, fmt.Errorf("%w: %w", errStalled, err)
	}

	if !exists {
		return false, nil
	}

	receipt, err := agent.client.Testify(ctx, batch)

	if err != nil {
		return false, err
	}

	progress, err := agent.journal.Acknowledge(batch, receipt)

	if err != nil {
		return false, fmt.Errorf("%w: %w", errStalled, err)
	}

	if !progress {
		return false, fmt.Errorf("%w: the Runtime server acknowledged none of it", errStalled)
	}

	return true, nil
}

// admit waits until the control plane is current and the journal can record more work.
func (agent *Agent) admit(ctx context.Context) bool {
	warned := false

	for agent.barrier.pass(ctx) {
		if agent.journal.Admits() {
			// Asking the journal can wait for the disk, and contact may have been lost in the meantime.
			if agent.barrier.lifted() {
				return true
			}

			continue
		}

		if !warned {
			agent.logger.Error("The evidence journal is full or unwritable. No work is claimed until that changes.")

			warned = true
		}

		if !pause(ctx, agent.clock, blocked) {
			return false
		}
	}

	return false
}

// note keeps a record. Work that has already begun continues without it, and the journal counts the loss.
func (agent *Agent) note(record protocol.Record, need urgency) {
	if err := agent.journal.Append(record, need); err != nil {
		agent.logger.Error("An event could not be recorded.", "action", record.Action, "error", err)
	}
}

// witness records an action before it begins and its outcome afterwards. The outcome is left out when shutdown
// interrupts the action, because nobody knows it yet.
func (agent *Agent) witness(record protocol.Record, code string, act func() error) error {
	if record.Exchange != nil {
		exchange := *record.Exchange
		record.Exchange = &exchange
		record.Exchange.Verification = protocol.VerificationPending
	}

	record.Phase = protocol.PhaseAnnounced

	agent.note(record, essential)

	err := act()

	if errors.Is(err, context.Canceled) {
		return err
	}

	record.Phase = protocol.PhaseEnded
	record.Outcome, record.Code = judge(err, code)

	if record.Exchange != nil {
		if err == nil {
			record.Exchange.Verification = protocol.VerificationVerified
		} else {
			record.Exchange.Verification = protocol.VerificationUnverified
		}
	}

	agent.note(record, essential)

	return err
}
