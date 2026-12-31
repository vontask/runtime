package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
)

// interruption ends the goroutine of an operation at one numbered effect, as the end of the process would.
type interruption struct {
	target int64
	armed  atomic.Bool
	begun  atomic.Bool
	seen   atomic.Int64
	hit    atomic.Bool
	name   atomic.Value
}

func (point *interruption) reach(step string) error {
	if step == "ledger:record" && !point.hit.Load() {
		point.armed.Store(true)
	}
	if step == "journal:append" {
		point.begun.Store(point.armed.Load())
	}
	switch {
	case !point.armed.Load() || strings.HasPrefix(step, "journal:header"):
		return nil
	case !point.begun.Load() && step != "ledger:record":
		// Preparation changes nothing that matters, and runs on other goroutines.
		return nil
	case strings.HasPrefix(step, "state:write") || strings.HasPrefix(step, "state:flush"),
		strings.HasPrefix(step, "files:write"), strings.HasPrefix(step, "files:flush"):
		// The deploy package covers torn files. Ending here would leak an open one.
		return nil
	}
	if point.seen.Add(1) == point.target {
		point.hit.Store(true)
		point.armed.Store(false)
		point.name.Store(step)
		runtime.Goexit()
	}

	return nil
}

func count(history []string, entry string) int {
	total := 0
	for _, item := range history {
		if item == entry {
			total++
		}
	}

	return total
}

func (r *rig) backups() int {
	r.t.Helper()
	names, err := filepath.Glob(filepath.Join(r.directory, "instances", "i1", "state", "backups", "*", "app.yml*"))
	if err != nil {
		r.t.Fatal(err)
	}

	return len(names)
}

// RC-GOV-17 and RC-GOV-18: every operation is interrupted at every effect and reissued with a higher attempt. No
// attempt repeats a destructive effect of an earlier one.
func TestReissuedOperationsContinueFromRecordedEffects(t *testing.T) {
	kinds := []struct {
		name      string
		operation func(*rig) protocol.Operation
		verify    func(*rig, protocol.Result) error
	}{
		{"deploy", func(r *rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")}
		}, func(r *rig, result protocol.Result) error {
			got := r.engine.history()
			if result.Status != protocol.StatusSucceeded || r.live("i1", "app.yml") != "second" || r.backups() != 1 ||
				count(got, "create two") != 1 || count(got, "start two") != 1 || count(got, "stop two") != 0 ||
				count(got, "start one") != 1 || count(got, "stop one") != 1 {
				return fmt.Errorf("content %q, %d backups", r.live("i1", "app.yml"), r.backups())
			}

			return nil
		}},
		{"failing deploy", func(r *rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "broken", "second")}
		}, func(r *rig, result protocol.Result) error {
			got := r.engine.history()
			if !result.RolledBack || result.Code != codeStart || r.live("i1", "app.yml") != "first" || r.backups() != 1 ||
				count(got, "start broken") != 1 || count(got, "stop broken") != 1 || got[len(got)-1] != "start one" ||
				count(got, "start one") != 2 {
				return fmt.Errorf("content %q, %d backups", r.live("i1", "app.yml"), r.backups())
			}

			return nil
		}},
		{"start", func(*rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindStart}
		}, func(r *rig, result protocol.Result) error {
			if got := r.engine.history(); !result.Instance.Ready || !slices.Equal(got, []string{"create one", "start one"}) {
				return fmt.Errorf("unexpected effects")
			}

			return nil
		}},
		{"restart", func(*rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindRestart}
		}, func(r *rig, result protocol.Result) error {
			want := []string{"create one", "start one", "stop one", "start one"}
			if got := r.engine.history(); !result.Instance.Ready || !slices.Equal(got, want) {
				return fmt.Errorf("unexpected effects")
			}

			return nil
		}},
		{"stop", func(*rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindStop}
		}, func(r *rig, result protocol.Result) error {
			want := []string{"create one", "start one", "stop one"}
			if got := r.engine.history(); result.Instance.State != protocol.StateStopped || !slices.Equal(got, want) {
				return fmt.Errorf("unexpected effects")
			}

			return nil
		}},
		{"remove", func(*rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindRemove}
		}, func(r *rig, result protocol.Result) error {
			retired, _ := filepath.Glob(filepath.Join(r.directory, "retired", "*"))
			kept, _ := filepath.Glob(filepath.Join(r.directory, "retired", "*", "files", "world.dat"))
			_, err := os.Stat(filepath.Join(r.directory, "instances", "i1"))
			if len(retired) != 1 || len(kept) != 1 || !os.IsNotExist(err) || count(r.engine.history(), "remove one") != 1 {
				left, _ := filepath.Glob(filepath.Join(r.directory, "instances", "i1", "*"))

				return fmt.Errorf("retired = %v, kept = %v, left = %v", retired, kept, left)
			}

			return nil
		}},
	}
	for _, kind := range kinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			for target := int64(1); ; target++ {
				r := newRig(t)
				stop := r.start()
				succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
				if kind.name == "start" {
					// The machine stopped the application, so the recorded wish to run it is unchanged.
					r.engine.with(func() { r.engine.processes["i1"].running, r.engine.log = false, []string{"create one"} })
				}
				files := filepath.Join(r.directory, "instances", "i1", "files")
				for name, content := range map[string]string{"app.yml": "edited", "world.dat": "saved"} {
					if err := os.WriteFile(filepath.Join(files, name), []byte(content), 0o666); err != nil {
						t.Fatal(err)
					}
				}
				stop()
				point := &interruption{target: target}
				r.fault = point.reach
				if kind.name == "start" {
					// The first attempt must find the application stopped, not restarted by recovery.
					r.engine.with(func() { r.engine.processes["i1"].running = true })
				}
				stop = r.start()
				r.latest(func(protocol.Report) bool { return true })
				if kind.name == "start" {
					r.engine.with(func() { r.engine.processes["i1"].running = false })
				}
				r.engine.with(func() { r.engine.onEffect = func(step string) { _ = point.reach(step) } })
				operation := kind.operation(r)
				operation.ID = "o2"
				r.push(operation)
				finished := false
				r.until("the operation ends or is interrupted", func() bool {
					r.plane.with(func() { _, finished = r.plane.results["o2"] })

					return finished || point.hit.Load()
				})
				stop()
				if !point.hit.Load() {
					t.Logf("interrupted at %d effects", target-1)

					return
				}
				r.start()
				operation.Attempt = 2
				r.push(operation)
				result := r.result("o2")
				if err := kind.verify(r, result); err != nil {
					t.Fatalf("interrupted at %d %s: %v\nresult = %+v\nhistory = %v\n%s", target, point.name.Load(), err, result, r.engine.history(), r.logs)
				}
				// The outcome is final. Later attempts repeat it, and earlier ones get nothing.
				before := r.engine.history()
				for _, attempt := range []int{1, 2, 3} {
					operation.Attempt = attempt
					r.push(operation)
				}
				r.until("the outcome is repeated", func() bool {
					r.plane.with(func() { result = r.plane.results["o2"] })

					return result.Attempt == 3
				})
				if err := kind.verify(r, result); err != nil || !slices.Equal(before, r.engine.history()) {
					t.Fatalf("a completed operation acted again: %v, %v", err, r.engine.history())
				}
				if testing.Short() {
					target += 4
				}
			}
		})
	}
}

// RC-GOV-17: every operation is interrupted at every effect, its record is damaged, and it is reissued. No destructive
// effect with an unknown outcome is repeated, and the damage is kept and reported.
func TestDamagedRecordNeverRepeatsDestructiveEffects(t *testing.T) {
	kinds := map[string]func(*rig) protocol.Operation{
		"deploy": func(r *rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")}
		},
		"failing deploy": func(r *rig) protocol.Operation {
			return protocol.Operation{Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "broken", "second")}
		},
		"restart": func(*rig) protocol.Operation { return protocol.Operation{Kind: protocol.KindRestart} },
		"stop":    func(*rig) protocol.Operation { return protocol.Operation{Kind: protocol.KindStop} },
		"remove":  func(*rig) protocol.Operation { return protocol.Operation{Kind: protocol.KindRemove} },
	}
	for name, build := range kinds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			codes := map[string]int{}
			for target := int64(2); ; target++ {
				r := newRig(t)
				stop := r.start()
				succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
				stop()
				point := &interruption{target: target}
				r.fault = point.reach
				stop = r.start()
				r.latest(func(protocol.Report) bool { return true })
				r.engine.with(func() { r.engine.onEffect = func(step string) { _ = point.reach(step) } })
				operation := build(r)
				operation.ID = "o2"
				r.push(operation)
				finished := false
				r.until("the operation ends or is interrupted", func() bool {
					r.plane.with(func() { _, finished = r.plane.results["o2"] })

					return finished || point.hit.Load()
				})
				stop()
				if !point.hit.Load() {
					t.Logf("interrupted at %d effects, codes = %v", target-1, codes)

					return
				}
				book := filepath.Join(r.directory, "ledger", "i1.json")
				if err := os.WriteFile(book, []byte(`{"deeds":[{"oper`), 0o600); err != nil {
					t.Fatal(err)
				}
				r.start()
				operation.Attempt = 2
				r.push(operation)
				result := r.result("o2")
				codes[result.Code]++
				got := r.engine.history()
				kept, _ := filepath.Glob(filepath.Join(r.directory, "ledger", "i1.*.damaged"))
				retired, _ := filepath.Glob(filepath.Join(r.directory, "retired", "*"))
				if count(got, "stop one") > 1 || count(got, "remove one") > 1 || count(got, "stop two") > 0 || count(got, "stop broken") > 1 ||
					len(kept) != 1 || len(retired) > 1 {
					t.Fatalf("interrupted at %d %s: result = %+v\nhistory = %v, kept = %v", target, point.name.Load(), result, got, kept)
				}
				known := result.Status == protocol.StatusSucceeded || result.Code == codeUncertain || (name == "failing deploy" && result.Code == codeStart)
				if !known {
					t.Fatalf("interrupted at %d %s: result = %+v\n%s", target, point.name.Load(), result, r.logs)
				}
				r.until("the damage is reported", r.recorded(protocol.ActionRebuild+":observed"))
				if testing.Short() {
					target += 4
				}
			}
		})
	}
}

// A damaged instance record is rebuilt from the provider, so a running application keeps running and stays controlled.
func TestDamagedInstanceRecordIsRebuilt(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	stop()
	record := filepath.Join(r.directory, "instances", "i1", "instance.json")
	if err := os.WriteFile(record, []byte("\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.engine.with(func() { r.engine.down = true })
	stop = r.start()
	r.latest(func(protocol.Report) bool { return true })
	r.engine.with(func() { r.engine.down = false })
	r.until("the damage is reported", r.recorded(protocol.ActionRebuild+":observed"))
	if kept, _ := filepath.Glob(record + ".*.damaged"); len(kept) != 1 {
		t.Fatalf("kept = %v", kept)
	}
	stop()
	// The rebuilt record still knows that the application should run.
	r.engine.with(func() { r.engine.processes["i1"].running = false })
	r.start()
	r.until("the application runs again", func() bool { return count(r.engine.history(), "start one") == 2 })
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindRestart})
	succeed(t, r.result("o2"))
}

// RC-GOV-18: a late removal never touches what a newer operation created.
func TestLateRemovalLeavesNewerInstanceAlone(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	stop()
	point := &interruption{target: 1 << 30}
	r.fault = func(step string) error {
		if step == "instance:retire" {
			runtime.Goexit()
		}

		return point.reach(step)
	}
	stop = r.start()
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindRemove})
	r.until("the removal is interrupted", func() bool { return count(r.engine.history(), "remove one") == 1 })
	stop()
	r.fault = nil
	r.start()
	succeed(t, r.deploy("o3", r.release("r2", "two", "second")))
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindRemove, Attempt: 2})
	if result := r.result("o2"); result.Code != codeSuperseded {
		t.Fatalf("result = %+v", result)
	}
	if r.live("i1", "app.yml") != "second" || count(r.engine.history(), "remove two") != 0 {
		t.Fatal("a late removal reached a newer instance")
	}
}

// RC-GOV-16: only a new attempt for this agent, instance, and manifest may act, before and after a restart.
func TestUnauthorisedOperationsAreRefused(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	succeed(t, r.deploy("o2", r.release("r2", "two", "second")))
	want := r.engine.history()
	replay := func() {
		t.Helper()
		first := r.release("r1", "one", "first")
		r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: first})
		r.push(protocol.Operation{ID: "o1", InstanceID: "i2", Attempt: 7, Kind: protocol.KindDeploy, Running: true, Release: first})
		r.push(protocol.Operation{ID: "o1", Attempt: 7, Kind: protocol.KindRemove})
		r.push(protocol.Operation{ID: "o1", Attempt: 7, Kind: protocol.KindDeploy, Running: true, Release: r.release("r3", "three", "third")})
		r.push(protocol.Operation{ID: "o8", AgentID: "other", Kind: protocol.KindStop})
		r.until("every operation was refused", func() bool {
			left := 1
			r.plane.with(func() { left = len(r.plane.queue) })

			return left == 0
		})
		r.pass(protocol.ReportInterval)
		if got := r.engine.history(); !slices.Equal(got, want) || r.live("i1", "app.yml") != "second" || r.live("i2", "app.yml") != "" {
			t.Fatalf("history = %v", got)
		}
	}
	replay()
	stop()
	r.start()
	replay()

	for id, digest := range map[string]string{"o4": "", "o5": strings.Repeat("0", 64)} {
		altered := r.release("r3", "three", "third")
		altered.Digest = digest
		if result := r.deploy(id, altered); result.Code != codeInvalid {
			t.Fatalf("result = %+v", result)
		}
	}
	if got := r.engine.history(); !slices.Equal(got, want) {
		t.Fatalf("history = %v", got)
	}
}

// RC-GOV-17: the ledger stays bounded and still refuses what it no longer lists.
func TestLedgerIsBounded(t *testing.T) {
	directory := t.TempDir()
	trip := func(string) error { return nil }
	records, err := openLedger(directory, trip)
	if err != nil {
		t.Fatal(err)
	}
	id := func(number int) string { return fmt.Sprintf("0190b0c0-%04d-7000-8000-000000000000", number) }
	for number := range remembered + 10 {
		if _, err := records.enter(protocol.Operation{ID: id(number), InstanceID: "i1", Kind: protocol.KindStop, Placement: 1, Attempt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	records, err = openLedger(directory, trip)
	if err != nil {
		t.Fatal(err)
	}
	if kept := len(records.books["i1"].Deeds); kept != remembered || len(records.owners) != remembered {
		t.Fatalf("kept = %d, owners = %d", kept, len(records.owners))
	}
	for _, number := range []int{0, 9, 10, remembered + 9} {
		if _, err := records.enter(protocol.Operation{ID: id(number), InstanceID: "i1", Kind: protocol.KindStop, Placement: 1, Attempt: 1}); !errors.Is(err, errRepeated) {
			t.Fatalf("operation %d: err = %v", number, err)
		}
	}
	if err := os.WriteFile(filepath.Join(directory, "i1.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	records, err = openLedger(directory, trip)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := records.enter(protocol.Operation{ID: id(99), InstanceID: "i1", Placement: 1, Attempt: 1}); !errors.Is(err, errLedger) {
		t.Fatalf("a damaged ledger was ignored: %v", err)
	}
	observed := 0
	if err := records.mend("i1", func() { observed++ }); err != nil || observed != 1 {
		t.Fatalf("mend = %v, observed %d times", err, observed)
	}
	kept, _ := filepath.Glob(filepath.Join(directory, "i1.*.damaged"))
	if len(kept) != 1 {
		t.Fatalf("kept = %v", kept)
	}
	if content, _ := os.ReadFile(kept[0]); string(content) != "{" {
		t.Fatalf("the damaged bytes changed: %q", content)
	}
	if entry, err := records.enter(protocol.Operation{ID: id(98), InstanceID: "i1", Placement: 1, Attempt: 2}); err != nil || !entry.Doubtful {
		t.Fatalf("a repeated attempt was trusted: %+v, %v", entry, err)
	}
	if entry, err := records.enter(protocol.Operation{ID: id(99), InstanceID: "i1", Placement: 1, Attempt: 1}); err != nil || entry.Doubtful {
		t.Fatalf("a first attempt was doubted: %+v, %v", entry, err)
	}
	if _, err := records.enter(protocol.Operation{ID: id(97), InstanceID: "i1", Placement: 1, Attempt: 3}); !errors.Is(err, errRepeated) {
		t.Fatalf("an older operation was accepted: %v", err)
	}
	if _, err := records.enter(protocol.Operation{ID: id(96), InstanceID: "i2", Placement: 1, Attempt: 1}); err != nil {
		t.Fatal(err)
	}
}
