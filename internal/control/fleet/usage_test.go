package fleet_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// measure reports usage beside the machine's ordinary state.
func (machine *machine) measure(t *testing.T, usages ...protocol.Usage) (int, []byte) {
	t.Helper()
	machine.sequence++
	report := protocol.Report{
		Sequence: machine.sequence, Build: "test", Platform: "linux", Labels: machine.labels, Usage: usages,
		Capacity: release.Resources{MemoryBytes: machine.memory, CPUMillis: 100000}, Providers: machine.providers,
	}
	for _, instance := range machine.instances {
		report.Instances = append(report.Instances, instance)
	}

	return machine.send(t, http.MethodPost, protocol.PathReports, report)
}

func (machine *machine) usage(t *testing.T) generated.UsageHistory {
	t.Helper()

	return call[generated.UsageHistory](t, machine.tenant, 200, http.MethodGet, "/agents/"+machine.id.String()+"/usage", nil)
}

func amount(value int64) *int64 { return &value }

func TestUsageIsStoredWithSourceTimeAndFreshness(t *testing.T) {
	world := newWorld(t)
	main := world.main
	node := main.enrol(t, "one", 1<<30)

	empty := node.usage(t).Current
	if empty.Fresh || empty.MeasuredAt != nil || empty.Source != nil || len(empty.Unknown) != 4 {
		t.Fatalf("got %+v before any measurement", empty)
	}

	before := world.clock.now
	if status, content := node.measure(t, protocol.Usage{
		Source: protocol.SourceMachine, Age: 10_000, CPUMillis: amount(0), MemoryBytes: amount(5), MemoryTotal: amount(9),
	}); status != 200 {
		t.Fatalf("report: %d %s", status, content)
	}

	current := node.usage(t).Current
	if !current.Fresh || *current.Source != "machine" || !current.MeasuredAt.Equal(before.Add(-10*time.Second)) {
		t.Fatalf("got %+v", current)
	}
	// Zero was measured. Disk and network were not.
	if current.CPUMillis == nil || *current.CPUMillis != 0 || current.DiskBytes != nil ||
		!slices.Equal(current.Unknown, []generated.UsageMetric{generated.UsageDisk, generated.UsageNetwork}) {
		t.Fatalf("got %+v", current)
	}

	world.clock.advance(100 * time.Second)
	node.report(t)
	if stale := node.usage(t).Current; stale.Fresh || *stale.MemoryBytes != 5 {
		t.Fatalf("an old measurement counts as fresh: %+v", stale)
	}
}

func TestUsageHistoryIsBounded(t *testing.T) {
	world := newWorld(t)
	node := world.main.enrol(t, "one", 1<<30)
	world.clock.mutex.Lock()
	world.clock.now = world.clock.now.Truncate(time.Hour)
	world.clock.mutex.Unlock()

	for minute := range 20 {
		node.measure(t, protocol.Usage{Source: "machine", MemoryBytes: amount(int64(minute))})
		world.clock.advance(time.Minute)
	}

	points := node.usage(t).Points
	if len(points) != 4 || *points[0].MemoryBytes != 4 || *points[3].MemoryBytes != 19 {
		t.Fatalf("got %d points, want the last of every five minutes: %+v", len(points), points)
	}

	// A measurement from an agent that was cut off for long says nothing about now.
	node.measure(t, protocol.Usage{Source: "machine", Age: 3_600_000, MemoryBytes: amount(99)})
	if count := len(node.usage(t).Points); count != 4 {
		t.Fatalf("a late measurement was stored: %d points", count)
	}

	world.clock.advance(25 * time.Hour)
	if history := node.usage(t); len(history.Points) != 0 || history.Current.MeasuredAt != nil {
		t.Fatalf("got %+v after a day", history)
	}
	if err := world.handler.PruneUsage(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := query[int](t, world, "SELECT count(*)::int FROM usage_points"); left != 0 {
		t.Fatalf("%d points were not pruned", left)
	}
}

func TestAgentsMeasureOnlyTheirOwnInstances(t *testing.T) {
	world := newWorld(t)
	main := world.main
	first, second := main.enrol(t, "one", 1<<30), main.enrol(t, "two", 1<<30)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "a", 1<<20))
	world.reconcile(t)
	drain(t, first, second)

	placed := main.instances(t)[0]
	holder, other := first, second
	if *placed.AgentID == second.id {
		holder, other = second, first
	}
	path := "/instances/" + placed.ID.String() + "/usage"

	other.measure(t, protocol.Usage{InstanceID: placed.ID.String(), Source: "docker", CPUMillis: amount(7)})
	if found := call[generated.UsageHistory](t, main, 200, http.MethodGet, path, nil); len(found.Points) != 0 {
		t.Fatalf("another agent's measurement was stored: %+v", found)
	}

	holder.measure(t,
		protocol.Usage{InstanceID: placed.ID.String(), Source: "docker", CPUMillis: amount(8)},
		protocol.Usage{InstanceID: placed.ID.String(), Source: "docker", CPUMillis: amount(9)},
		protocol.Usage{InstanceID: "nonsense", Source: "docker", CPUMillis: amount(9)},
	)
	found := call[generated.UsageHistory](t, main, 200, http.MethodGet, path, nil)
	if !found.Current.Fresh || *found.Current.CPUMillis != 8 || *found.Current.Source != "docker" {
		t.Fatalf("got %+v", found.Current)
	}

	for name, usage := range map[string]protocol.Usage{
		"negative value": {Source: "docker", CPUMillis: amount(-1)},
		"negative age":   {Source: "docker", Age: -1},
		"no source":      {CPUMillis: amount(1)},
	} {
		if status, _ := holder.measure(t, usage); status != 400 {
			t.Errorf("%s: status %d", name, status)
		}
	}

	stranger := world.tenant(t, "stranger")
	stranger.refuse(t, "not_found", http.MethodGet, path, nil)
	stranger.refuse(t, "not_found", http.MethodGet, "/agents/"+holder.id.String()+"/usage", nil)
	main.refuse(t, "not_found", http.MethodGet, "/instances/"+uuid.NewString()+"/usage", nil)
}

func TestCapacityExplainsUnsatisfiedDemand(t *testing.T) {
	world := newWorld(t)
	main := world.main
	main.scale(t, 1, 1)
	began := query[time.Time](t, world, "SELECT now()")
	wanted := main.release(t, main.application, "a", 600)
	main.deploy(t, wanted)
	world.reconcile(t)

	cause := func() generated.CapacityDemand {
		t.Helper()
		capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil)
		if len(capacity.Unsatisfied) != 1 {
			t.Fatalf("got the demand %+v", capacity.Unsatisfied)
		}

		return capacity.Unsatisfied[0]
	}

	demand := cause()
	if demand.Cause != generated.CauseNoAgents || demand.ReleaseID != wanted || demand.Instances != 1 ||
		demand.WaitingSince.Before(began.Add(-time.Second)) || !slices.Contains(demand.Capabilities, "resources") {
		t.Fatalf("got %+v without agents", demand)
	}

	node := main.enrol(t, "one", 500)
	node.providers = []protocol.Provider{{Name: "files", Available: true, Capabilities: []protocol.Capability{"files"}}}
	node.report(t)
	if demand := cause(); demand.Cause != generated.CauseNoMatch {
		t.Fatalf("got %+v with another provider", demand)
	}

	node.providers = docker()
	node.report(t)
	if demand := cause(); demand.Cause != generated.CauseNoRoom || demand.Reasons[0].Code != "insufficient_memory" {
		t.Fatalf("got %+v with a small agent", demand)
	}

	node.providers[0].Available = false
	node.report(t)
	if demand := cause(); demand.Cause != generated.CauseAgentsUnavailable {
		t.Fatalf("got %+v with an unreachable provider", demand)
	}

	node.providers = docker()
	node.memory = 1000
	node.report(t)
	if demand := cause(); demand.Cause != generated.CausePlacing {
		t.Fatalf("got %+v with enough room", demand)
	}

	world.reconcile(t)
	node.measure(t, protocol.Usage{Source: "machine", MemoryBytes: amount(12)})
	capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil)
	host := capacity.Agents[0]
	if len(capacity.Unsatisfied) != 0 || host.Instances != 1 || host.State != generated.AgentStateOnline ||
		*host.Reserved.MemoryBytes != 600 || len(host.Providers) != 1 || *host.Usage.MemoryBytes != 12 || !host.Usage.Fresh {
		t.Fatalf("got %+v after placement", capacity)
	}

	world.clock.advance(time.Hour)
	if host := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil).Agents[0]; host.Usage.Fresh ||
		host.State != generated.AgentStateOffline {
		t.Fatalf("got %+v from a silent agent", host)
	}
}
