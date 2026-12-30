package agent

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// observing bounds one provider's answer, so a hung engine cannot stop reports.
const observing = 5 * time.Second

// report sends changes and regular reports. The first report after an interruption is sent while synchronising.
func (agent *Agent) report(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-agent.clock.After(protocol.ReportInterval):
		case <-agent.changed:
		}

		if !agent.barrier.pass(ctx) {
			return
		}

		err := agent.publish(ctx)

		if err == nil || ctx.Err() != nil {
			continue
		}

		agent.logger.Warn("Reporting state failed and will be retried.", "error", err)

		if isTransient(err) {
			agent.sever()

			continue
		}

		// A burst of changes must not become a burst of refused requests.
		if !pause(ctx, agent.clock, protocol.ReportInterval/2) {
			return
		}
	}
}

func (agent *Agent) publish(ctx context.Context) error {
	report := agent.compile(ctx)

	var err error

	report.Sequence, err = agent.sequence.Next()

	if err != nil {
		return err
	}

	return agent.client.Report(ctx, report)
}

// compile lists every known instance. One whose provider did not answer keeps its last observation, and the provider is
// marked unavailable so the control plane knows not to trust it.
func (agent *Agent) compile(ctx context.Context) protocol.Report {
	report := protocol.Report{
		Build:     agent.settings.Build,
		Platform:  platform(),
		Labels:    agent.settings.Labels,
		Providers: []protocol.Provider{},
		Instances: []protocol.Instance{},
	}

	var detected release.Resources

	for _, name := range slices.Sorted(maps.Keys(agent.providers)) {
		provider := agent.providers[name]
		described := protocol.Provider{Name: name, Available: true, Capabilities: provider.Capabilities()}
		resources, err := agent.observe(ctx, provider)

		if err != nil {
			agent.logger.Warn("A provider could not be observed.", "provider", name, "error", err)

			described.Available = false
			described.Message = "The provider did not answer."
		}

		detected.MemoryBytes = max(detected.MemoryBytes, resources.MemoryBytes)
		detected.CPUMillis = max(detected.CPUMillis, resources.CPUMillis)

		report.Providers = append(report.Providers, described)
	}

	for _, item := range agent.snapshot() {
		report.Instances = append(report.Instances, item.describe())
	}

	if detected.CPUMillis == 0 {
		detected.CPUMillis = int64(runtime.NumCPU()) * 1000
	}

	if agent.settings.Capacity.MemoryBytes > 0 {
		detected.MemoryBytes = agent.settings.Capacity.MemoryBytes
	}

	if agent.settings.Capacity.CPUMillis > 0 {
		detected.CPUMillis = agent.settings.Capacity.CPUMillis
	}

	report.Capacity = detected

	return report
}

// observe refreshes every instance that belongs to provider. It changes nothing when the provider's answer is
// incomplete.
func (agent *Agent) observe(ctx context.Context, provider Provider) (release.Resources, error) {
	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	resources, err := provider.Probe(scope)

	if err != nil {
		return release.Resources{}, err
	}

	// Instances added while the provider answers are missing from that answer for a reason other than removal.
	known := agent.snapshot()
	found, err := provider.List(scope)

	if err != nil {
		return resources, err
	}

	name := provider.Name()
	controlled := hasCapability(provider, protocol.CapabilityLifecycle)

	for _, item := range known {
		if item.settlement().Provider != name {
			continue
		}

		if _, exists := found[item.id]; exists {
			continue
		}

		if !controlled {
			item.update(func() { item.observed = Observation{Exists: true, State: protocol.StateManaged} })

			continue
		}

		item.update(func() { item.observed = Observation{State: protocol.StateStopped} })

		if _, err := os.Stat(item.directory); errors.Is(err, fs.ErrNotExist) && item.attempt() {
			agent.forget(item)
			item.free()
		}
	}

	for id, observation := range found {
		if !identifier.MatchString(id) {
			continue
		}

		item := agent.obtain(id)

		item.update(func() {
			item.observed = observation

			if item.settled.Provider == "" {
				item.settled.Provider = name
			}
		})
	}

	return resources, nil
}

// maintain retries recovery, re-checks readiness of restarted applications, and looks for drift.
func (agent *Agent) maintain(ctx context.Context) {
	for {
		for _, item := range agent.snapshot() {
			if ctx.Err() != nil {
				return
			}

			// An operation that holds the instance does all of this itself.
			if item.attempt() {
				agent.inspect(ctx, item)
				item.free()
			}
		}

		if !pause(ctx, agent.clock, protocol.ReportInterval) {
			return
		}
	}
}

// inspect requires the caller to hold busy.
func (agent *Agent) inspect(ctx context.Context, item *instance) {
	// A container without local files belongs to lost state. Only a deployment can say what it should contain.
	if _, err := os.Stat(item.directory); err != nil {
		return
	}

	item.mutex.Lock()

	recovered := item.recovered
	damaged := item.damage != ""
	audited := item.audited
	retry := item.retry

	item.mutex.Unlock()

	if !recovered {
		// Every attempt adds evidence, so a provider that stays down must not use up the journal.
		if agent.clock.Elapsed() < retry {
			return
		}

		if err := agent.repair(ctx, item); err != nil {
			agent.logger.Error("Recovering an instance failed and will be retried.", "instance", item.id, "error", err)

			item.update(func() {
				item.failures++
				item.retry = agent.clock.Elapsed() + min(protocol.ReportInterval<<min(item.failures, 8), auditing)
			})
		}

		return
	}

	if damaged {
		return
	}

	engine, err := agent.open(item)

	if err != nil {
		agent.logger.Error("Opening an instance failed.", "instance", item.id, "error", err)

		return
	}

	defer engine.Close()

	if agent.clock.Elapsed()-audited >= auditing {
		if err := agent.refresh(item, engine); err != nil {
			agent.logger.Error("Checking for drift failed.", "instance", item.id, "error", err)
		}
	}

	provider := agent.providers[item.settlement().Provider]

	if provider == nil || !hasCapability(provider, protocol.CapabilityReadiness) {
		return
	}

	scope, cancel := context.WithTimeout(ctx, observing)

	defer cancel()

	observation, err := provider.Observe(scope, item.id)

	if err != nil || !observation.running() {
		return
	}

	item.mutex.Lock()

	previous := item.observed.Process
	ready := item.ready == observation.Process

	item.mutex.Unlock()

	// A process seen in two passes has stayed up, which is all that the running check can establish.
	if ready || previous != observation.Process {
		return
	}

	spec, err := agent.specify(item, engine)

	if err != nil || provider.Ready(scope, spec, observation) != nil {
		return
	}

	item.update(func() {
		item.observed = observation
		item.ready = observation.Process
	})

	notify(agent.changed)
}
