package agent

import (
	"fmt"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/telemetry"
)

// tally counts operations for the metrics of this process.
type tally struct {
	mutex sync.Mutex

	operations map[[2]string]int

	// restorations counts those of live files that policy asked for, by outcome.
	restorations map[string]int

	// available holds whether each provider answered the latest report.
	available map[string]bool
}

func newTally() *tally {
	return &tally{
		operations: make(map[[2]string]int), restorations: make(map[string]int), available: make(map[string]bool),
	}
}

func (tally *tally) finish(kind protocol.Kind, status protocol.Status) {
	tally.mutex.Lock()

	defer tally.mutex.Unlock()

	tally.operations[[2]string{string(kind), string(status)}]++
}

func (tally *tally) restore(status protocol.Status) {
	tally.mutex.Lock()

	defer tally.mutex.Unlock()

	tally.restorations[string(status)]++
}

func (tally *tally) mark(provider string, available bool) {
	tally.mutex.Lock()

	defer tally.mutex.Unlock()

	tally.available[provider] = available
}

var (
	describeConnected = prometheus.NewDesc(
		"runtime_agent_connected", "Whether the Runtime server answers this agent.", nil, nil,
	)

	describeOperations = prometheus.NewDesc(
		"runtime_agent_operations_total", "Operations that ended here with a result.", []string{"kind", "status"}, nil,
	)

	describeInstances = prometheus.NewDesc(
		"runtime_agent_instances", "Instances on this agent by their last reported state.", []string{"state"}, nil,
	)

	describeProvider = prometheus.NewDesc(
		"runtime_agent_provider_available", "Whether what instances run with answered the latest report. "+
			"", []string{"provider"}, nil,
	)

	describePolicy = prometheus.NewDesc(
		"runtime_agent_policy_age_seconds", "Time since the Runtime server last confirmed the policy bundle.", nil, nil,
	)

	describeChanges = prometheus.NewDesc(
		"runtime_agent_live_changes", "Managed files that differ from their release where policy detects it.", nil, nil,
	)

	describeRestorations = prometheus.NewDesc(
		"runtime_agent_restorations_total", "Restorations of live files by status.", []string{"status"}, nil,
	)

	describeLapses = prometheus.NewDesc(
		"runtime_agent_noncompliant_instances", "Instances that lacked policy or evidence beyond their grace period.",
		nil, nil,
	)

	describeCPU = prometheus.NewDesc(
		"runtime_agent_machine_cpu_cores", "Processor cores in use on the machine.", nil, nil,
	)

	describeMemory = prometheus.NewDesc(
		"runtime_agent_machine_memory_bytes", "Memory of the machine by kind.", []string{"kind"}, nil,
	)

	describeDisk = prometheus.NewDesc(
		"runtime_agent_machine_disk_bytes", "The disk that holds the agent's data by kind.", []string{"kind"}, nil,
	)

	describeNetwork = prometheus.NewDesc(
		"runtime_agent_machine_network_bytes_per_second", "Traffic of the machine by direction.", []string{"direction"},
		nil,
	)
)

// Describe lists every metric of the agent.
func (agent *Agent) Describe(descriptions chan<- *prometheus.Desc) {
	for _, description := range []*prometheus.Desc{
		describeConnected, describeOperations, describeInstances, describeProvider, describeCPU, describeMemory,
		describeDisk, describeNetwork, describePolicy, describeChanges, describeRestorations, describeLapses,
	} {
		descriptions <- description
	}
}

// Collect reads only what the agent already knows. It names no instance, because their number has no bound. A value
// that was not measured is absent.
func (agent *Agent) Collect(target chan<- prometheus.Metric) {
	send := func(description *prometheus.Desc, value float64, labels ...string) {
		target <- prometheus.MustNewConstMetric(description, prometheus.GaugeValue, value, labels...)
	}

	send(describeConnected, truth(agent.barrier.lifted()))

	states := make(map[protocol.State]int)

	differing, lapsed := 0, 0

	for _, item := range agent.snapshot() {
		states[item.describe().State]++
		differing += int(item.differing.Load())

		if item.settlement().Lapse.Raised > 0 {
			lapsed++
		}
	}

	send(describeChanges, float64(differing))
	send(describeLapses, float64(lapsed))

	if kept := agent.tenure.state(); agent.charter.current() != nil && kept.Confirmed > 0 {
		send(describePolicy, (kept.Total - kept.Confirmed).Seconds())
	}

	for _, state := range []protocol.State{
		protocol.StateStarting, protocol.StateRunning, protocol.StateStopped, protocol.StateFailed,
		protocol.StateDamaged, protocol.StateManaged,
	} {
		send(describeInstances, float64(states[state]), string(state))
	}

	for _, usage := range agent.readings() {
		if usage.InstanceID != "" {
			continue
		}

		if usage.CPUMillis != nil {
			send(describeCPU, float64(*usage.CPUMillis)/1000)
		}

		for _, item := range []struct {
			description *prometheus.Desc
			label       string
			value       *int64
		}{
			{describeMemory, "used", usage.MemoryBytes},
			{describeMemory, "total", usage.MemoryTotal},
			{describeDisk, "used", usage.DiskBytes},
			{describeDisk, "total", usage.DiskTotal},
			{describeNetwork, "received", usage.ReceivedRate},
			{describeNetwork, "sent", usage.SentRate},
		} {
			if item.value != nil {
				send(item.description, float64(*item.value), item.label)
			}
		}
	}

	agent.tally.mutex.Lock()

	defer agent.tally.mutex.Unlock()

	for provider, available := range agent.tally.available {
		send(describeProvider, truth(available), provider)
	}

	for status, number := range agent.tally.restorations {
		target <- prometheus.MustNewConstMetric(
			describeRestorations, prometheus.CounterValue, float64(number), status,
		)
	}

	for key, number := range agent.tally.operations {
		target <- prometheus.MustNewConstMetric(
			describeOperations, prometheus.CounterValue, float64(number), key[0], key[1],
		)
	}
}

func (barrier *barrier) lifted() bool {
	barrier.mutex.Lock()

	defer barrier.mutex.Unlock()

	return barrier.open
}

func truth(value bool) float64 {
	if value {
		return 1
	}

	return 0
}

// expose serves the metrics when an address is configured, and returns a function that stops it.
func (agent *Agent) expose() (func(), error) {
	if agent.settings.Metrics == "" {
		return func() {}, nil
	}

	registry := telemetry.NewRegistry()

	if err := registry.Register(agent); err != nil {
		return nil, fmt.Errorf("register metrics: %w", err)
	}

	return telemetry.Serve(agent.settings.Metrics, registry, agent.logger)
}
