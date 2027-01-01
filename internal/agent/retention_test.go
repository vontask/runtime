package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

func (r *rig) retired(id string) int {
	r.t.Helper()
	names, err := filepath.Glob(filepath.Join(r.directory, "retired", "*-"+id))
	if err != nil {
		r.t.Fatal(err)
	}

	return len(names)
}

// Retired data is erased on schedule across restarts and failures, with evidence, and never for an instance that is
// active again.
func TestRetiredDataIsErasedOnSchedule(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	for _, id := range []string{"i1", "i2"} {
		r.push(protocol.Operation{ID: "deploy" + id, InstanceID: id, Kind: protocol.KindDeploy, Running: true, Release: r.release("r1", id, "first")})
		succeed(t, r.result("deploy"+id))
		if err := os.WriteFile(filepath.Join(r.directory, "instances", id, "files", "world.dat"), []byte("saved"), 0o666); err != nil {
			t.Fatal(err)
		}
		r.push(protocol.Operation{ID: "remove" + id, InstanceID: id, Kind: protocol.KindRemove})
		succeed(t, r.result("remove"+id))
	}
	// The second instance came back to this machine.
	r.push(protocol.Operation{ID: "again", InstanceID: "i2", Placement: 3, Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "two", "second")})
	succeed(t, r.result("again"))
	foreign := filepath.Join(r.directory, "retired", "notes")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := errors.Join(os.Mkdir(foreign, 0o700), os.Mkdir(outside, 0o700), os.WriteFile(filepath.Join(outside, "keep"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	names, _ := filepath.Glob(filepath.Join(r.directory, "retired", "*-i1"))
	if err := os.Symlink(outside, filepath.Join(names[0], "files", "escape")); err != nil && !strings.Contains(err.Error(), "privilege") {
		t.Fatal(err)
	}
	r.clock.advance(sweeping)
	r.pass(time.Minute)
	if r.retired("i1") != 1 || r.retired("i2") != 1 {
		t.Fatal("data was erased before its time")
	}
	stop()
	r.clock.advance(30 * 24 * time.Hour)
	var broken atomic.Bool
	broken.Store(true)
	r.fault = func(step string) error {
		if broken.Load() && step == "retention:erase" {
			return errors.New("disk failure")
		}

		return nil
	}
	r.start()
	r.until("the failure is reported", r.recorded("instance.erased:ended"))
	if r.retired("i1") != 1 {
		t.Fatal("a failed erasure deleted the directory")
	}
	broken.Store(false)
	r.clock.advance(sweeping)
	r.until("the data is erased", func() bool { return r.retired("i1") == 0 })
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatalf("a link was followed: %v", err)
	}
	if _, err := os.Stat(foreign); err != nil || r.retired("i2") != 1 || r.live("i2", "app.yml") != "second" {
		t.Fatalf("something else was erased: %v", err)
	}
	r.until("the erasure is reported", func() bool { return count(r.trail(), "instance.erased:ended") == 2 })
	r.plane.with(func() {
		for _, record := range r.plane.auditor.records {
			if record.Action == protocol.ActionErase && record.InstanceID != "i1" {
				t.Errorf("record = %+v", record)
			}
		}
	})
	// Once removed again, both copies follow the schedule.
	r.push(protocol.Operation{ID: "last", InstanceID: "i2", Placement: 3, Kind: protocol.KindRemove})
	succeed(t, r.result("last"))
	r.clock.advance(sweeping)
	r.until("the older copy is erased", func() bool { return r.retired("i2") == 1 })
}

// Whatever holds an instance during the search must not put off erasing its secrets until the next full search.
func TestSecretsOfBusyInstanceAreErasedSoon(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first ${password}")))
	succeed(t, r.deploy("o2", r.release("r2", "one", "second ${password}")))
	reached, proceed := make(chan struct{}, 1), make(chan struct{})
	r.engine.with(func() {
		r.engine.onStart = func(context.Context, string) error { reached <- struct{}{}; <-proceed; return nil }
	})
	r.push(protocol.Operation{ID: "o3", Kind: protocol.KindRestart})
	r.until("the restart begins", arrived(reached))
	r.clock.advance(7 * 24 * time.Hour)
	r.pass(time.Minute)
	close(proceed)
	// The instance stays busy for as long as this machine needs, which says nothing about the agent.
	succeed(t, r.result("o3"))
	released := r.clock.Elapsed()
	// At this pace the wait ends before the next regular sweep, which would erase the tree as well.
	r.step = 50 * time.Millisecond
	r.until("the old tree is erased", r.recorded("release.erased:ended"))
	if waited := r.clock.Elapsed() - released; waited > sweeping*3/4 {
		t.Fatalf("the erasure took %s", waited)
	}
}

func TestSupersededSecretsAreErasedOnSchedule(t *testing.T) {
	r := newRig(t)
	stop := r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first ${password}")))
	succeed(t, r.deploy("o2", r.release("r2", "one", "second ${password}")))
	trees := func() int {
		names, _ := filepath.Glob(filepath.Join(r.directory, "instances", "i1", "state", "trees", "*"))

		return len(names)
	}
	if trees() != 2 {
		t.Fatalf("trees = %d", trees())
	}
	stop()
	r.clock.advance(7 * 24 * time.Hour)
	r.start()
	r.until("the old tree is erased", func() bool { return trees() == 1 })
	r.until("the erasure is reported", r.recorded("release.erased:ended"))
	if r.live("i1", "app.yml") != "second hunter2" || slices.Contains(r.engine.history(), "stop one") && count(r.engine.history(), "stop one") > 1 {
		t.Fatalf("history = %v", r.engine.history())
	}
	r.push(protocol.Operation{ID: "o3", Kind: protocol.KindRestart})
	succeed(t, r.result("o3"))
}
