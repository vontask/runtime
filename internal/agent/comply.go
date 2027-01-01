package agent

import (
	"context"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

const (
	// reminding is how often an instance that stays noncompliant is recorded again.
	reminding = time.Hour

	// haltPolicy says that policy stopped the application, which only an operator starts again.
	haltPolicy = "policy"
)

const codeQuarantined = "instance_quarantined"

// Isolator is implemented by a provider that declares the quarantine capability.
type Isolator interface {
	// Quarantine withdraws the published ports of a running instance without stopping its application. It changes
	// nothing for an instance that is already withdrawn or not running.
	Quarantine(ctx context.Context, instance string) error

	// Readmit publishes the ports again. It never starts anything.
	Readmit(ctx context.Context, instance string) error
}

// lapse is what policy has done to an instance that lacked current policy or space for evidence. Both times are
// readings of the agent's tenure.
type lapse struct {
	// Raised is when the lapse was last recorded, or zero while the instance is compliant.
	Raised time.Duration `json:"raised,omitempty"`

	// Stopped is the beginning of the lapse that a shutdown answered. An operator who starts the application again
	// during the same lapse is not overruled.
	Stopped time.Duration `json:"stopped,omitempty"`

	Quarantined bool `json:"quarantined,omitempty"`
}

// attest keeps track of whether essential evidence can be stored, which every mandate depends on.
func (agent *Agent) attest() {
	if agent.charter.current() == nil {
		return
	}

	sound := agent.journal.Sound(essential)
	unkept := agent.tenure.state().Unkept > 0

	err := agent.tenure.keep()

	if sound == unkept {
		err = agent.tenure.amend(func(kept *reckoning) {
			kept.Unkept = 0

			if !sound {
				kept.Unkept = kept.Total
			}
		})
	}

	if err != nil {
		agent.logger.Error("Recording elapsed time failed.", "error", err)
	}
}

// comply enforces what policy asks for once an instance has lacked current policy or space for evidence for longer than
// the grace period, and ends it when both have returned. The caller must hold busy.
func (agent *Agent) comply(ctx context.Context, item *instance) error {
	settled := item.settlement()
	held := agent.charter.current()
	provider := agent.providers[settled.Provider]

	if provider == nil || settled.Fenced > 0 {
		return nil
	}

	// Without a policy that verifies, whatever is in force stays in force.
	if held == nil {
		return agent.enclose(ctx, item, provider)
	}

	mandate := held.mandates[item.id]

	if mandate != nil && mandate.Placement != settled.Placement {
		return agent.enclose(ctx, item, provider)
	}

	kept := agent.tenure.state()
	action := protocol.ResponseContinue

	var start time.Duration

	if mandate != nil {
		start = mandate.lapsed(kept)
		action = mandate.Noncompliance.Action
	}

	if mandate != nil && kept.Unkept > 0 && (start == 0 || kept.Unkept < start) {
		start = kept.Unkept
	}

	if start == 0 || action == "" || action == protocol.ResponseContinue {
		return agent.excuse(ctx, item, provider)
	}

	grace := time.Duration(mandate.Noncompliance.AfterSeconds) * time.Second

	if kept.Total-start < grace {
		return agent.enclose(ctx, item, provider)
	}

	record := protocol.Record{InstanceID: item.id, ReleaseID: item.active(), PolicyVersion: held.version}

	if settled.Lapse.Raised == 0 || kept.Total-settled.Lapse.Raised >= reminding {
		record.Action = protocol.ActionLapse
		record.Phase = protocol.PhaseObserved

		agent.note(record, essential)

		settled.Lapse.Raised = kept.Total

		// The action must not wait for a disk that may be the reason for it.
		agent.enact(item, settled)
	}

	isolator, able := provider.(Isolator)

	switch {
	case action == protocol.ResponseQuarantine && able:
		if settled.Lapse.Quarantined || !settled.Running {
			return agent.enclose(ctx, item, provider)
		}

		settled.Lapse.Quarantined = true

		agent.enact(item, settled)

		record.Action = protocol.ActionQuarantine

		return agent.witness(record, codeProvider, func() error { return isolator.Quarantine(ctx, item.id) })
	case action == protocol.ResponseShutdown && hasCapability(provider, protocol.CapabilityLifecycle):
		return agent.halt(ctx, item, provider, record, start)
	default:
		return agent.enclose(ctx, item, provider)
	}
}

// halt stops the application once for each lapse.
func (agent *Agent) halt(
	ctx context.Context,
	item *instance,
	provider Provider,
	record protocol.Record,
	start time.Duration,
) error {
	settled := item.settlement()

	if settled.Halted == haltPolicy {
		observation, err := provider.Observe(ctx, item.id)

		// Stopping it failed before.
		if err != nil || !observation.running() {
			return err
		}

		return provider.Stop(ctx, item.id)
	}

	if settled.Lapse.Stopped == start || !settled.Running {
		return nil
	}

	settled.Lapse.Stopped = start
	settled.Running = false
	settled.Crashes = nil
	settled.Halted = haltPolicy

	agent.enact(item, settled)

	defer notify(agent.changed)

	record.Action = protocol.ActionShutdown

	return agent.witness(record, codeProvider, func() error { return provider.Stop(ctx, item.id) })
}

// excuse ends a lapse. An application that was stopped stays stopped.
func (agent *Agent) excuse(ctx context.Context, item *instance, provider Provider) error {
	settled := item.settlement()

	if settled.Lapse == (lapse{}) {
		return nil
	}

	record := protocol.Record{InstanceID: item.id, ReleaseID: item.active()}

	if isolator, able := provider.(Isolator); able && settled.Lapse.Quarantined {
		record.Action = protocol.ActionReadmit

		err := agent.witness(record, codeProvider, func() error { return isolator.Readmit(ctx, item.id) })

		if err != nil {
			return err
		}
	}

	raised := settled.Lapse.Raised > 0
	settled.Lapse = lapse{}

	if err := item.persist(settled); err != nil {
		return err
	}

	notify(agent.changed)

	if raised {
		record.Action = protocol.ActionComply
		record.Phase = protocol.PhaseObserved

		agent.note(record, essential)
	}

	return nil
}

// enclose keeps a quarantined instance withdrawn, because a restart publishes its ports again.
func (agent *Agent) enclose(ctx context.Context, item *instance, provider Provider) error {
	isolator, able := provider.(Isolator)

	if !able || !item.settlement().Lapse.Quarantined {
		return nil
	}

	return isolator.Quarantine(ctx, item.id)
}

// enact records what policy does to an instance, and goes on without the disk when it has to.
func (agent *Agent) enact(item *instance, settled settlement) {
	if err := item.persist(settled); err != nil {
		agent.logger.Error("Recording noncompliance failed.", "instance", item.id, "error", err)

		item.update(func() { item.settled = settled })
	}

	notify(agent.changed)
}

// repairs reports whether an operation of this kind may act on a quarantined instance.
func repairs(kind protocol.Kind) bool {
	switch kind {
	case protocol.KindDeploy, protocol.KindReinstall, protocol.KindStop, protocol.KindRemove, protocol.KindErase:
		return true
	default:
		return false
	}
}
