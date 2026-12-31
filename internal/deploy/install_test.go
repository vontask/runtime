package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func (w *world) install(engine *Engine, key string, files map[string]string) Installation {
	w.t.Helper()
	id, directory, err := engine.Stage()
	check(w.t, err)
	for name, content := range files {
		target := filepath.Join(directory, filepath.FromSlash(name))
		check(w.t, os.MkdirAll(filepath.Dir(target), 0o777))
		check(w.t, os.WriteFile(target, []byte(content), 0o666))
	}
	check(w.t, os.MkdirAll(filepath.Join(directory, "logs", "empty"), 0o777))
	sealed, err := engine.Seal(context.Background(), id, key)
	check(w.t, err)

	return sealed
}

func (w *world) replace(engine *Engine, label string, files map[string]string, source Installation, force bool) {
	w.t.Helper()
	tree, err := engine.Prepare(context.Background(), w.pack(files))
	check(w.t, err)
	_, err = engine.Replace(Pointer{Tree: tree.ID, Release: label, Install: source.ID}, force)
	check(w.t, err)
}

var (
	firstInstall = map[string]string{
		"server.jar": "server one", "server.properties": "default", "libs/a.jar": "a", "libs/old.jar": "old lib", "app.yml": "sample",
		"eula.txt": "same", "edited-and-gone.txt": "shipped",
	}
	secondInstall = map[string]string{
		"server.jar": "server two", "server.properties": "new default", "libs/a.jar": "a", "libs/b.jar": "b", "eula.txt": "same",
	}
	releaseFiles = map[string]string{"app.yml": "real", "plugins/mine.jar": "mine"}
)

func TestInstalledFilesBelongToTheApplicationAfterwards(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()

	w.write("eula.txt", "the operator's own")
	first := w.install(engine, "k1", firstInstall)
	w.replace(engine, "one", releaseFiles, first, false)
	check(t, engine.Confirm())
	want := rendered(firstInstall, releaseFiles)
	expect(t, w.live(), want)
	if _, err := os.Stat(filepath.Join(w.directory, FilesDirectory, "logs", "empty")); err != nil {
		t.Fatal(err)
	}

	// Edits are neither drift nor claimed, and another release with the same installation leaves them alone.
	w.write("server.properties", "tuned")
	check(t, os.Remove(filepath.Join(w.directory, FilesDirectory, "eula.txt")))
	drifted, err := engine.Inspect()
	check(t, err)
	claims, err := Claims(w.directory)
	check(t, err)
	if _, claimed := claims["server.properties"]; len(drifted) > 0 || claimed {
		t.Fatalf("drifted %v, claimed %v", drifted, claimed)
	}
	found, err := engine.Installed("k1")
	check(t, err)
	if found.ID != first.ID {
		t.Fatalf("found %q", found.ID)
	}
	w.replace(engine, "two", map[string]string{"app.yml": "newer"}, found, false)
	want = rendered(firstInstall, map[string]string{"app.yml": "newer", "server.properties": "tuned"})
	delete(want, "eula.txt")
	expect(t, w.live(), want)

	// Force returns what the procedure produced.
	w.replace(engine, "two", map[string]string{"app.yml": "newer"}, w.install(engine, "k1", firstInstall), true)
	expect(t, w.live(), rendered(firstInstall, map[string]string{"app.yml": "newer"}))
	if !slices.Contains(w.backups(), "tuned") {
		t.Fatal("the edit was not backed up")
	}
	if _, err := engine.Rollback(); err != nil {
		t.Fatal(err)
	}
	if live := w.live(); live["server.properties"] != "tuned" || live["app.yml"] != "real" {
		t.Fatalf("live = %v", live)
	}

	// A release without an installation takes away only what nobody changed.
	w.deploy(engine, "three", releaseFiles)
	expect(t, w.live(), rendered(releaseFiles, map[string]string{"server.properties": "tuned"}))
	check(t, engine.Confirm())
	check(t, engine.Prune())
}

func TestReplacingAnInstallationSurvivesInterruptionAtEveryStep(t *testing.T) {
	t.Parallel()
	for _, corrupt := range []bool{false, true} {
		finished := false
		outcomes := map[string]int{}

		for step := 1; !finished; step++ {
			w := newWorld(t)
			setup := w.open(nil)
			w.replace(setup, "one", releaseFiles, w.install(setup, "k1", firstInstall), false)
			check(t, setup.Confirm())
			w.write("server.properties", "tuned")
			w.write("edited-and-gone.txt", "kept")
			w.write("world/level.dat", "world")
			second := w.install(setup, "k2", secondInstall)
			tree, err := setup.Prepare(context.Background(), w.pack(map[string]string{"app.yml": "newer"}))
			check(t, err)
			check(t, setup.Close())

			seen := 0
			engine := w.open(crashAt(step, &seen))
			_, err = engine.Replace(Pointer{Tree: tree.ID, Release: "two", Install: second.ID}, false)
			finished = err == nil
			check(t, engine.Close())
			if corrupt {
				check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, installsPath, second.ID, contentName, "libs", "b.jar"), []byte("rot"), 0o600))
			}

			engine = w.open(nil)
			if _, err := engine.Recover(); err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
			state, err := engine.State()
			check(t, err)
			outcomes[state.Active.Release]++
			extra := map[string]string{"world/level.dat": "world", "edited-and-gone.txt": "kept"}
			if state.Active.Release == "two" {
				expect(t, w.live(), rendered(secondInstall, extra, map[string]string{"app.yml": "newer"}))
				if !slices.Contains(w.backups(), "tuned") {
					t.Fatalf("step %d: the edit was not backed up", step)
				}
				_, err = engine.Rollback()
				check(t, err)
			}
			expect(t, w.live(), rendered(firstInstall, releaseFiles, extra, map[string]string{"server.properties": "tuned"}))
			check(t, engine.Close())
		}
		if outcomes["one"] == 0 || outcomes["two"] == 0 {
			t.Fatalf("both outcomes must occur, got %v", outcomes)
		}
	}
}

func TestUnfinishedInstallationIsNeverUsed(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()

	id, directory, err := engine.Stage()
	check(t, err)
	check(t, os.WriteFile(filepath.Join(directory, "half"), nil, 0o600))
	if _, err := engine.Installed("k1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	_, err = engine.Recover()
	check(t, err)
	if _, err := os.Stat(filepath.Join(w.directory, StateDirectory, installsPath, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}

	// Damage found later makes the procedure run again.
	sealed := w.install(engine, "k1", firstInstall)
	check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, installsPath, sealed.ID, contentName, "server.jar"), []byte("rot"), 0o600))
	if _, err := engine.Installed("k1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	check(t, engine.Purge())
	if _, err := os.Stat(filepath.Join(w.directory, StateDirectory, installsPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("installations outlived the secrets")
	}
}

func TestInstalledLinksAreKeptAndNeverFollowed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()

	id, directory, err := engine.Stage()
	check(t, err)
	check(t, os.WriteFile(filepath.Join(directory, "tool.js"), []byte("tool"), 0o755))
	check(t, os.Symlink("tool.js", filepath.Join(directory, "tool")))
	check(t, os.Symlink("/etc", filepath.Join(directory, "outside")))
	sealed, err := engine.Seal(context.Background(), id, "k1")
	check(t, err)
	w.replace(engine, "one", releaseFiles, sealed, false)
	for name, want := range map[string]string{"tool": "tool.js", "outside": "/etc"} {
		if got, err := os.Readlink(filepath.Join(w.directory, FilesDirectory, name)); err != nil || got != want {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
	w.deploy(engine, "two", releaseFiles)
	expect(t, w.live(), releaseFiles)
}
