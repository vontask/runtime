package agent

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/update"
)

const (
	// peeking is the time between two looks at the status of the updater.
	peeking = time.Second

	// conferring is the longest time between two exchanges about updates with the control plane.
	conferring = 30 * time.Second
)

// valve holds back new operations while the agent is about to be replaced. Its zero value is open.
type valve struct {
	mutex sync.Mutex

	// busy counts operations and the requests for one.
	busy int

	// opened is nil while the valve is open, and is closed when it opens again.
	opened chan struct{}
}

// enter waits until the valve is open and returns false when ctx ends first.
func (valve *valve) enter(ctx context.Context) bool {
	for {
		valve.mutex.Lock()

		opened := valve.opened

		if opened == nil {
			valve.busy++
		}

		valve.mutex.Unlock()

		if opened == nil {
			return true
		}

		select {
		case <-ctx.Done():
			return false
		case <-opened:
		}
	}
}

func (valve *valve) leave() {
	valve.mutex.Lock()

	valve.busy--

	valve.mutex.Unlock()
}

// shut lets nothing new begin and reports whether everything has ended.
func (valve *valve) shut() bool {
	valve.mutex.Lock()

	defer valve.mutex.Unlock()

	if valve.opened == nil {
		valve.opened = make(chan struct{})
	}

	return valve.busy == 0
}

func (valve *valve) open() {
	valve.mutex.Lock()

	defer valve.mutex.Unlock()

	if valve.opened != nil {
		close(valve.opened)

		valve.opened = nil
	}
}

// sound proves that every provider answers.
func (agent *Agent) sound(ctx context.Context) error {
	for _, name := range slices.Sorted(maps.Keys(agent.providers)) {
		if _, err := agent.observe(ctx, agent.providers[name]); err != nil {
			agent.logger.Warn("What an instance runs with could not be observed.", "provider", name, "error", err)

			return errors.New("what the instance runs with did not answer: " + name)
		}
	}

	return nil
}

// prove returns once this version may work. A new version first has to show its updater that it can reach its providers
// and the control plane, and claims nothing until the updater has decided to keep it.
func (agent *Agent) prove(ctx context.Context) error {
	healthy := false

	for {
		trial, err := agent.settings.Mailbox.Trial(agent.settings.Build)

		if err == nil && trial == nil {
			return nil
		}

		if err == nil {
			answer := update.Answer{ID: trial.ID, Version: agent.settings.Build}

			if problem := agent.qualify(ctx, healthy); problem != nil {
				answer.Problem = problem.Error()
			} else {
				healthy = true
				answer.Healthy = true
			}

			err = agent.settings.Mailbox.Respond(answer)
		}

		if err != nil {
			agent.logger.Warn("The updater could not be reached.", "error", err)
		}

		if !pause(ctx, agent.clock, peeking) {
			return ctx.Err()
		}
	}
}

func (agent *Agent) qualify(ctx context.Context, healthy bool) error {
	if healthy {
		return nil
	}

	if err := agent.sound(ctx); err != nil {
		return err
	}

	if err := agent.publish(ctx); err != nil {
		agent.logger.Warn("The Runtime server did not accept a report.", "error", err)

		return errors.New("the Runtime server did not accept a report")
	}

	return nil
}

// mediate keeps the updater and the control plane informed about each other.
func (agent *Agent) mediate(ctx context.Context) {
	var told update.Replacement
	var answered update.Answer

	mailbox := agent.settings.Mailbox

	if mailbox == nil {
		return
	}

	spoken := mark(agent.clock)
	due := true

	for {
		status, err := mailbox.Status()

		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			agent.logger.Warn("The status of the updater could not be read.", "error", err)
		}

		present := err == nil
		answer, wanted := agent.respond(ctx, status)

		if wanted && answer != answered {
			if err := mailbox.Respond(answer); err != nil {
				agent.logger.Warn("The updater could not be told how the agent stands.", "error", err)
			} else {
				answered = answer
			}
		}

		if last := status.Replacement; last != nil {
			due = due || last.ID != told.ID || last.Stage != told.Stage || last.State != told.State
		}

		if due || spoken.age(agent.clock) >= conferring {
			spoken = mark(agent.clock)

			if agent.confer(ctx, status, present) {
				due = false

				if status.Replacement != nil {
					told = *status.Replacement
				}
			}
		}

		if !pause(ctx, agent.clock, peeking) {
			return
		}
	}
}

// respond decides what the updater is waiting for. An updater that has fallen silent cannot hold back work for ever.
func (agent *Agent) respond(ctx context.Context, status update.Status) (update.Answer, bool) {
	last := status.Replacement

	if last == nil || last.Ended() || last.From != agent.settings.Build || time.Since(status.ReportedAt) > update.Silence {
		agent.valve.open()

		return update.Answer{}, false
	}

	answer := update.Answer{ID: last.ID, Version: agent.settings.Build}

	switch last.Stage {
	case update.StageDraining:
		answer.Drained = agent.valve.shut()
	case update.StageRestoring:
		agent.valve.open()

		answer.Healthy = agent.barrier.lifted() && agent.sound(ctx) == nil
	case update.StageStopping:
		// The updater is about to end this process.
	default:
		agent.valve.open()

		return update.Answer{}, false
	}

	return answer, answer.Drained || answer.Healthy
}

// confer delivers the journal and passes an order on. It returns false when the control plane did not answer.
func (agent *Agent) confer(ctx context.Context, status update.Status, present bool) bool {
	report := protocol.UpdateReport{Version: agent.settings.Build}

	if present {
		report.Status = &status
		report.Silent = time.Since(status.ReportedAt) > update.Silence
	}

	order, err := agent.client.Confer(ctx, report)

	if err != nil {
		agent.logger.Debug("The Runtime server could not be asked about updates.", "error", err)

		return false
	}

	if order != nil && status.Replacement != nil && status.Replacement.ID == order.ID {
		return true
	}

	// A request that nobody wants any longer, or that no updater reads, must not surprise somebody much later.
	if order == nil || !present || report.Silent {
		if err := agent.settings.Mailbox.Withdraw(); err != nil {
			agent.logger.Warn("A request for an update could not be taken back.", "error", err)
		}

		return true
	}

	if err := agent.settings.Mailbox.Send(update.Request{ID: order.ID, Version: order.Version}); err != nil {
		agent.logger.Warn("The updater could not be asked for a version.", "version", order.Version, "error", err)
	}

	return true
}

// Confer reports how the software of the agent stands and returns what its updater should install, if anything.
func (client *Client) Confer(ctx context.Context, report protocol.UpdateReport) (*protocol.UpdateOrder, error) {
	var order protocol.UpdateOrder

	status, err := client.exchange(ctx, patience, protocol.PathUpdates, report, &order)

	if err != nil || status == http.StatusNoContent {
		return nil, err
	}

	return &order, nil
}
