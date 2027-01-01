package agent

import (
	"cmp"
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
)

// trail lists delivered evidence as action:phase.
func (r *rig) trail() []string {
	var trail []string
	r.plane.with(func() {
		for _, record := range r.plane.auditor.records {
			trail = append(trail, record.Action+":"+record.Phase)
		}
	})

	return trail
}

func (r *rig) recorded(entry string) func() bool {
	return func() bool { return slices.Contains(r.trail(), entry) }
}

func (r *rig) down(down bool) {
	r.plane.with(func() { r.plane.down = down })
}

func (r *rig) pass(duration time.Duration) {
	r.t.Helper()
	limit := r.clock.Elapsed() + duration
	step, patience := r.step, r.patience

	defer func() { r.step, r.patience = step, patience }()

	if step == 0 && duration > 2*time.Minute {
		r.step, r.patience = time.Second, 2*time.Minute
	}
	deadline := time.Now().Add(cmp.Or(r.patience, 30*time.Second))
	passed := func() bool { return r.clock.Elapsed() >= limit }
walk:
	for !passed() {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting until time passes\n%s", r.logs)
		}
		delay, waiting := r.clock.nextWait()
		remaining := limit - r.clock.Elapsed()
		if !waiting {
			if r.waitQuiet(r.signals.watch(), passed, quietWait) {
				break walk
			}
			delay, waiting = r.clock.nextWait()
			if !waiting {
				delay = min(cmp.Or(r.step, 250*time.Millisecond), remaining)
			}
		}
		if waiting && delay > remaining {
			delay = remaining
		}
		watch := r.signals.watch()
		fired := r.clock.advance(delay)
		if fired > 0 && r.waitQuiet(watch, passed, quietWait) {
			break walk
		}
	}
	r.waitQuiet(r.signals.watch(), func() bool { return false }, tailWait)
}

func (r *rig) sound() {
	r.t.Helper()
	r.plane.with(func() {
		if len(r.plane.auditor.faults) != 0 || len(r.plane.auditor.journals) > 1 {
			r.t.Errorf("faults = %v, journals = %v", r.plane.auditor.faults, r.plane.auditor.journals)
		}
		if text := fmt.Sprintf("%+v", r.plane.auditor); strings.Contains(text, "hunter2") || strings.Contains(text, "no answer") {
			r.t.Errorf("evidence contains a secret or provider text: %s", text)
		}
	})
}

// RC-GOV-01: neither a clock moved back nor a slow reply extends a lease.
func TestLeaseTimeCannotBeExtended(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	for name, prepare := range map[string]func(*lease){
		"expired":       func(*lease) { clock.advance(protocol.LeaseDuration) },
		"clock back":    func(*lease) { clock.adjust(-time.Hour); clock.advance(protocol.LeaseDuration) },
		"suspended":     func(*lease) { clock.adjust(protocol.LeaseDuration) },
		"slow response": func(hold *lease) { sent := mark(clock); clock.advance(protocol.LeaseDuration); hold.extend(sent) },
	} {
		hold := newLease(context.Background(), context.Background(), clock, mark(clock))
		prepare(hold)
		if err := hold.commit(); !errors.Is(err, errExpired) {
			t.Errorf("%s: err = %v", name, err)
		}
		hold.extend(mark(clock))
		if err := hold.commit(); !errors.Is(err, errExpired) {
			t.Errorf("%s: an expired lease was revived: %v", name, err)
		}
	}
	hold := newLease(context.Background(), context.Background(), clock, mark(clock))
	clock.advance(20 * time.Second)
	hold.extend(mark(clock))
	clock.advance(20 * time.Second)
	if err := hold.commit(); err != nil {
		t.Fatalf("a renewed lease was refused: %v", err)
	}
	clock.advance(time.Hour)
	if hold.expired() || hold.ctx.Err() != nil {
		t.Fatal("a committed lease expired")
	}
}

// RC-GOV-01: a deployment that lost contact while preparing never begins, even if its provider ignores cancellation.
func TestExpiryDuringPreparationNeverChangesTheInstance(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	reached, proceed := make(chan struct{}, 1), make(chan struct{})
	r.engine.with(func() {
		r.engine.onPrepare = func(context.Context, Spec) error { reached <- struct{}{}; <-proceed; return nil }
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")})
	r.until("preparation starts", arrived(reached))
	r.down(true)
	r.clock.adjust(-time.Hour)
	r.pass(3 * protocol.LeaseDuration)
	close(proceed)
	r.until("the operation is given up", func() bool { return strings.Contains(r.logs.String(), "lease expired") })
	r.down(false)
	r.until("contact returns", r.recorded("contact.regained:observed"))
	if r.live("i1", "app.yml") != "first" || slices.Contains(r.engine.history(), "stop one") {
		t.Fatal("an expired operation changed the instance")
	}
	r.plane.with(func() {
		if _, reported := r.plane.results["o2"]; reported {
			t.Error("an expired operation reported a result")
		}
		for _, record := range r.plane.auditor.records {
			if record.Action == "operation.deploy" && record.OperationID == "o2" {
				explained := record.Phase == protocol.PhaseEnded && record.Outcome == protocol.StatusCancelled
				if !explained || record.Code != "lease_expired" {
					t.Errorf("the abandoned attempt was explained as %+v", record)
				}
			}
		}
	})
	if !slices.Contains(r.trail(), "operation.deploy:ended") {
		t.Errorf("trail = %v", r.trail())
	}
	r.sound()
}

// RC-GOV-01: a renewal answered after the lease ran out does not let the operation begin.
func TestSlowRenewalDoesNotAuthorise(t *testing.T) {
	r := newRig(t)
	r.start()
	wait, reached, _ := gate()
	r.engine.with(func() { r.engine.onPrepare = func(ctx context.Context, _ Spec) error { return wait(ctx) } })
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	r.until("preparation starts", arrived(reached))
	r.plane.with(func() {
		r.plane.onRenew = func() { r.clock.advance(protocol.LeaseDuration) }
	})
	r.until("the operation is given up", func() bool { return strings.Contains(r.logs.String(), "lease expired") })
	if len(r.engine.history()) != 0 {
		t.Fatalf("history = %v", r.engine.history())
	}
}

// RC-GOV-01: process changes and removal need a valid lease too.
func TestExpiryPreventsProcessChanges(t *testing.T) {
	for _, kind := range []protocol.Kind{protocol.KindStart, protocol.KindStop, protocol.KindRestart, protocol.KindRemove} {
		t.Run(string(kind), func(t *testing.T) {
			r := newRig(t)
			r.start()
			succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
			reached, proceed := make(chan struct{}, 1), make(chan struct{})
			r.engine.with(func() {
				r.engine.onPrepare = func(context.Context, Spec) error { reached <- struct{}{}; <-proceed; return nil }
			})
			// The first operation holds the instance until both leases have expired.
			r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")})
			r.until("the instance is held", arrived(reached))
			r.push(protocol.Operation{ID: "o3", Kind: kind})
			r.until("the second operation is claimed", func() bool {
				claimed := false
				r.plane.with(func() { claimed = r.plane.renewals["o3"] > 0 })

				return claimed
			})
			r.down(true)
			r.pass(protocol.LeaseDuration)
			close(proceed)
			r.until("both are given up", func() bool { return strings.Count(r.logs.String(), "lease expired") == 2 })
			if got := r.engine.history(); !slices.Equal(got, []string{"create one", "start one"}) || r.live("i1", "app.yml") != "first" {
				t.Fatalf("history = %v", got)
			}
		})
	}
}

// RC-GOV-02: work that has begun finishes offline, and evidence is delivered although another attempt was issued.
func TestExpiryAfterCommitCompletesOffline(t *testing.T) {
	r := newRig(t)
	r.start()
	reached, proceed := make(chan struct{}, 1), make(chan struct{})
	r.engine.with(func() {
		r.engine.onStart = func(context.Context, string) error { reached <- struct{}{}; <-proceed; return nil }
	})
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	r.until("the start begins", arrived(reached))
	r.down(true)
	r.pass(3 * protocol.LeaseDuration)
	close(proceed)
	r.until("the operation ends", func() bool { return strings.Contains(r.logs.String(), "Operation succeeded") })
	r.plane.with(func() { r.plane.attempts["o1"], r.plane.down = 2, false })
	r.until("the outcome is delivered", r.recorded("operation.deploy:ended"))
	r.until("the late result is settled", func() bool {
		refused := false
		r.plane.with(func() { refused = slices.Contains(r.plane.refusals, "o1") })

		return refused
	})
	want := []string{
		"operation.deploy:announced", "release.promoted:announced", "release.promoted:ended", "contact.lost:observed",
		"operation.deploy:ended",
	}
	if got := r.trail(); !slices.Equal(got[:min(len(got), len(want))], want) {
		t.Fatalf("trail = %v", got)
	}
	r.sound()
}

// RC-GOV-02: a release that fails offline is rolled back offline.
func TestFailureOfflineRollsBack(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	r.engine.with(func() {
		r.engine.onStart = func(context.Context, string) error { r.down(true); return nil }
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "broken", "second")})
	r.until("the previous release runs", func() bool {
		got := r.engine.history()

		return len(got) > 6 && got[len(got)-1] == "start one"
	})
	r.pass(2 * protocol.LeaseDuration)
	r.down(false)
	if result := r.result("o2"); !result.RolledBack || r.live("i1", "app.yml") != "first" {
		t.Fatalf("result = %+v", result)
	}
	if !slices.Contains(r.trail(), "release.rolled_back:ended") {
		t.Fatalf("trail = %v", r.trail())
	}
	r.sound()
}

// RC-GOV-03: a restarted machine starts what should be running, and nothing else, without the control plane.
func TestMachineRestartDuringOutageStartsApplications(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	for _, id := range []string{"i1", "i2", "i3"} {
		r.push(protocol.Operation{ID: "o" + id, InstanceID: id, Kind: protocol.KindDeploy, Running: id != "i3", Release: r.release("r1", id, "first")})
		succeed(t, r.result("o"+id))
	}
	r.push(protocol.Operation{ID: "o4", InstanceID: "i2", Kind: protocol.KindStop})
	succeed(t, r.result("o4"))
	stop()
	r.down(true)
	r.engine.with(func() {
		r.engine.log = nil
		for _, item := range r.engine.processes {
			item.running = false
		}
	})
	r.start()
	r.until("the application runs again", func() bool { return len(r.engine.history()) > 0 })
	r.pass(2 * protocol.ReportInterval)
	if got := r.engine.history(); !slices.Equal(got, []string{"start i1"}) {
		t.Fatalf("history = %v", got)
	}
	r.down(false)
	r.until("the restart is reported", r.recorded("instance.resumed:ended"))
	r.sound()
}

// RC-GOV-10: an interruption leaves an announcement without an outcome.
func TestInterruptionLeavesAnnouncementWithoutOutcome(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	wait, reached, _ := gate()
	r.engine.with(func() { r.engine.onStart = func(ctx context.Context, _ string) error { return wait(ctx) } })
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	r.until("the start begins", arrived(reached))
	r.down(true)
	stop()
	r.engine.with(func() { r.engine.onStart = nil })
	r.down(false)
	r.start()
	r.until("the recovery is delivered", r.recorded("instance.resumed:ended"))
	trail := r.trail()
	if !slices.Contains(trail, "operation.deploy:announced") || slices.Contains(trail, "operation.deploy:ended") {
		t.Fatalf("trail = %v", trail)
	}
	r.sound()
}

// RC-GOV-11: losing every kind of receipt records each event once.
func TestLostReceiptsDoNotDuplicateEvidence(t *testing.T) {
	r := newRig(t)
	r.plane.with(func() { r.plane.dropped = 3 })
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	r.until("the outcome is delivered", r.recorded("operation.deploy:ended"))
	r.until("the receipts were lost", func() bool {
		left := 1
		r.plane.with(func() { left = r.plane.dropped })

		return left == 0
	})
	seen := map[string]bool{}
	r.plane.with(func() {
		for _, record := range r.plane.auditor.records {
			if seen[record.ID] {
				t.Errorf("record %s was taken twice", record.ID)
			}
			seen[record.ID] = true
		}
	})
	r.sound()
}

// RC-GOV-13: without a writable journal nothing new begins, and applications keep running.
func TestUnwritableJournalStopsClaimsOnly(t *testing.T) {
	r := newRig(t)
	var broken atomic.Bool
	r.fault = func(step string) error {
		if broken.Load() && strings.HasPrefix(step, "journal:") {
			return errors.New("disk failure")
		}

		return nil
	}
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	stop()
	broken.Store(true)
	r.engine.with(func() { r.engine.processes["i1"].running = false })
	r.start()
	r.until("the application runs again", func() bool { return len(r.engine.history()) == 3 })
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindStop})
	r.pass(time.Minute)
	r.plane.with(func() {
		if len(r.plane.queue) != 1 {
			t.Error("work was claimed without a journal")
		}
	})
	broken.Store(false)
	succeed(t, r.result("o2"))
	r.until("the loss is reported", func() bool {
		lost := 0
		r.plane.with(func() { lost = len(r.plane.auditor.losses) })

		return lost == 1
	})
	r.plane.with(func() {
		if counts := r.plane.auditor.losses[0].Counts; counts[protocol.ActionResume] != 2 {
			t.Errorf("lost = %v", counts)
		}
	})
	r.sound()
}

// RC-GOV-13: a journal that fails between claim and commit refuses the operation instead of running it unrecorded.
func TestOperationIsRefusedWhenItCannotBeAnnounced(t *testing.T) {
	r := newRig(t)
	var broken atomic.Bool
	r.fault = func(step string) error {
		if broken.Load() && strings.HasPrefix(step, "journal:") {
			return errors.New("disk failure")
		}

		return nil
	}
	r.start()
	r.engine.with(func() {
		r.engine.onPrepare = func(context.Context, Spec) error { broken.Store(true); return nil }
	})
	result := r.deploy("o1", r.release("r1", "one", "first"))
	if result.Code != codeEvidence || len(r.engine.history()) != 0 || r.live("i1", "app.yml") != "" {
		t.Fatalf("result = %+v, history = %v", result, r.engine.history())
	}
}

// A long outage ends with policy, then evidence, then results, then a report, and only then new work.
func TestReconnectionFollowsTheRequiredOrder(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	reached, proceed := make(chan struct{}, 1), make(chan struct{})
	r.engine.with(func() {
		r.engine.onStart = func(context.Context, string) error { reached <- struct{}{}; <-proceed; return nil }
	})
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindRestart})
	r.until("the restart begins", arrived(reached))
	r.down(true)
	close(proceed)
	target := filepath.Join(r.directory, "instances", "i1", "files", "app.yml")
	if err := os.WriteFile(target, []byte("edited hunter2"), 0o666); err != nil {
		t.Fatal(err)
	}
	r.pass(20 * time.Minute)
	r.push(protocol.Operation{ID: "o3", Kind: protocol.KindStop})
	r.plane.with(func() { r.plane.down, r.plane.order = false, nil })
	succeed(t, r.result("o3"))
	var order []string
	r.plane.with(func() { order = slices.Clone(r.plane.order) })
	// The channels for sessions and transfers are separate from every other request, so they may return at any point.
	order = slices.DeleteFunc(order, func(name string) bool { return name == "sessions" || name == "transfers" })
	first := func(name string) int { return slices.Index(order, name) }
	if first("policies") != 0 || first("evidence") != 1 || first("results") < first("evidence") || first("reports") < first("results") || first("claims") < first("reports") {
		t.Fatalf("order = %v", order)
	}
	trail := r.trail()
	drifted := 0
	for _, entry := range trail {
		if entry == "instance.drifted:observed" {
			drifted++
		}
	}
	if drifted != 1 || !slices.Contains(trail, "contact.lost:observed") || slices.Contains(r.engine.history()[4:], "create one") {
		t.Fatalf("trail = %v", trail)
	}
	r.plane.with(func() {
		for _, record := range r.plane.auditor.records {
			if record.Action == protocol.ActionDrift && (record.Connected || !slices.Equal(record.Paths, []string{"app.yml"})) {
				t.Errorf("drift = %+v", record)
			}
		}
	})
	r.until("contact is recorded", r.recorded("contact.regained:observed"))
	r.sound()
}

// RC-GOV-15: a revoked agent keeps its applications, its evidence, and its results.
func TestRevokedAgentKeepsApplicationsAndEvidence(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	reached, proceed := make(chan struct{}, 1), make(chan struct{})
	r.engine.with(func() {
		r.engine.onStart = func(context.Context, string) error { reached <- struct{}{}; <-proceed; return nil }
	})
	r.push(protocol.Operation{ID: "o1", Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", "one", "first")})
	r.until("the start begins", arrived(reached))
	r.plane.with(func() { r.plane.revoked, r.plane.order = true, nil })
	close(proceed)
	r.until("the operation ends", func() bool { return strings.Contains(r.logs.String(), "Operation succeeded") })
	r.push(protocol.Operation{ID: "o2", Kind: protocol.KindStop})
	r.pass(10 * time.Minute)
	stop()
	r.start()
	r.pass(time.Minute)
	r.plane.with(func() {
		if len(r.plane.queue) != 1 || len(r.plane.results) != 0 {
			t.Errorf("a revoked agent worked: queue = %v, results = %v", r.plane.queue, r.plane.results)
		}
	})
	if got := r.engine.history(); !slices.Equal(got, []string{"create one", "start one"}) {
		t.Fatalf("history = %v", got)
	}
	r.plane.with(func() { r.plane.revoked = false })
	succeed(t, r.result("o1"))
	r.until("the evidence is delivered", r.recorded("operation.deploy:ended"))
	r.sound()
}

func TestRemovalErasesSecretsAndRetainsData(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "secret ${password}")))
	files := filepath.Join(r.directory, "instances", "i1", "files")
	if err := errors.Join(
		os.WriteFile(filepath.Join(files, "world.dat"), []byte("saved"), 0o666),
		os.WriteFile(filepath.Join(files, "app.yml"), []byte("edited hunter2"), 0o666),
	); err != nil {
		t.Fatal(err)
	}
	succeed(t, r.deploy("o2", r.release("r2", "one", "other ${password}")))
	r.push(protocol.Operation{ID: "o3", Kind: protocol.KindRemove})
	succeed(t, r.result("o3"))
	kept := false
	err := filepath.WalkDir(r.directory, func(name string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() == "agent.lock" {
			return err
		}
		content, err := os.ReadFile(name)
		if strings.Contains(string(content), "hunter2") {
			t.Errorf("%s holds a secret", name)
		}
		kept = kept || (entry.Name() == "world.dat" && string(content) == "saved")

		return err
	})
	if err != nil || !kept {
		t.Fatalf("kept = %v, err = %v", kept, err)
	}
}
