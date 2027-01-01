package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// workshop runs procedures in memory. A run outlives the agent, as a container does.
type workshop struct {
	*warden
	runs map[string]*Ending
	// work is what a procedure does. It returns its exit code.
	work func(ctx context.Context, run Run, tell func(string)) int
}

func newWorkshop(r *rig, work func(ctx context.Context, run Run, tell func(string)) int) *workshop {
	fake := &workshop{warden: newGuarded(r), runs: map[string]*Ending{}, work: work}
	r.provider = fake

	return fake
}

func (fake *workshop) Equip(context.Context, Spec, release.Procedure) error { return nil }

func (fake *workshop) Perform(ctx context.Context, spec Spec, run Run, tell func(protocol.Line) error) (Ending, error) {
	var known *Ending
	key := run.Name + "/" + run.Key
	fake.with(func() {
		known = fake.runs[key]
		if known == nil && !run.Resume {
			fake.runs[key] = &Ending{Code: 137}
			running := fake.processes[spec.Instance] != nil && fake.processes[spec.Instance].running
			fake.log = append(fake.log, fmt.Sprint(run.Name, " ", running))
		}
	})
	if known != nil {
		return Ending{Code: known.Code, Resumed: true}, nil
	}
	if run.Resume {
		return Ending{}, errVanished
	}
	code := fake.work(ctx, run, func(text string) { _ = tell(protocol.Line{Text: text}) })
	if ctx.Err() != nil {
		return Ending{}, ctx.Err()
	}
	fake.with(func() { fake.runs[key] = &Ending{Code: code} })

	return Ending{Code: code}, nil
}

func (fake *workshop) Discard(_ context.Context, _, name string) error {
	fake.with(func() {
		for key := range fake.runs {
			if strings.HasPrefix(key, name) {
				delete(fake.runs, key)
			}
		}
	})

	return nil
}

func (r *rig) operating(id, content string, change func(*release.Workload)) *protocol.Release {
	r.t.Helper()
	source := r.release(id, id, content)
	source.Manifest.Format = release.FormatOperating
	change(&source.Manifest.Workload)
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func installing(script string) func(*release.Workload) {
	return func(workload *release.Workload) {
		workload.Install = &release.Procedure{Image: "installer", Script: script, Environment: map[string]string{"TOKEN": "${password}"}, TimeoutSeconds: 3600}
	}
}

func upgrading(script string, repeatable bool) func(*release.Workload) {
	return func(workload *release.Workload) {
		workload.Upgrade = &release.Procedure{Script: script, Repeatable: repeatable, TimeoutSeconds: 3600}
	}
}

func (r *rig) staged() int {
	entries, _ := os.ReadDir(filepath.Join(r.directory, "instances", "i1", "state", "installs"))

	return len(entries)
}

func starts(history []string) int {
	return len(slices.DeleteFunc(history, func(entry string) bool { return !strings.HasPrefix(entry, "start ") }))
}

func procedureEvent(events []protocol.Event, name, phase string) *protocol.Event {
	for index := range events {
		passage := events[index].Procedure
		if passage != nil && passage.Name == name && passage.Phase == phase {
			return &events[index]
		}
	}

	return nil
}

func TestInstallationNeverStartsHalfFinished(t *testing.T) {
	r := newRig(t)
	code, produced := 1, "version 1"
	provider := newWorkshop(r, func(_ context.Context, run Run, tell func(string)) int {
		tell("downloading with " + run.Procedure.Environment["TOKEN"])
		_ = os.WriteFile(filepath.Join(run.Directory, "server.jar"), []byte(produced), 0o600)
		_ = os.WriteFile(filepath.Join(run.Directory, "server.properties"), []byte("default"), 0o600)
		tell("finished")

		return code
	})
	r.start()
	result := r.deploy("o1", r.operating("r1", "first", installing("get")))
	if result.Code != codeInstall || starts(provider.history()) != 0 || r.live("i1", "server.jar") != "" || r.staged() != 0 {
		t.Fatalf("result = %+v, history = %v", result, provider.history())
	}
	if failed := procedureEvent(result.Events, release.ProcedureInstall, protocol.ProcedureFailed); failed == nil ||
		failed.Procedure.Code != codeInstall {
		t.Fatalf("failed installation events = %+v", result.Events)
	}
	if output := procedureEvent(result.Events, release.ProcedureInstall, protocol.ProcedureOutput); output == nil ||
		output.Stage != release.ProcedureInstall || !strings.Contains(output.Message, "downloading with [redacted]") {
		t.Fatalf("installation output = %+v", output)
	}
	if text := fmt.Sprintf("%+v", result) + r.logs.String(); strings.Contains(text, "hunter2") || !strings.Contains(text, "downloading with [redacted]") {
		t.Fatalf("output = %s", text)
	}
	code = 0
	result = r.deploy("o2", r.operating("r1", "first", installing("get")))
	succeed(t, result)
	for _, phase := range []string{protocol.ProcedureStarted, protocol.ProcedureOutput, protocol.ProcedureSucceeded} {
		if procedureEvent(result.Events, release.ProcedureInstall, phase) == nil {
			t.Fatalf("no %s installation event in %+v", phase, result.Events)
		}
	}
	if r.live("i1", "server.jar") != "version 1" || r.live("i1", "app.yml") != "first" {
		t.Fatal("the installation is not live")
	}
	settings := filepath.Join(r.directory, "instances", "i1", "files", "server.properties")
	if err := os.WriteFile(settings, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The same procedure does not run for another release, and the application keeps what it changed.
	succeed(t, r.deploy("o3", r.operating("r2", "second", installing("get"))))
	if count(provider.history(), "install false")+count(provider.history(), "install true") != 2 || r.live("i1", "server.properties") != "changed" {
		t.Fatalf("history = %v", provider.history())
	}
	// A failed reinstallation leaves the application running as it was.
	before := starts(provider.history())
	code, produced = 3, "version 2"
	r.push(protocol.Operation{ID: "o4", Kind: protocol.KindReinstall, Running: true})
	if result := r.result("o4"); result.Code != codeInstall || !result.Instance.Ready || starts(provider.history()) != before || r.live("i1", "server.jar") != "version 1" {
		t.Fatalf("result = %+v", result)
	}
	code = 0
	r.push(protocol.Operation{ID: "o5", Kind: protocol.KindReinstall, Running: true})
	succeed(t, r.result("o5"))
	if r.live("i1", "server.jar") != "version 2" || r.live("i1", "server.properties") != "default" || r.live("i1", "app.yml") != "second" || starts(provider.history()) != before+1 {
		t.Fatalf("history = %v", provider.history())
	}
	r.push(protocol.Operation{ID: "o6", Kind: protocol.KindReinstall, Running: false})
	succeed(t, r.result("o6"))
	if r.settled("i1").Running {
		t.Fatal("a stopped application was started")
	}
}

func TestInterruptedInstallationStartsOver(t *testing.T) {
	r := newRig(t)
	reached := make(chan struct{}, 1)
	interrupted := true
	provider := newWorkshop(r, func(ctx context.Context, run Run, _ func(string)) int {
		if entries, err := os.ReadDir(run.Directory); err != nil || len(entries) != 0 {
			t.Errorf("an installation began with %v, %v", entries, err)
		}
		_ = os.WriteFile(filepath.Join(run.Directory, "half"), nil, 0o600)
		if interrupted {
			reached <- struct{}{}
			<-ctx.Done()
		}
		_ = os.WriteFile(filepath.Join(run.Directory, "whole"), []byte("yes"), 0o600)

		return 0
	})
	stop := r.start()
	source := r.operating("r1", "first", installing("get"))
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: source})
	r.until("the installation runs", arrived(reached))
	stop()
	interrupted = false
	r.start()
	r.push(protocol.Operation{ID: "o1", Attempt: 2, Kind: protocol.KindDeploy, Running: true, Release: source})
	succeed(t, r.result("o1"))
	if r.live("i1", "whole") != "yes" || r.staged() != 1 || starts(provider.history()) != 1 {
		t.Fatalf("history = %v", provider.history())
	}
}

func TestProceduresAreBounded(t *testing.T) {
	r := newRig(t)
	provider := newWorkshop(r, func(ctx context.Context, run Run, tell func(string)) int {
		if run.Procedure.Script == "write" {
			_ = os.WriteFile(filepath.Join(run.Directory, "big"), make([]byte, 5000), 0o600)
		}
		for range 20_000 {
			tell(strings.Repeat("x", 100))
		}
		<-ctx.Done()

		return 0
	})
	r.start()
	// The clock of the rig runs fast, and a lease must outlast the busy machine that waits for the limit.
	result := r.deploy("o1", r.operating("r1", "first", func(workload *release.Workload) {
		installing("wait")(workload)
		workload.Install.TimeoutSeconds = 600
	}))
	if result.Code != codeOverdue || len(result.Events) > extracts+20 {
		t.Fatalf("result = %s with %d events", result.Code, len(result.Events))
	}
	result = r.deploy("o2", r.operating("r2", "first", func(workload *release.Workload) {
		installing("write")(workload)
		workload.Install.Limits.DiskBytes = 1000
	}))
	if result.Code != codeExceeded || starts(provider.history()) != 0 || r.staged() != 0 {
		t.Fatalf("result = %+v", result)
	}
}

func TestUpgradeRunsOnceWhileStopped(t *testing.T) {
	r := newRig(t)
	codes := map[string]int{"bad": 1}
	provider := newWorkshop(r, func(_ context.Context, run Run, _ func(string)) int { return codes[run.Procedure.Script] })
	stop := r.start()
	succeed(t, r.deploy("o1", r.operating("r1", "first", upgrading("one", false))))
	succeed(t, r.deploy("o2", r.operating("r2", "second", upgrading("two", false))))
	succeed(t, r.act("o3", protocol.KindRestart))
	succeed(t, r.deploy("o4", r.operating("r2", "second", upgrading("two", false))))
	if history := provider.history(); count(history, "upgrade false") != 2 || count(history, "upgrade true") != 0 {
		t.Fatalf("history = %v", history)
	}
	result := r.deploy("o5", r.operating("r3", "third", upgrading("bad", true)))
	if result.Code != codeUpgrade || !result.RolledBack || result.Instance.ReleaseID != "r2" || !result.Instance.Ready || count(provider.history(), "start r3") != 0 {
		t.Fatalf("result = %+v, history = %v", result, provider.history())
	}
	if failed := procedureEvent(result.Events, release.ProcedureUpgrade, protocol.ProcedureFailed); failed == nil ||
		failed.Procedure.Code != codeUpgrade {
		t.Fatalf("failed upgrade events = %+v", result.Events)
	}
	stop()
}

func TestUpgradeProcedureOutputIsMarkedAndRedacted(t *testing.T) {
	r := newRig(t)
	newWorkshop(r, func(_ context.Context, run Run, tell func(string)) int {
		if run.Procedure.Script == "bad" {
			tell("failing with hunter2")
			tell("still hunter2")

			return 1
		}
		tell("migrating hunter2")
		tell("done")

		return 0
	})
	stop := r.start()
	succeed(t, r.deploy("o1", r.operating("r1", "first", func(*release.Workload) {})))
	result := r.deploy("o2", r.operating("r2", "second", upgrading("migrate", false)))
	succeed(t, result)
	for _, phase := range []string{protocol.ProcedureStarted, protocol.ProcedureOutput, protocol.ProcedureSucceeded} {
		if procedureEvent(result.Events, release.ProcedureUpgrade, phase) == nil {
			t.Fatalf("no %s upgrade event in %+v", phase, result.Events)
		}
	}
	output := procedureEvent(result.Events, release.ProcedureUpgrade, protocol.ProcedureOutput)
	if output == nil || output.Stage != release.ProcedureUpgrade || !strings.Contains(output.Message, "[redacted]") ||
		strings.Contains(output.Message, "hunter2") {
		t.Fatalf("upgrade output = %+v", output)
	}
	failed := r.deploy("o3", r.operating("r3", "third", upgrading("bad", true)))
	if failed.Code != codeUpgrade {
		t.Fatalf("failed upgrade = %+v", failed)
	}
	if event := procedureEvent(failed.Events, release.ProcedureUpgrade, protocol.ProcedureFailed); event == nil ||
		event.Procedure.Code != codeUpgrade {
		t.Fatalf("failed upgrade events = %+v", failed.Events)
	}
	if text := fmt.Sprintf("%+v", failed.Events); strings.Contains(text, "hunter2") || !strings.Contains(text, "[redacted]") {
		t.Fatalf("failed upgrade output = %s", text)
	}
	stop()
}

// interruptUpgrade stops the agent while the upgrade procedure of a second release runs, as a crash would.
func interruptUpgrade(t *testing.T, repeatable bool) (*rig, *workshop, *protocol.Release) {
	t.Helper()
	r := newRig(t)
	reached := make(chan struct{}, 1)
	block := true
	provider := newWorkshop(r, func(ctx context.Context, run Run, _ func(string)) int {
		if run.Procedure.Script == "slow" && block {
			block = false
			reached <- struct{}{}
			<-ctx.Done()
		}

		return 0
	})
	stop := r.start()
	succeed(t, r.deploy("o1", r.operating("r1", "first", func(*release.Workload) {})))
	source := r.operating("r2", "second", upgrading("slow", repeatable))
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: source})
	r.until("the upgrade runs", arrived(reached))
	stop()

	return r, provider, source
}

func TestInterruptedUpgradeIsContinued(t *testing.T) {
	for name, test := range map[string]struct {
		repeatable bool
		prepare    func(provider *workshop)
		runs       int
		code       string
	}{
		"finished meanwhile":     {false, func(provider *workshop) { provider.finish(0) }, 1, ""},
		"failed meanwhile":       {false, func(provider *workshop) { provider.finish(2) }, 1, codeUpgrade},
		"failed and repeatable":  {true, func(provider *workshop) { provider.finish(2) }, 2, ""},
		"unknown":                {false, func(provider *workshop) { clear(provider.runs) }, 1, codeUpgrade},
		"unknown and repeatable": {true, func(provider *workshop) { clear(provider.runs) }, 2, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, provider, source := interruptUpgrade(t, test.repeatable)
			test.prepare(provider)
			r.start()
			// Without an operation, neither release may touch data that is half upgraded.
			report := r.latest(func(report protocol.Report) bool {
				return len(report.Instances) == 1 && strings.Contains(report.Instances[0].Message, "upgrade procedure")
			})
			if report.Instances[0].Ready || count(provider.history(), "start r2") != 0 {
				t.Fatalf("history = %v", provider.history())
			}
			r.push(protocol.Operation{ID: "o2", Attempt: 2, Kind: protocol.KindDeploy, Running: true, Release: source})
			result := r.result("o2")
			if result.Code != test.code || count(provider.history(), "upgrade false") != test.runs || !result.Instance.Ready {
				t.Fatalf("result = %+v, history = %v", result, provider.history())
			}
			if want := map[bool]string{true: "r2", false: "r1"}[test.code == ""]; result.Instance.ReleaseID != want {
				t.Fatalf("release = %s, want %s", result.Instance.ReleaseID, want)
			}
		})
	}
}

func (fake *workshop) finish(code int) {
	for key := range fake.runs {
		fake.runs[key] = &Ending{Code: code}
	}
}

func TestProviderWithoutProceduresRefuses(t *testing.T) {
	r := newRig(t)
	r.start()
	source := r.operating("r1", "first", installing("get"))
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Provider: "files", Release: source})
	if result := r.result("o1"); result.Status != protocol.StatusFailed || result.Code != codeUnsupported {
		t.Fatalf("result = %+v", result)
	}
}

func TestTranscriptKeepsTheEnd(t *testing.T) {
	journey := newRecorder(&fakeClock{}, nil)
	text := &transcript{journey: journey, stage: "install", masks: []string{"hunter2"}}
	for index := range 5000 {
		_ = text.add(protocol.Line{Text: fmt.Sprintf("\x1b[32mline %d hunter2\x1b[0m %s", index, strings.Repeat("y", 60))})
	}
	_ = text.add(protocol.Line{Text: strings.Repeat("z", sentence+1)})
	_ = text.add(protocol.Line{Text: "ter2 is the rest of it"})
	_ = text.add(protocol.Line{Text: "the end"})
	text.tell(true)
	events := journey.all()
	last := events[len(events)-1].Message
	if len(events) != extracts+1 || !strings.HasSuffix(last, "the end") || !strings.Contains(last, "lines were left out") {
		t.Fatalf("%d events, last = %s", len(events), last)
	}
	for _, event := range events {
		if event.Procedure == nil || event.Procedure.Name != "install" || event.Procedure.Phase != "output" {
			t.Fatalf("procedure marker = %+v", event.Procedure)
		}
		if strings.Contains(event.Message, "hunter2") || strings.Contains(event.Message, "\x1b") || strings.Contains(event.Message, "ter2 is") {
			t.Fatalf("message = %s", event.Message)
		}
	}
}
