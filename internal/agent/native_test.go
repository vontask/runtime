package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

var everyLimit = []protocol.Capability{
	protocol.CapabilityDiskLimit, protocol.CapabilityMemoryLimit, protocol.CapabilityProcessorLimit, protocol.CapabilityProcessLimit, protocol.CapabilityTrafficLimit,
}

// warden adds limits and exits to the provider held in memory.
type warden struct {
	*engine
	enforced []protocol.Capability
	exits    map[string]*Exit
	stream   chan Exit
	past     []Exit
	output   string
	layer    int64
}

func newGuarded(r *rig) *warden {
	provider := &warden{engine: r.engine, enforced: everyLimit, exits: map[string]*Exit{}, stream: make(chan Exit, 8)}
	r.provider = provider

	return provider
}

func (fake *warden) Enforce(context.Context) ([]protocol.Capability, error) {
	return fake.enforced, nil
}

func (fake *warden) Weigh(context.Context, string) (int64, error) { return fake.layer, nil }

func (fake *warden) Watch(ctx context.Context, since time.Time, tell func(Exit)) error {
	fake.with(func() {
		for _, exit := range fake.past {
			if exit.At.After(since) {
				fake.stream <- exit
			}
		}
		fake.past = nil
	})
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case exit := <-fake.stream:
			tell(exit)
		}
	}
}

func (fake *warden) Examine(_ context.Context, instance string) (*Exit, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	item, exit := fake.processes[instance], fake.exits[instance]
	if item == nil || item.running || item.spec.Workload.Crash == nil || exit == nil || exit.Process != fmt.Sprint(item.number) {
		return nil, nil
	}

	return exit, nil
}

func (fake *warden) Recall(context.Context, Exit) (string, error) { return fake.output, nil }

// crash ends the application by itself, once it runs, and says whether anybody hears about it at once.
func (fake *warden) crash(r *rig, instance string, code int, heard bool) {
	r.t.Helper()
	var exit Exit
	r.until("the application runs", func() bool {
		found := false
		fake.with(func() {
			if item := fake.processes[instance]; item != nil && item.running {
				item.running, found = false, true
				exit = Exit{Instance: instance, Process: fmt.Sprint(item.number), Started: item.started, At: fake.clock.Now(), Code: code}
				fake.exits[instance] = &exit
			}
		})

		return found
	})
	if heard {
		fake.stream <- exit
	}
}

func (r *rig) native(id, content string, change func(*release.Workload)) *protocol.Release {
	r.t.Helper()
	source := r.release(id, id, content)
	source.Manifest.Format = release.FormatNative
	change(&source.Manifest.Workload)
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func (r *rig) crashes() (crashes []protocol.Crash) {
	r.plane.with(func() {
		for _, report := range r.plane.reports {
			crashes = append(crashes, report.Crashes...)
		}
	})

	return crashes
}

func (r *rig) settled(id string) (settled settlement) {
	_ = readRecord(filepath.Join(r.directory, "instances", id, "instance.json"), &settled)

	return settled
}

// A crash policy restarts an application as often as it allows, across a restart of the agent in the middle, and every
// crash is reported exactly once with output that holds no secret.
func TestCrashPolicyStopsALoop(t *testing.T) {
	r := newRig(t)
	provider := newGuarded(r)
	provider.output = "connecting with hunter2\nfailed"
	var broken atomic.Bool
	r.fault = func(step string) error {
		if step == "crash:record" && broken.Load() {
			return errors.New("the power failed")
		}

		return nil
	}
	stop := r.start()
	// The rig skips ahead to the next timer, by an hour at times, so the period must outlast every such jump.
	policy := &release.Crash{Restarts: 2, PeriodSeconds: 1 << 30}
	succeed(t, r.deploy("o1", r.native("r1", "first", func(workload *release.Workload) { workload.Crash = policy })))
	provider.crash(r, "i1", 1, true)
	r.until("the first crash is delivered", func() bool { return len(r.crashes()) == 1 })
	// The second one is recorded, but the agent stops before it can count it.
	broken.Store(true)
	provider.crash(r, "i1", 1, false)
	r.until("the second crash is noticed", func() bool { return strings.Contains(r.logs.String(), "the power failed") })
	stop()
	broken.Store(false)
	stop = r.start()
	r.until("the application runs again", func() bool { return count(r.engine.history(), "start r1") == 3 })
	// The third happens while no agent runs. The next one finds it and leaves the application stopped.
	stop()
	provider.crash(r, "i1", 137, false)
	r.start()
	report := r.latest(func(report protocol.Report) bool {
		return len(report.Instances) == 1 && report.Instances[0].State == protocol.StateFailed
	})
	if !strings.Contains(report.Instances[0].Message, "crash policy") || count(r.engine.history(), "start r1") != 3 || r.settled("i1").Running {
		t.Fatalf("instance = %+v, history = %v", report.Instances[0], r.engine.history())
	}
	r.until("every crash is delivered", func() bool { return len(r.crashes()) >= 3 })
	seen := map[string]protocol.Crash{}
	for _, crash := range r.crashes() {
		seen[crash.ID] = crash
		if strings.Contains(crash.Output, "hunter2") || !strings.Contains(crash.Output, "failed") || crash.ReleaseID != "r1" {
			t.Errorf("crash = %+v", crash)
		}
		if crash.Restarted != (crash.ExitCode == 1) {
			t.Errorf("crash = %+v", crash)
		}
	}
	if len(seen) != 3 {
		t.Errorf("crashes = %v", seen)
	}
	// Somebody starts it again, which also forgives what happened before.
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindStart})
	succeed(t, r.result("o2"))
	provider.crash(r, "i1", 1, true)
	r.until("it is restarted again", func() bool { return count(r.engine.history(), "start r1") == 5 })
}

func TestCrashPolicyDistinguishesOtherExits(t *testing.T) {
	r := newRig(t)
	provider := newGuarded(r)
	stop := r.start()
	policy := func(workload *release.Workload) { workload.Crash = &release.Crash{Restarts: 0, IgnoreClean: true} }
	succeed(t, r.deploy("o1", r.native("r1", "first", policy)))
	stop()
	// The machine went down, which is nobody's crash.
	provider.crash(r, "i1", 137, false)
	now := r.clock.Now().Add(time.Hour)
	r.booted = func() time.Time { return now }
	stop = r.start()
	r.until("the application runs after the reboot", func() bool { return count(r.engine.history(), "start r1") == 2 })
	stop()
	r.booted = func() time.Time { return time.Time{} }
	// Neither is an exit that the engine caused by restarting.
	provider.crash(r, "i1", 137, false)
	provider.with(func() { provider.exits["i1"].Severed = true })
	r.start()
	r.until("the application runs after the engine's restart", func() bool { return count(r.engine.history(), "start r1") == 3 })
	provider.crash(r, "i1", 0, true)
	r.until("a clean exit is accepted", func() bool { settled := r.settled("i1"); return !settled.Running && settled.Halted == "" })
	if len(r.crashes()) != 0 || count(r.engine.history(), "start r1") != 3 {
		t.Fatalf("crashes = %v, history = %v", r.crashes(), r.engine.history())
	}
	// Without a policy, the provider restarts the application and the agent only records the exit.
	succeed(t, r.deploy("o2", r.release("r2", "two", "second")))
	r.clock.advance(time.Second)
	provider.stream <- Exit{Instance: "i1", Process: "x", At: time.Now().Add(time.Hour), Code: 3}
	r.until("the exit is delivered", func() bool { return len(r.crashes()) == 1 })
}

// Volumes survive releases and the removal of their instance. Only an operation of its own deletes them, and an
// interrupted one can be repeated.
func TestVolumesAreErasedOnlyOnRequest(t *testing.T) {
	r := newRig(t)
	newGuarded(r)
	var broken atomic.Bool
	r.fault = func(step string) error {
		if step == "erase:retired" && broken.Load() {
			return errors.New("the power failed")
		}

		return nil
	}
	stop := r.start()
	volumes := func(workload *release.Workload) {
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/data/world"}}
	}
	succeed(t, r.deploy("o1", r.native("r1", "first", volumes)))
	saved := filepath.Join(r.directory, "volumes", "i1", "world", "level.dat")
	if err := os.WriteFile(saved, []byte("saved"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept := func() bool { _, err := os.Stat(saved); return err == nil }
	succeed(t, r.deploy("o2", r.native("r2", "second", volumes)))
	r.push(protocol.Operation{ID: "o3", Kind: protocol.KindErase})
	if result := r.result("o3"); result.Code != codePresent || !kept() {
		t.Fatalf("result = %+v", result)
	}
	r.push(protocol.Operation{ID: "o4", Kind: protocol.KindRemove})
	succeed(t, r.result("o4"))
	r.clock.advance(weighing)
	report := r.latest(func(report protocol.Report) bool {
		return len(report.Retained) == 1 && len(report.Retained[0].Volumes) == 1 && report.Retained[0].Volumes[0].Bytes != nil
	})
	if left := report.Retained[0]; left.InstanceID != "i1" || !left.Files || *left.Volumes[0].Bytes != 5 || !kept() {
		t.Fatalf("retained = %+v", left)
	}
	broken.Store(true)
	r.push(protocol.Operation{ID: "o5", Kind: protocol.KindErase})
	if result := r.result("o5"); result.Status != protocol.StatusFailed || r.retired("i1") != 1 {
		t.Fatalf("result = %+v", result)
	}
	stop()
	broken.Store(false)
	r.start()
	r.push(protocol.Operation{ID: "o6", Kind: protocol.KindErase})
	succeed(t, r.result("o6"))
	if kept() || r.retired("i1") != 0 {
		t.Fatal("retained data is still there")
	}
	r.latest(func(report protocol.Report) bool { return len(report.Retained) == 0 && len(report.Instances) == 0 })
}

func TestStorageLimitStopsAnApplication(t *testing.T) {
	r := newRig(t)
	provider := newGuarded(r)
	limited := func(bytes int64) func(*release.Workload) {
		return func(workload *release.Workload) {
			workload.Limits.DiskBytes = bytes
			workload.Volumes = []release.Volume{{Name: "world", Mount: "/world", SizeBytes: 100}}
		}
	}
	r.start()
	succeed(t, r.deploy("o1", r.native("r1", "first", limited(1000))))
	path := filepath.Join(r.directory, "volumes", "i1", "world", "level.dat")
	if err := os.WriteFile(path, make([]byte, 101), 0o600); err != nil {
		t.Fatal(err)
	}
	r.latest(func(report protocol.Report) bool {
		return len(report.Instances) == 1 && report.Instances[0].State == protocol.StateFailed
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindStart})
	if result := r.result("o2"); result.Code != codeExceeded || !strings.Contains(result.Message, "volume world") {
		t.Fatalf("result = %+v", result)
	}
	if err := os.WriteFile(path, make([]byte, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	r.push(protocol.Operation{ID: "o3", Kind: protocol.KindStart})
	succeed(t, r.result("o3"))
	provider.with(func() { provider.layer = 1000 })
	r.latest(func(report protocol.Report) bool { return report.Instances[0].State == protocol.StateFailed })
	// A release with more room starts it, although nothing was deleted.
	succeed(t, r.deploy("o4", r.native("r2", "second", limited(5000))))
	if r.settled("i1").Halted != "" || count(r.engine.history(), "stop r1") != 2 {
		t.Fatalf("settled = %+v, history = %v", r.settled("i1"), r.engine.history())
	}
}

func TestUnenforceableLimitIsRefusedBeforeAnything(t *testing.T) {
	r := newRig(t)
	provider := newGuarded(r)
	provider.enforced = everyLimit[:4]
	prepared := false
	provider.onPrepare = func(context.Context, Spec) error { prepared = true; return nil }
	r.start()
	result := r.deploy("o1", r.native("r1", "first", func(workload *release.Workload) { workload.Limits.IOWeight = 500 }))
	if result.Code != codeUnsupported || !strings.Contains(result.Message, "limits.io") || prepared || len(r.engine.history()) != 0 {
		t.Fatalf("result = %+v", result)
	}
	report := r.latest(func(report protocol.Report) bool { return true })
	index := slices.IndexFunc(report.Providers, func(provider protocol.Provider) bool { return provider.Name == "docker" })
	if offered := report.Providers[index].Capabilities; slices.Contains(offered, protocol.CapabilityTrafficLimit) || !slices.Contains(offered, protocol.CapabilityDiskLimit) {
		t.Errorf("capabilities = %v", offered)
	}
}

// The registry's password reaches the provider and nothing else.
func TestRegistryAccessLeavesNoTrace(t *testing.T) {
	r := newRig(t)
	provider := newGuarded(r)
	const password = "registry-hunter2"
	received := ""
	provider.onPrepare = func(_ context.Context, spec Spec) error {
		received = spec.Registry.Password

		return errors.New("the registry refused " + password)
	}
	r.start()
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first"), Registry: &protocol.Registry{Host: "docker.io", Username: "robot", Password: password}})
	result := r.result("o1")
	if received != password || result.Status != protocol.StatusFailed || strings.Contains(fmt.Sprint(result), password) || strings.Contains(r.logs.String(), password) {
		t.Fatalf("received = %q, result = %+v", received, result)
	}
	err := filepath.WalkDir(r.directory, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && entry.Name() != "agent.lock" {
			content, err := os.ReadFile(path)
			if err == nil && strings.Contains(string(content), password) {
				t.Errorf("%s holds the password", path)
			}
		}

		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestFixedPortsBelongToOneInstance(t *testing.T) {
	busy := map[int]bool{}
	ports := newRegistry(Range{100, 103})
	ports.taken = func(port release.Port) bool { return busy[port.Host] }
	game, voice := release.Port{Name: "game", Host: 100}, release.Port{Name: "voice", Host: 100, Protocol: "udp"}
	if _, err := ports.assign("a", []release.Port{game}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ports.assign("b", []release.Port{game}, nil); !errors.Is(err, errConflict) {
		t.Errorf("a port of another instance: %v", err)
	}
	if _, err := ports.assign("b", []release.Port{voice}, nil); err != nil {
		t.Errorf("the same number for another protocol: %v", err)
	}
	for _, id := range []string{"c", "d", "e"} {
		if held, err := ports.assign(id, []release.Port{{Name: "web"}}, nil); err != nil || held["web"] == 100 {
			t.Errorf("held = %v, %v", held, err)
		}
	}
	// The release that moves the port is accepted, which frees the old one.
	moved := release.Port{Name: "game", Host: 200}
	if _, err := ports.assign("a", []release.Port{moved}, []release.Port{game}); err != nil || len(ports.reserved("a")) != 2 {
		t.Fatalf("reserved = %v, %v", ports.reserved("a"), err)
	}
	if kept := ports.settle("a", []release.Port{moved}); len(kept) != 1 || kept[0].Host != 200 {
		t.Errorf("kept = %v", kept)
	}
	busy[300] = true
	if _, err := ports.assign("f", []release.Port{{Name: "web", Host: 300}}, nil); !errors.Is(err, errConflict) {
		t.Errorf("a port of another program: %v", err)
	}
}

// Many instances are placed at once, and each keeps its ports through a restart of the agent.
func TestConcurrentInstancesGetDifferentPorts(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	const instances = 12
	for index := range instances {
		id := fmt.Sprintf("p%d", index)
		r.push(protocol.Operation{ID: "o" + id, InstanceID: id, Kind: protocol.KindDeploy, Running: true, Release: r.serving("r"+id, "${runtime.port.web} ${runtime.port.query}", "web", "query")})
	}
	owners, rendered := map[string]string{}, map[string]string{}
	for index := range instances {
		id := fmt.Sprintf("p%d", index)
		succeed(t, r.result("o"+id))
		rendered[id] = r.live(id, "app.yml")
		for _, number := range strings.Fields(rendered[id]) {
			if owners[number] != "" {
				t.Errorf("%s belongs to %s and %s", number, owners[number], id)
			}
			owners[number] = id
		}
	}
	if len(owners) != 2*instances {
		t.Fatalf("owners = %v", owners)
	}
	stop()
	r.start()
	succeed(t, func() protocol.Result {
		r.push(protocol.Operation{ID: "again", InstanceID: "p3", Kind: protocol.KindDeploy, Running: true, Release: r.serving("r2", "${runtime.port.web} ${runtime.port.query}", "web", "query")})

		return r.result("again")
	}())
	if got := r.live("p3", "app.yml"); got != rendered["p3"] {
		t.Errorf("ports = %q, want %q", got, rendered["p3"])
	}
}
