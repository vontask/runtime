package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

// start runs an agent and returns a function that shuts it down and waits.
func (r *rig) start() func() {
	r.t.Helper()
	run := uuid.NewString()
	started := make(chan struct{}, 1)
	const looping, ended = 1, 2
	var phase atomic.Int32
	// retire stops expecting timers from the agent's loops.
	retire := func() {
		if phase.Swap(ended) == looping {
			r.looping.Add(-1)
		}
		r.signals.notify()
	}
	agent, err := New(Settings{
		Address: r.plane.server.URL, Token: "token", Directory: r.directory, Name: "host", Build: "test", Transport: tagged(run),
		Providers: []Provider{r.supplied(), Files{}}, Substitute: resolve.Substitute, Clock: r.clock, Concurrency: 2, Evidence: smallest, fault: r.trip, Location: r.location,
		Commands: r.commands, Destinations: r.destinations, Metrics: r.metrics, Imports: r.imports, booted: r.booted, mandate: r.mandate,
		fetch: r.fetch,
		started: func() {
			if phase.CompareAndSwap(0, looping) {
				r.looping.Add(1)
			}
			select {
			case started <- struct{}{}:
			default:
			}
		},
		working: func(delta int) {
			r.working.Add(int32(delta))
			r.signals.notify()
		},
		Logger: slog.New(slog.NewTextHandler(r.logs, nil)),
	})
	if err != nil {
		r.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		failure := agent.Run(ctx)
		retire()
		done <- failure
		close(returned)
	}()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		retire()
		cancel()
		var failure error
		r.until("the agent stops", func() bool {
			select {
			case failure = <-done:
				return true
			default:
				return false
			}
		})
		if r.agents.Add(-1) == 0 {
			r.clock.clear()
		}
		r.plane.with(func() { r.plane.gone[run] = true })
		r.plane.server.CloseClientConnections()
		if failure != nil {
			r.t.Errorf("run: %v", failure)
		}
	}
	r.agent = agent
	r.agents.Add(1)
	r.t.Cleanup(stop)
	if _, err := os.Stat(filepath.Join(r.directory, "identity.json")); err == nil {
		select {
		case <-started:
			r.nextWait()
		case <-returned:
		}
	}

	return stop
}

func succeed(t *testing.T, result protocol.Result) {
	t.Helper()
	if result.Status != protocol.StatusSucceeded {
		t.Fatalf("result = %+v", result)
	}
}

// A lost response, before or after a restart, leads to the same agent. Another token starts over.
func TestEnrolmentIsRepeatedWithTheSameCredential(t *testing.T) {
	r := newRig(t)
	r.plane.with(func() { r.plane.lost = 1 << 30 })
	stop := r.start()
	r.until("the response is lost", func() bool {
		enrolled := 0
		r.plane.with(func() { enrolled = r.plane.enrolled })

		return enrolled == 1
	})
	stop()
	var owner string
	r.plane.with(func() { r.plane.lost, owner = 0, r.plane.owner })
	stop = r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	stop()
	r.start()
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindStop})
	succeed(t, r.result("o2"))
	r.plane.with(func() {
		if r.plane.owner != owner {
			t.Error("the agent changed its credential")
		}
	})
	var stored credentials
	if err := readRecord(filepath.Join(r.directory, "identity.json"), &stored); err != nil || stored.Identity.AgentID != identity {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	if text := r.logs.String(); strings.Contains(text, stored.Credential) {
		t.Fatal("the credential was logged")
	}
}

// An agent that holds an older placement stops the application, refuses to run or write it, and remembers that offline.
func TestOlderPlacementRefusesToRunOrWrite(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	r.plane.with(func() { r.plane.fences = []protocol.Fence{{InstanceID: "i1", Placement: 3}} })
	r.until("the application is stopped", func() bool { return count(r.engine.history(), "stop one") == 1 })
	r.until("the fence is recorded", r.recorded("instance.fenced:ended"))
	r.latest(func(report protocol.Report) bool {
		return report.Instances[0].State == protocol.StateStopped && report.Instances[0].Placement == 1
	})
	history := r.engine.history()
	refused := func(id string, placement int64) {
		t.Helper()
		for _, kind := range []protocol.Kind{protocol.KindDeploy, protocol.KindStart, protocol.KindRestart, protocol.KindRemove} {
			operation := protocol.Operation{ID: id + string(kind), Kind: kind, Running: true, Placement: placement}
			if kind == protocol.KindDeploy {
				operation.Release = r.release("r2", "two", "second")
			}
			r.push(operation)
			if result := r.result(operation.ID); result.Code != codeFenced || result.Placement != placement {
				t.Fatalf("result = %+v", result)
			}
		}
		if got := r.engine.history(); !slices.Equal(got, history) || r.live("i1", "app.yml") != "first" {
			t.Fatalf("a fenced instance changed: %v", got)
		}
	}
	refused("a", 1)
	refused("b", 2)
	stop()

	// The machine restarts without the control plane, and its engine started the application by itself.
	r.down(true)
	r.engine.with(func() { r.engine.processes["i1"].running, r.engine.log = true, nil })
	stop = r.start()
	r.until("the application is stopped again", func() bool { return slices.Equal(r.engine.history(), []string{"stop one"}) })
	r.pass(2 * protocol.ReportInterval)
	if got := r.engine.history(); !slices.Equal(got, []string{"stop one"}) {
		t.Fatalf("history = %v", got)
	}
	r.down(false)
	history = r.engine.history()
	refused("c", 2)

	// A placement that belongs to this agent again is accepted, and everything older stays refused after a restart.
	r.plane.with(func() { r.plane.fences = nil })
	r.push(protocol.Operation{ID: "o9", Kind: protocol.KindDeploy, Running: true, Placement: 3, Release: r.release("r3", "three", "third")})
	succeed(t, r.result("o9"))
	r.latest(func(report protocol.Report) bool {
		return report.Instances[0].Placement == 3 && report.Instances[0].Ready
	})
	stop()
	r.start()
	r.push(protocol.Operation{ID: "late", Kind: protocol.KindStop, Placement: 2})
	if result := r.result("late"); result.Code != codeFenced || r.live("i1", "app.yml") != "third" {
		t.Fatalf("result = %+v", result)
	}
}

func TestDeployReportsReadyInstance(t *testing.T) {
	r := newRig(t)
	r.start()
	result := r.deploy("o1", r.release("r1", "one", "id ${runtime.instance.id} name ${runtime.instance.name} ${password}"))
	succeed(t, result)
	if result.Instance == nil || !result.Instance.Ready || result.Instance.ReleaseID != "r1" {
		t.Fatalf("instance = %+v", result.Instance)
	}
	if got := r.live("i1", "app.yml"); got != "id i1 name lobby hunter2" {
		t.Fatalf("content = %q", got)
	}
	report := r.latest(func(report protocol.Report) bool { return len(report.Instances) == 1 && report.Instances[0].Ready })
	if report.Capacity.MemoryBytes != 1000 || len(report.Providers) != 2 || !report.Providers[0].Available {
		t.Fatalf("report = %+v", report)
	}
}

func TestFailedReadinessRestoresFilesAndWorkload(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	result := r.deploy("o2", r.release("r2", "broken", "second"))
	if result.Status != protocol.StatusFailed || !result.RolledBack || result.Code != codeStart {
		t.Fatalf("result = %+v", result)
	}
	if result.Instance.ReleaseID != "r1" || !result.Instance.Ready || r.live("i1", "app.yml") != "first" {
		t.Fatalf("instance = %+v, content = %q", result.Instance, r.live("i1", "app.yml"))
	}
	want := []string{"create one", "start one", "stop one", "create broken", "start broken", "stop broken", "create one", "start one"}
	if got := r.engine.history(); !slices.Equal(got, want) {
		t.Fatalf("history = %v", got)
	}
	if text := fmt.Sprintf("%+v", result) + r.logs.String(); strings.Contains(text, "hunter2") {
		t.Fatalf("a secret leaked: %s", text)
	}
}

func TestFirstFailedReleaseIsLeftStopped(t *testing.T) {
	r := newRig(t)
	r.start()
	result := r.deploy("o1", r.release("r1", "broken", "first"))
	if result.Status != protocol.StatusFailed || result.RolledBack || result.Instance.State != protocol.StateStopped {
		t.Fatalf("result = %+v", result)
	}
}

func TestFailedPreparationNeverStopsTheApplication(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	r.engine.with(func() { r.engine.onPrepare = func(context.Context, Spec) error { return errors.New("no such image") } })
	result := r.deploy("o2", r.release("r2", "two", "second"))
	if result.Code != codeProvider || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	r.engine.with(func() { r.engine.onPrepare = func(context.Context, Spec) error { return ErrNetworks } })
	if result := r.deploy("o5", r.release("r5", "two", "second")); result.Code != codeNetworks || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	if result := r.deploy("o4", r.release("r4", "one", "${undefined}")); result.Code != codeUndefined || !strings.Contains(result.Message, "app.yml") {
		t.Fatalf("result = %+v", result)
	}
	missing := r.release("r3", "one", "third")
	r.plane.with(func() { clear(r.plane.blobs) })
	if result := r.deploy("o3", missing); result.Code != codePrepare {
		t.Fatalf("result = %+v", result)
	}
	if got := r.engine.history(); !slices.Equal(got, []string{"create one", "start one"}) || r.live("i1", "app.yml") != "first" {
		t.Fatalf("history = %v", got)
	}
}

func TestRepeatedAttemptKeepsTheProcess(t *testing.T) {
	r := newRig(t)
	r.start()
	source := r.release("r1", "one", "first")
	succeed(t, r.deploy("o1", source))
	succeed(t, r.deploy("o2", source))
	if got := r.engine.history(); !slices.Equal(got, []string{"create one", "start one"}) {
		t.Fatalf("history = %v", got)
	}
	target := filepath.Join(r.directory, "instances", "i1", "files", "app.yml")
	if err := os.WriteFile(target, []byte("edited"), 0o666); err != nil {
		t.Fatal(err)
	}
	result := r.deploy("o3", source)
	succeed(t, result)
	if !slices.ContainsFunc(result.Events, func(event protocol.Event) bool { return event.Stage == "drift" }) {
		t.Fatalf("events = %+v", result.Events)
	}
	if got := r.engine.history(); len(got) != 4 || r.live("i1", "app.yml") != "first" {
		t.Fatalf("history = %v", got)
	}
}

func TestResultSurvivesOutageAndRestart(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	r.engine.with(func() {
		r.engine.onStart = func(context.Context, string) error {
			r.plane.with(func() { r.plane.down = true })

			return nil
		}
	})
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	outbox := func() int {
		entries, _ := os.ReadDir(filepath.Join(r.directory, "outbox"))

		return len(entries)
	}
	r.until("the result is stored", func() bool { return outbox() == 1 })
	r.engine.with(func() { r.engine.onStart = nil })
	stop()
	if got := r.engine.history(); slices.Contains(got, "stop one") {
		t.Fatalf("an outage stopped the application: %v", got)
	}

	var last int64
	r.plane.with(func() {
		for _, report := range r.plane.reports {
			last = max(last, report.Sequence)
		}
		r.plane.down = false
		r.plane.reports = nil
	})
	r.start()
	succeed(t, r.result("o1"))
	r.until("the outbox is empty", func() bool { return outbox() == 0 })
	report := r.latest(func(report protocol.Report) bool { return len(report.Instances) == 1 && report.Instances[0].Ready })
	if report.Sequence <= last || report.Instances[0].ReleaseID != "r1" {
		t.Fatalf("report = %+v after sequence %d", report, last)
	}
	r.plane.with(func() {
		if r.plane.enrolled != 1 {
			t.Errorf("enrolled %d times", r.plane.enrolled)
		}
	})
}

// gate makes a hook that signals when reached and waits to be released or cancelled.
func gate() (func(context.Context) error, chan struct{}, chan struct{}) {
	reached, proceed := make(chan struct{}, 10), make(chan struct{})

	return func(ctx context.Context) error {
		reached <- struct{}{}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-proceed:
			return nil
		}
	}, reached, proceed
}

func arrived(signal chan struct{}) func() bool {
	return func() bool {
		select {
		case <-signal:
			return true
		default:
			return false
		}
	}
}

func TestCancellationIsHonouredOnlyBeforePromotion(t *testing.T) {
	r := newRig(t)
	r.start()
	wait, reached, _ := gate()
	r.engine.with(func() { r.engine.onPrepare = func(ctx context.Context, _ Spec) error { return wait(ctx) } })
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	r.until("preparation starts", arrived(reached))
	r.plane.with(func() { r.plane.cancel["o1"] = true })
	if result := r.result("o1"); result.Status != protocol.StatusCancelled || r.live("i1", "app.yml") != "" {
		t.Fatalf("result = %+v", result)
	}

	wait, reached, proceed := gate()
	r.engine.with(func() {
		r.engine.onPrepare = nil
		r.engine.onStart = func(ctx context.Context, _ string) error { return wait(ctx) }
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	r.until("the start begins", arrived(reached))
	r.plane.with(func() { r.plane.cancel["o2"] = true })
	r.until("the cancellation was delivered", func() bool {
		count := 0
		r.plane.with(func() { count = r.plane.renewals["o2"] })

		return count >= 2
	})
	close(proceed)
	succeed(t, r.result("o2"))
}

func TestLostLeaseStopsWithoutResult(t *testing.T) {
	r := newRig(t)
	r.start()
	wait, reached, _ := gate()
	r.engine.with(func() { r.engine.onPrepare = func(ctx context.Context, _ Spec) error { return wait(ctx) } })
	source := r.release("r1", "one", "first")
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: source})
	r.until("preparation starts", arrived(reached))
	r.engine.with(func() { r.engine.onPrepare = nil })
	r.push(protocol.Operation{ID: "o1", Attempt: 2, Kind: protocol.KindDeploy, Running: true, Release: source})
	result := r.result("o1")
	succeed(t, result)
	r.plane.with(func() {
		if result.Attempt != 2 || len(r.plane.refusals) != 0 {
			t.Errorf("attempt = %d, refused results = %v", result.Attempt, r.plane.refusals)
		}
	})
}

func TestShutdownAbandonsPreparationAndFinishesPromotion(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))

	preparing, reached, _ := gate()
	starting, started, proceed := gate()
	r.engine.with(func() {
		r.engine.onPrepare = func(ctx context.Context, spec Spec) error {
			if spec.Instance == "i1" {
				return preparing(ctx)
			}

			return nil
		}
		r.engine.onStart = func(ctx context.Context, _ string) error { return starting(ctx) }
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")})
	r.until("preparation starts", arrived(reached))
	r.push(protocol.Operation{ID: "o3", InstanceID: "i2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r3", "three", "third")})
	r.until("the start begins", arrived(started))
	time.AfterFunc(50*time.Millisecond, func() { close(proceed) })
	stop()

	r.plane.with(func() {
		if _, reported := r.plane.results["o2"]; reported {
			t.Error("an abandoned operation reported a result")
		}
		if r.plane.results["o3"].Status != protocol.StatusSucceeded {
			t.Errorf("result = %+v", r.plane.results["o3"])
		}
	})
	if r.live("i1", "app.yml") != "first" || slices.Contains(r.engine.history(), "stop one") {
		t.Fatal("abandoned preparation changed the instance")
	}
}

func TestInterruptedOperationIsResumedWithoutControlPlane(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	wait, reached, _ := gate()
	r.engine.with(func() { r.engine.onStart = func(ctx context.Context, _ string) error { return wait(ctx) } })
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")})
	r.until("the start begins", arrived(reached))
	r.plane.with(func() { r.plane.down = true })
	stop()
	r.plane.with(func() {
		if _, reported := r.plane.results["o2"]; reported {
			t.Error("an interrupted operation reported a result")
		}
	})

	r.engine.with(func() { r.engine.onStart, r.engine.down = nil, true })
	r.start()
	r.engine.with(func() { r.engine.down = false })
	r.until("the application runs again", func() bool { return slices.Contains(r.engine.history(), "start two") })
}

func TestUnreachableProviderKeepsInstancesListed(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	r.engine.with(func() { r.engine.down = true })
	check := func(report protocol.Report) bool {
		return !report.Providers[0].Available && report.Providers[1].Available && len(report.Instances) == 1 && report.Instances[0].ReleaseID == "r1"
	}
	r.latest(check)
	stop()
	r.plane.with(func() { r.plane.reports = nil })
	r.start()
	r.latest(check)
	r.plane.with(func() {
		for _, report := range r.plane.reports {
			if len(report.Instances) != 1 {
				t.Errorf("an incomplete observation omitted an instance: %+v", report)
			}
		}
	})
}

func TestLostStateIsRediscoveredWithoutDuplicate(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	source := r.release("r1", "one", "first")
	succeed(t, r.deploy("o1", source))
	stop()
	if err := os.RemoveAll(filepath.Join(r.directory, "instances")); err != nil {
		t.Fatal(err)
	}
	r.start()
	r.latest(func(report protocol.Report) bool {
		return len(report.Instances) == 1 && report.Instances[0].State == protocol.StateRunning && report.Instances[0].ReleaseID == ""
	})
	succeed(t, r.deploy("o2", source))
	r.engine.with(func() {
		if len(r.engine.processes) != 1 {
			t.Errorf("processes = %d", len(r.engine.processes))
		}
	})
}

func TestLifecycleOperations(t *testing.T) {
	r := newRig(t)
	r.start()
	act := func(id string, kind protocol.Kind) protocol.Result {
		r.push(protocol.Operation{ID: id, Kind: kind})

		return r.result(id)
	}
	if result := act("o0", protocol.KindStart); result.Code != codeMissing {
		t.Fatalf("result = %+v", result)
	}
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	if result := act("o2", protocol.KindStop); result.Instance.State != protocol.StateStopped {
		t.Fatalf("result = %+v", result)
	}
	if result := act("o3", protocol.KindStart); !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	if result := act("o4", protocol.KindRestart); !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	want := []string{"create one", "start one", "stop one", "start one", "stop one", "start one"}
	if got := r.engine.history(); !slices.Equal(got, want) {
		t.Fatalf("history = %v", got)
	}
	succeed(t, act("o5", protocol.KindRemove))
	succeed(t, act("o6", protocol.KindRemove))
	retained, err := filepath.Glob(filepath.Join(r.directory, "retired", "*-i1", "files"))
	if err != nil || len(retained) != 1 {
		t.Fatalf("retained = %v, %v", retained, err)
	}
	r.latest(func(report protocol.Report) bool { return len(report.Instances) == 0 })
}

func TestDeployWithoutRunningStaysStopped(t *testing.T) {
	r := newRig(t)
	r.start()
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Release: r.release("r1", "one", "first")})
	result := r.result("o1")
	succeed(t, result)
	if result.Instance.State != protocol.StateStopped || result.Instance.ReleaseID != "r1" {
		t.Fatalf("instance = %+v", result.Instance)
	}
}

func TestFilesProviderMaintainsFilesOnly(t *testing.T) {
	r := newRig(t)
	r.start()
	r.push(protocol.Operation{ID: "o1", Provider: "files", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "", "first")})
	result := r.result("o1")
	succeed(t, result)
	if result.Instance.State != protocol.StateManaged || r.live("i1", "app.yml") != "first" {
		t.Fatalf("instance = %+v", result.Instance)
	}
	r.push(protocol.Operation{ID: "o2", Provider: "files", Kind: protocol.KindRestart})
	if result := r.result("o2"); result.Code != codeUnsupported {
		t.Fatalf("result = %+v", result)
	}
	r.push(protocol.Operation{ID: "o3", Provider: "missing", Kind: protocol.KindRestart})
	if result := r.result("o3"); result.Code != codeUnsupported {
		t.Fatalf("result = %+v", result)
	}
}

func TestConcurrencyIsBounded(t *testing.T) {
	r := newRig(t)
	r.start()
	wait, reached, proceed := gate()
	r.engine.with(func() { r.engine.onPrepare = func(ctx context.Context, _ Spec) error { return wait(ctx) } })
	for index := range 5 {
		r.push(protocol.Operation{
			ID: fmt.Sprint("o", index), InstanceID: fmt.Sprint("i", index), Kind: protocol.KindDeploy,
			Running: true, Release: r.release("r1", "one", "first"),
		})
	}
	for range 2 {
		r.until("an operation starts", arrived(reached))
	}
	close(proceed)
	for index := range 5 {
		succeed(t, r.result(fmt.Sprint("o", index)))
	}
	r.engine.with(func() {
		if r.engine.concurrent != 2 {
			t.Errorf("concurrent = %d", r.engine.concurrent)
		}
	})
}

func TestOneInstanceNeverHasTwoOperations(t *testing.T) {
	r := newRig(t)
	r.start()
	wait, reached, proceed := gate()
	r.engine.with(func() { r.engine.onPrepare = func(ctx context.Context, _ Spec) error { return wait(ctx) } })
	push := func(id, instance string) {
		r.push(protocol.Operation{ID: id, InstanceID: instance, Kind: protocol.KindDeploy, Running: true, Release: r.release(id, "one", "first")})
	}
	push("o1", "i1")
	r.until("the first operation starts", arrived(reached))
	push("o2", "i1")
	r.until("the second operation is claimed", func() bool { return strings.Contains(r.logs.String(), "operation=o2") })
	r.pass(5 * time.Second)
	select {
	case <-reached:
		t.Fatal("two operations prepared one instance")
	default:
	}
	close(proceed)
	succeed(t, r.result("o1"))
	succeed(t, r.result("o2"))
	r.engine.with(func() {
		if r.engine.concurrent != 1 {
			t.Errorf("concurrent = %d", r.engine.concurrent)
		}
	})
}

func TestDataDirectoryAllowsOneAgent(t *testing.T) {
	r := newRig(t)
	r.start()
	r.latest(func(protocol.Report) bool { return true })
	second, err := New(Settings{Address: r.plane.server.URL, Directory: r.directory, Providers: []Provider{Files{}}, Substitute: resolve.Substitute})
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("err = %v", err)
	}
	info, err := os.Stat(filepath.Join(r.directory, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("credential mode = %v", info.Mode())
	}
}

func TestRefusedEnrolmentIsNotRetried(t *testing.T) {
	r := newRig(t)
	agent, err := New(Settings{Address: r.plane.server.URL, Token: "wrong", Directory: r.directory, Providers: []Provider{Files{}}, Substitute: resolve.Substitute, Clock: r.clock})
	if err != nil {
		t.Fatal(err)
	}
	var failure *Failure
	if err := agent.Run(context.Background()); !errors.As(err, &failure) || failure.Status != 401 {
		t.Fatalf("err = %v", err)
	}
}

func TestBackoffIsCappedAndJittered(t *testing.T) {
	delay := newBackoff()
	seen := map[time.Duration]bool{}
	for range 200 {
		next := delay.next()
		if next < 250*time.Millisecond || next > 30*time.Second {
			t.Fatalf("delay = %s", next)
		}
		seen[next] = true
	}
	if len(seen) < 50 {
		t.Fatal("delays are not jittered")
	}
}
