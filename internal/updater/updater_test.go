package updater

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/updatetest"
)

const (
	older = "1.0.0"
	newer = "1.1.0"
)

var errCrash = errors.New("the power failed")

// yard holds published releases that several installations can use.
type yard struct {
	folder    string
	authority *updatetest.Authority
	program   []byte
}

func newYard(t *testing.T) *yard {
	t.Helper()

	path, err := os.Executable()

	if err != nil {
		t.Fatal(err)
	}

	program, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	return &yard{folder: t.TempDir(), authority: updatetest.NewAuthority(t), program: program}
}

func (yard *yard) files(t *testing.T, component update.Component, own nature) map[string][]byte {
	t.Helper()

	content, err := json.Marshal(own)

	if err != nil {
		t.Fatal(err)
	}

	name := "runtime-" + string(component)

	if runtime.GOOS == "windows" {
		name += ".exe"
	}

	return map[string][]byte{name: yard.program, natureName: content}
}

func (yard *yard) publish(t *testing.T, component update.Component, own nature) {
	t.Helper()

	manifest := updatetest.Describe(own.Version)

	updatetest.Pack(t, yard.folder, &manifest, runtime.GOOS, runtime.GOARCH, yard.files(t, component, own))

	yard.authority.Publish(t, yard.folder, manifest)
}

// machine is one installation of a component.
type machine struct {
	t         *testing.T
	yard      *yard
	component update.Component
	directory string
	database  store
	mailbox   *update.Mailbox
	driver    *Process
	limits    Limits
}

func (yard *yard) install(t *testing.T, component update.Component, own nature) *machine {
	t.Helper()

	directory := t.TempDir()
	home := filepath.Join(directory, "versions", own.Version)

	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}

	for name, content := range yard.files(t, component, own) {
		if err := os.WriteFile(filepath.Join(home, name), content, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	pointed := []byte(`{"version":"` + own.Version + `"}`)

	if err := os.WriteFile(filepath.Join(directory, pointerName), pointed, 0o600); err != nil {
		t.Fatal(err)
	}

	database := store(filepath.Join(t.TempDir(), "database"))

	if err := database.write(own.Level); err != nil {
		t.Fatal(err)
	}

	machine := &machine{
		t: t, yard: yard, component: component, directory: directory, database: database,
		mailbox: update.NewMailbox(filepath.Join(directory, "exchange")),
		limits:  Limits{Drain: time.Second, Health: 15 * time.Second, Poll: 20 * time.Millisecond},
	}

	t.Cleanup(machine.cut)

	return machine
}

// boot returns a new updater, as after a start of the machine.
func (machine *machine) boot(trip func(string) error) *Updater {
	machine.t.Helper()

	machine.driver = NewProcess(ProcessOptions{
		Component: machine.component, Directory: machine.directory, Grace: 10 * time.Second,
		Source: update.Folder(machine.yard.folder), Output: io.Discard, trip: trip,
		Environment: append(os.Environ(), variableDatabase+"="+string(machine.database)),
	})

	updater := New(Options{
		Component: machine.component, Version: older, Source: update.Folder(machine.yard.folder),
		Verifier: machine.yard.authority.Verifier(), Driver: machine.driver, Mailbox: machine.mailbox,
		Limits: machine.limits, trip: trip,
	})

	if err := updater.open(machine.t.Context()); err != nil {
		machine.t.Fatal(err)
	}

	return updater
}

// cut ends the component with its updater, as when the machine loses power.
func (machine *machine) cut() {
	if machine.driver != nil {
		_ = machine.driver.Stop(machine.t.Context())
	}
}

func (machine *machine) request(version string, snapshot update.Snapshot) string {
	machine.t.Helper()

	id := uuid.NewString()

	if err := machine.mailbox.Send(update.Request{ID: id, Version: version, Snapshot: snapshot}); err != nil {
		machine.t.Fatal(err)
	}

	return id
}

// settle turns the updater until the replacement has ended and the component serves.
func (machine *machine) settle(updater *Updater, id string) *update.Replacement {
	machine.t.Helper()

	for limit := time.Now().Add(time.Minute); time.Now().Before(limit); time.Sleep(10 * time.Millisecond) {
		if err := updater.turn(machine.t.Context()); err != nil {
			machine.t.Fatal(err)
		}

		if last := updater.status.Replacement; last != nil && last.ID == id && last.Ended() {
			return last
		}
	}

	machine.t.Fatal("the replacement did not end")

	return nil
}

// verify requires that exactly one complete version serves with the schema that belongs to it.
func (machine *machine) verify(version string, level int) {
	machine.t.Helper()

	updater := machine.boot(nil)
	expected := version + " served schema "

	for limit := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err := updater.turn(machine.t.Context()); err != nil {
			machine.t.Fatal(err)
		}

		lines := machine.log()

		if len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], expected) {
			break
		}

		if time.Now().After(limit) {
			machine.t.Fatalf("version %s does not serve: %q", version, lines)
		}
	}

	if installed := updater.status.Installed; installed != version {
		machine.t.Errorf("installed = %s, want %s", installed, version)
	}

	if got := machine.database.read(); got != level {
		machine.t.Errorf("schema = %d, want %d", got, level)
	}

	for _, line := range machine.log() {
		if strings.HasPrefix(line, older+" served schema ") && line != older+" served schema 1" {
			machine.t.Errorf("the previous version worked with a newer schema: %q", line)
		}
	}
}

func (machine *machine) log() []string {
	content, err := os.ReadFile(string(machine.database) + ".log")

	if err != nil {
		return nil
	}

	return strings.Split(strings.TrimSpace(string(content)), "\n")
}

func (machine *machine) stages() []string {
	machine.t.Helper()

	status, err := machine.mailbox.Status()

	if err != nil {
		machine.t.Fatal(err)
	}

	stages := []string{}

	for _, step := range status.Replacement.Steps {
		if step.Outcome == update.OutcomeStarted {
			stages = append(stages, string(step.Stage))
		}
	}

	return stages
}

func TestReplacementRunsEveryStage(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 3})

	machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1})
	updater := machine.boot(nil)
	result := machine.settle(updater, machine.request(newer, update.SnapshotAutomatic))

	if result.State != update.StateSucceeded || result.From != older {
		t.Fatalf("result = %+v", result)
	}

	want := "verifying staging stopping snapshot migrating checking committed"

	if got := strings.Join(machine.stages(), " "); got != want {
		t.Errorf("stages = %s, want %s", got, want)
	}

	machine.cut()
	machine.verify(newer, 3)
}

// Every point of an update is interrupted once, for a release that works and for one that has to be taken back.
func TestCrashAtEveryPointLeavesOneCompleteVersion(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 3})

	faulty := newYard(t)

	faulty.publish(t, update.ComponentServer, nature{Version: newer, Level: 3, Trouble: "crash"})

	stages := []string{"verifying", "staging", "stopping", "snapshot", "migrating", "checking", "committed"}

	for _, stage := range stages {
		for _, moment := range []string{"before ", "after "} {
			version, level := older, 1

			if stage == "committed" {
				version, level = newer, 3
			}

			t.Run(moment+stage, func(t *testing.T) { crash(t, yard, moment+stage, version, level) })
		}
	}

	t.Run("pointed", func(t *testing.T) { crash(t, yard, "pointed", newer, 3) })

	for _, point := range []string{
		"before restoring", "stopped for restoring", "restored the database", "after restoring",
	} {
		t.Run(point, func(t *testing.T) { crash(t, faulty, point, older, 1) })
	}
}

func crash(t *testing.T, yard *yard, point string, version string, level int) {
	t.Helper()

	machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1})
	reached := false

	updater := machine.boot(func(current string) error {
		if current == point {
			reached = true

			return errCrash
		}

		return nil
	})

	id := machine.request(newer, update.SnapshotAutomatic)

	if err := updater.turn(t.Context()); !errors.Is(err, errCrash) {
		t.Fatalf("err = %v, want the crash", err)
	}

	if !reached {
		t.Fatal("the point was never reached")
	}

	machine.cut()

	result := machine.settle(machine.boot(nil), id)

	if want := (version == newer); (result.State == update.StateSucceeded) != want {
		t.Errorf("state = %s after a crash at %q", result.State, point)
	}

	if result.State == update.StateSucceeded && result.Remedy != nil {
		t.Errorf("a successful update has the remedy %+v", result.Remedy)
	}

	machine.cut()
	machine.verify(version, level)
}

func TestFaultyVersionIsRestored(t *testing.T) {
	cases := map[string]struct {
		code  string
		state update.State
	}{
		"crash":     {"start_failed", update.StateRestored},
		"unhealthy": {"unhealthy", update.StateRestored},
		"migration": {"migration_failed", update.StateRestored},
	}

	for trouble, want := range cases {
		t.Run(trouble, func(t *testing.T) {
			yard := newYard(t)

			yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 3, Trouble: trouble})

			machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1})
			machine.limits.Health = 3 * time.Second
			result := machine.settle(machine.boot(nil), machine.request(newer, update.SnapshotAutomatic))

			if result.State != want.state || result.Code != want.code || !result.Remedy.Automatic {
				t.Fatalf("result = %+v, remedy %+v", result, result.Remedy)
			}

			if steps := result.Remedy.Instructions; len(steps) != 2 || !strings.Contains(steps[1].Text, newer) {
				t.Errorf("the result does not say what to do next: %+v", steps)
			}

			if _, err := os.Stat(machine.driver.home(newer)); !errors.Is(err, os.ErrNotExist) {
				t.Error("the faulty version was kept")
			}

			machine.cut()
			machine.verify(older, 1)
		})
	}
}

func TestFailedCopyChangesNothing(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 3})

	machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1, Trouble: "copy"})
	result := machine.settle(machine.boot(nil), machine.request(newer, update.SnapshotAutomatic))

	if result.State != update.StateRestored || result.Code != "snapshot_failed" || result.Migrated {
		t.Fatalf("result = %+v", result)
	}

	machine.cut()
	machine.verify(older, 1)
}

// Without a copy nobody but a person can bring the database back, and the previous version must wait for that.
func TestExternalBackupNeedsAPerson(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 3, Trouble: "migration"})

	machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1})
	updater := machine.boot(nil)
	result := machine.settle(updater, machine.request(newer, update.SnapshotExternal))

	if result.State != update.StateFailed || result.Remedy.Automatic || len(result.Remedy.Instructions) == 0 {
		t.Fatalf("result = %+v, remedy %+v", result, result.Remedy)
	}

	for limit := time.Now().Add(10 * time.Second); time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
		if lines := machine.log(); len(lines) > 0 && lines[len(lines)-1] == older+" refused schema 2" {
			break
		}
	}

	if lines := machine.log(); lines[len(lines)-1] != older+" refused schema 2" {
		t.Fatalf("the previous version did not refuse the newer schema: %q", lines)
	}

	if err := machine.database.write(1); err != nil {
		t.Fatal(err)
	}

	machine.cut()
	machine.verify(older, 1)
}

func TestRefusedReleaseChangesNothing(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 3})
	yard.publish(t, update.ComponentServer, nature{Version: "0.9.0", Level: 1})

	archive := filepath.Join(yard.folder, newer, update.ArchiveName(newer, runtime.GOOS, runtime.GOARCH))
	manifest := filepath.Join(yard.folder, newer, update.ManifestName)

	damage := func(path string) func() {
		content, err := os.ReadFile(path)

		if err != nil {
			t.Fatal(err)
		}

		changed := append([]byte{}, content...)
		changed[len(changed)/2] ^= 1

		if err := os.WriteFile(path, changed, 0o600); err != nil {
			t.Fatal(err)
		}

		return func() { _ = os.WriteFile(path, content, 0o600) }
	}

	cases := map[string]struct {
		version string
		path    string
		code    string
	}{
		"changed archive":  {newer, archive, "release_refused"},
		"changed manifest": {newer, manifest, "release_refused"},
		"older release":    {"0.9.0", "", "downgrade_unsupported"},
		"unknown release":  {"1.9.0", "", "update_source_unavailable"},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			if test.path != "" {
				defer damage(test.path)()
			}

			machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1})
			result := machine.settle(machine.boot(nil), machine.request(test.version, update.SnapshotAutomatic))

			if result.State != update.StateFailed || result.Code != test.code {
				t.Fatalf("result = %+v", result)
			}

			running, err := machine.driver.Running(t.Context())

			if err != nil || !running {
				t.Errorf("the component was stopped: %v", err)
			}

			machine.cut()
			machine.verify(older, 1)
		})
	}
}

// An agent that is still working keeps its process. Its update fails instead.
func TestBusyAgentIsNotStopped(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentAgent, nature{Version: newer, Level: 1})

	machine := yard.install(t, update.ComponentAgent, nature{Version: older, Level: 1})
	updater := machine.boot(nil)

	if err := updater.turn(t.Context()); err != nil {
		t.Fatal(err)
	}

	first := machine.driver.child
	result := machine.settle(updater, machine.request(newer, ""))

	if result.State != update.StateFailed || result.Code != "drain_timeout" {
		t.Fatalf("result = %+v", result)
	}

	if machine.driver.child != first || !first.alive() {
		t.Error("the agent was stopped while it worked")
	}
}

func TestRepeatedRequestDoesNothing(t *testing.T) {
	yard := newYard(t)

	yard.publish(t, update.ComponentServer, nature{Version: newer, Level: 1})

	machine := yard.install(t, update.ComponentServer, nature{Version: older, Level: 1})
	updater := machine.boot(nil)
	result := machine.settle(updater, machine.request(newer, update.SnapshotAutomatic))
	steps := len(result.Steps)

	for range 5 {
		if err := updater.turn(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if last := updater.status.Replacement; last.ID != result.ID || len(last.Steps) != steps {
		t.Errorf("the request was carried out again: %+v", last)
	}
}
