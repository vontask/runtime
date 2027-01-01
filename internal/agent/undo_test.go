package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vontask/runtime/internal/agent/files"
	"github.com/vontask/runtime/internal/protocol"
)

const restoreID = "restore-1"

// undoRig runs an instance with live data and a volume, and stages a backup of both for a restore.
type undoRig struct {
	*rig

	volumes string
}

func newUndoRig(t *testing.T) *undoRig {
	t.Helper()

	r := &undoRig{rig: newRig(t)}
	r.volumes = filepath.Join(r.directory, "volumes", "i1")

	return r
}

func (r *undoRig) write(name, content string) {
	r.t.Helper()

	location := r.at(name)

	if err := os.MkdirAll(filepath.Dir(location), 0o777); err != nil {
		r.t.Fatal(err)
	}

	if err := os.WriteFile(location, []byte(content), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// at resolves "volume:name" below the volumes and everything else below the live directory.
func (r *undoRig) at(name string) string {
	if rest, volume := strings.CutPrefix(name, "volume:"); volume {
		return filepath.Join(r.volumes, rest)
	}

	return filepath.Join(r.directory, "instances", "i1", "files", name)
}

func (r *undoRig) shows(name, want string) {
	r.t.Helper()

	content, err := os.ReadFile(r.at(name))

	if want == "" {
		if !os.IsNotExist(err) {
			r.t.Fatalf("%s = %q, %v; it should not exist", name, content, err)
		}

		return
	}

	if err != nil || string(content) != want {
		r.t.Fatalf("%s = %q, %v; want %q", name, content, err, want)
	}
}

func (r *undoRig) running() bool {
	running := false

	r.engine.with(func() { running = r.engine.processes["i1"] != nil && r.engine.processes["i1"].running })

	return running
}

// aside lists what restores put beside the live directory and the volumes.
func (r *undoRig) aside() []string {
	r.t.Helper()

	var found []string

	for _, directory := range []string{filepath.Join(r.directory, "instances", "i1"), r.volumes} {
		entries, err := os.ReadDir(directory)

		if err != nil && !os.IsNotExist(err) {
			r.t.Fatal(err)
		}

		for _, entry := range entries {
			if strings.Contains(entry.Name(), restoreID) {
				found = append(found, entry.Name())
			}
		}
	}

	return found
}

// prepare deploys an application, writes data, and stages a backup that holds an earlier state of it.
func (r *undoRig) prepare() protocol.Operation {
	r.t.Helper()

	succeed(r.t, r.deploy("o1", r.release("r1", "one", "release one")))
	r.write("world.dat", "before the restore")
	r.write("volume:data/state.db", "volume before the restore")

	archive := writeArchive(r.t, archiveEntry{name: "world.dat", content: "from the backup"},
		archiveEntry{name: files.BackupVolumePrefix + "data/state.db", content: "volume from the backup"},
		archiveEntry{name: files.BackupVolumePrefix + "fresh/new.db", content: "new volume"})
	list := writeList(r.t,
		files.PackedFile{Path: "world.dat", Size: 15, Digest: digestOf("from the backup")},
		files.PackedFile{Volume: "data", Kind: files.KindVolume},
		files.PackedFile{Volume: "data", Path: "state.db", Size: 22, Digest: digestOf("volume from the backup")},
		files.PackedFile{Volume: "fresh", Kind: files.KindVolume},
		files.PackedFile{Volume: "fresh", Path: "new.db", Size: 10, Digest: digestOf("new volume")})

	payload := &protocol.Restore{RestoreID: restoreID, ArchiveTransferID: "archive-1", ManifestTransferID: "list-1"}
	restores := filepath.Join(r.directory, "instances", "i1", "restores")

	if err := os.MkdirAll(restores, 0o700); err != nil {
		r.t.Fatal(err)
	}

	stage := func(source, name string) string {
		content, err := os.ReadFile(source)

		if err != nil {
			r.t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(restores, name), content, 0o600); err != nil {
			r.t.Fatal(err)
		}

		return digestOf(string(content))
	}

	payload.ArchiveDigest = stage(archive, "archive-1.archive")
	payload.ManifestDigest = stage(list, "list-1.manifest")

	return protocol.Operation{ID: "restore", Kind: protocol.KindRestore, Running: true, Restore: payload}
}

func (r *undoRig) restore() {
	r.t.Helper()

	operation := r.prepare()
	r.push(operation)
	succeed(r.t, r.result(operation.ID))
	r.shows("world.dat", "from the backup")
	r.shows("volume:data/state.db", "volume from the backup")
	r.shows("volume:fresh/new.db", "new volume")
	r.write("world.dat", "written after the restore")
	r.write("volume:data/later.db", "written after the restore")
}

func undoing(id string) protocol.Operation {
	return protocol.Operation{
		ID: id, Kind: protocol.KindRestore, Running: true, Restore: &protocol.Restore{RestoreID: restoreID, Undo: true},
	}
}

// undone checks that the replaced data is back and that the undo lost nothing.
func (r *undoRig) undone() {
	r.t.Helper()

	r.shows("world.dat", "before the restore")
	r.shows("volume:data/state.db", "volume before the restore")
	r.shows("volume:data/later.db", "")
	r.shows("volume:data.displaced-"+restoreID+"/later.db", "written after the restore")
	r.shows("volume:fresh.displaced-"+restoreID+"/new.db", "new volume")
	r.shows("../files.displaced-"+restoreID+"/world.dat", "written after the restore")

	if !r.running() {
		r.t.Fatalf("the application does not run again: %v", r.engine.history())
	}
}

func TestUndoPutsReplacedDataBackAndKeepsNewData(t *testing.T) {
	r := newUndoRig(t)
	r.start()
	r.restore()
	r.push(undoing("undo"))
	succeed(t, r.result("undo"))
	r.undone()

	// A repeated request finds the work done and changes nothing.
	r.push(undoing("again"))
	succeed(t, r.result("again"))
	r.undone()

	r.push(protocol.Operation{
		ID: "delete", Kind: protocol.KindRestore, Restore: &protocol.Restore{RestoreID: restoreID, Accept: true},
	})
	succeed(t, r.result("delete"))

	if left := r.aside(); len(left) != 0 {
		t.Fatalf("the deletion left %v", left)
	}

	r.shows("world.dat", "before the restore")
}

func TestUndoKeepsFilesOfTheCurrentRelease(t *testing.T) {
	r := newUndoRig(t)
	r.start()
	r.restore()
	succeed(t, r.deploy("o2", r.release("r2", "two", "release two")))
	r.push(undoing("undo"))
	succeed(t, r.result("undo"))
	r.undone()
	r.shows("app.yml", "release two")

	// The next deployment finds the files that it recorded.
	succeed(t, r.deploy("o3", r.release("r3", "three", "release three")))
	r.shows("app.yml", "release three")
	r.shows("world.dat", "before the restore")
}

func TestRefusedPermitLeavesInstanceRunning(t *testing.T) {
	for _, undo := range []bool{false, true} {
		r := newUndoRig(t)
		r.start()

		var operation protocol.Operation

		if undo {
			r.restore()
			operation = undoing("undo")
		} else {
			operation = r.prepare()
		}

		before := r.aside()
		r.engine.with(func() { r.engine.log = nil })
		r.plane.with(func() { r.plane.refusal = "forbidden" })
		r.push(operation)
		result := r.result(operation.ID)

		if result.Status != protocol.StatusFailed || result.Code != "forbidden" {
			t.Fatalf("undo = %t: result = %+v", undo, result)
		}

		if log := r.engine.history(); len(log) != 0 || !r.running() {
			t.Fatalf("undo = %t: the application was touched: %v", undo, log)
		}

		if after := r.aside(); !slices.Equal(before, after) {
			t.Fatalf("undo = %t: staging remained: %v, before %v", undo, after, before)
		}

		if undo {
			r.shows("world.dat", "written after the restore")
		} else {
			r.shows("world.dat", "before the restore")
		}
	}
}

func TestUnansweredPermitFailsSafe(t *testing.T) {
	r := newUndoRig(t)
	r.start()
	operation := r.prepare()
	r.engine.with(func() { r.engine.log = nil })
	r.plane.with(func() { r.plane.mute = true })
	r.push(operation)
	r.until("the lease expires", func() bool { return strings.Contains(r.logs.String(), errExpired.Error()) })

	if log := r.engine.history(); len(log) != 0 || !r.running() || len(r.aside()) != 0 {
		t.Fatalf("an unanswered question changed the instance: %v, %v", log, r.aside())
	}

	// The next attempt still has the archive.
	r.plane.with(func() { r.plane.mute = false })
	operation.Attempt = 2
	r.push(operation)
	succeed(t, r.result(operation.ID))
	r.shows("world.dat", "from the backup")
}

// TestInterruptedUndoFinishes ends the agent's process at every step of an undo and starts another.
func TestInterruptedUndoFinishes(t *testing.T) {
	steps := []struct {
		name string

		// at is how often the step has to be reached before the process ends.
		at int
	}{
		{"undo:journalled", 1}, {"undo:displaced", 1}, {"undo:placed", 1}, {"undo:displaced", 2}, {"undo:placed", 2},
		{"undo:displaced", 3}, {"undo:marked", 1},
	}

	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			r := newUndoRig(t)

			var mutex sync.Mutex

			seen, dead := 0, false
			r.fault = func(reached string) error {
				mutex.Lock()
				defer mutex.Unlock()

				if reached == step.name {
					seen++
				}

				if dead = dead || seen == step.at && reached == step.name; dead {
					return context.Canceled
				}

				return nil
			}

			stop := r.start()
			r.restore()
			r.push(undoing("undo"))
			r.until("the undo is interrupted", func() bool {
				return strings.Contains(r.logs.String(), errAbandoned.Error())
			})
			stop()

			r.fault = nil
			r.start()

			// Recovery finishes the swap without the control plane, and the next attempt starts the application.
			again := undoing("undo")
			again.Attempt = 2
			r.push(again)
			succeed(t, r.result("undo"))
			r.undone()
		})
	}
}

func TestFailedUndoReturnsDisplacedData(t *testing.T) {
	root := t.TempDir()
	plan := undoPlan{RestoreID: restoreID}

	put := func(name, content string) string {
		location := filepath.Join(root, name)

		if err := os.MkdirAll(location, 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(location, "file"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return location
	}

	for _, name := range []string{"one", "two"} {
		target := put(name, "current "+name)
		plan.Entries = append(plan.Entries, undoEntry{
			Target: target, Kept: target + suffixReplaced + restoreID, Displaced: target + suffixDisplaced + restoreID,
		})
	}

	// The data of the second directory has gone missing, so the first one has to be returned.
	put("one"+suffixReplaced+restoreID, "kept one")

	paths := locateRestore(root, restoreID)

	if err := os.Rename(plan.Entries[1].Target, plan.Entries[1].Target+".elsewhere"); err != nil {
		t.Fatal(err)
	}

	if err := writeRecord(paths.undo, plan); err != nil {
		t.Fatal(err)
	}

	if err := (&Agent{}).reinstate(&plan, paths); err == nil {
		t.Fatal("an undo without its data succeeded")
	}

	for name, want := range map[string]string{"one": "current one", "one" + suffixReplaced + restoreID: "kept one"} {
		if content, err := os.ReadFile(filepath.Join(root, name, "file")); err != nil || string(content) != want {
			t.Fatalf("%s = %q, %v", name, content, err)
		}
	}

	for _, gone := range []string{paths.undo, paths.undone, plan.Entries[0].Displaced} {
		if found, err := pathExists(gone); err != nil || found {
			t.Fatalf("%s remained: %v", gone, err)
		}
	}
}

func TestInterruptedRestoreIsFinishedByRecovery(t *testing.T) {
	r := newUndoRig(t)
	stop := r.start()
	operation := r.prepare()
	stop()

	// The process ended after the live directory was moved aside.
	live := r.at("")
	paths := locateRestore(filepath.Join(r.directory, "instances", "i1", restoresDirectory), restoreID)
	plan := restorePlan{RestoreID: restoreID, Managed: []string{"app.yml"}, Entries: []swapEntry{{
		Target: filepath.Clean(live), Staging: filepath.Clean(live) + suffixStaging + restoreID,
		Replaced: filepath.Clean(live) + suffixReplaced + restoreID, HadTarget: true,
	}}}

	if err := os.MkdirAll(plan.Entries[0].Staging, 0o700); err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{"world.dat": "from the backup", "app.yml": "release one"} {
		if err := os.WriteFile(filepath.Join(plan.Entries[0].Staging, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := writeRecord(paths.journal, plan); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(plan.Entries[0].Target, plan.Entries[0].Replaced); err != nil {
		t.Fatal(err)
	}

	r.start()
	r.until("recovery finishes the swap", func() bool {
		found, err := pathExists(paths.marker)

		return err == nil && found
	})
	r.shows("world.dat", "from the backup")

	// The attempt that follows neither asks nor swaps again, even when the author has lost the permission.
	r.plane.with(func() { r.plane.refusal = "forbidden" })
	operation.Attempt = 2
	r.push(operation)
	succeed(t, r.result(operation.ID))

	if !r.running() {
		t.Fatal("the application was not started")
	}

	r.plane.with(func() { r.plane.refusal = "" })
	r.push(undoing("undo"))
	succeed(t, r.result("undo"))
	r.shows("world.dat", "before the restore")
}

func TestRemovalDeletesReplacedData(t *testing.T) {
	r := newUndoRig(t)
	r.start()
	r.restore()
	r.push(protocol.Operation{ID: "remove", Kind: protocol.KindRemove})
	succeed(t, r.result("remove"))

	if left := r.aside(); len(left) != 0 {
		t.Fatalf("the removal left %v", left)
	}

	r.shows("volume:data/state.db", "volume from the backup")
}
