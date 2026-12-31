package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/release"
)

var errCrash = errors.New("simulated crash")

type source map[string][]byte

func (objects source) fetch(_ context.Context, digest string) (io.ReadCloser, error) {
	content, ok := objects[digest]
	if !ok {
		return nil, errors.New("not found")
	}

	return io.NopCloser(bytes.NewReader(content)), nil
}

// substitute is a deliberately small stand-in for the real resolver.
func substitute(content []byte, values map[string]string) ([]byte, error) {
	text := string(content)
	for name, value := range values {
		text = strings.ReplaceAll(text, "${"+name+"}", value)
	}
	if strings.Contains(text, "${missing}") {
		return nil, errors.New("undefined variable missing")
	}

	return []byte(text), nil
}

type world struct {
	t         *testing.T
	directory string
	objects   source
	cache     *Cache
	now       time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	objects := source{}
	cache, err := NewCache(filepath.Join(t.TempDir(), "objects"), 1<<20, objects.fetch)
	check(t, err)

	return &world{t: t, directory: filepath.Join(t.TempDir(), "instance"), objects: objects, cache: cache, now: time.Unix(1_800_000_000, 0)}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) open(hook Hook) *Engine {
	w.t.Helper()
	engine, err := Open(Settings{
		Directory: w.directory, Objects: w.cache, Substitute: substitute, Hook: hook, volatile: true,
		Now: func() time.Time { w.now = w.now.Add(time.Second); return w.now },
	})
	check(w.t, err)

	return engine
}

// pack treats names ending in * as executable and content containing ${ as a template.
func (w *world) pack(files map[string]string) Package {
	manifest := release.Manifest{Format: release.Format, Workload: release.Workload{Image: "app", Environment: map[string]string{"PASSWORD": "${password}"}}}
	manifest.Variables = []release.Variable{{Name: "password", Secret: &release.Secret{ID: "s", Version: 1}}}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		content := []byte(files[name])
		digest := release.HashContent(content)
		w.objects[digest] = content
		manifest.Files = append(manifest.Files, release.File{
			Path: strings.TrimSuffix(name, "*"), Digest: digest, Size: int64(len(content)),
			Executable: strings.HasSuffix(name, "*"), Template: strings.Contains(files[name], "${"),
		})
	}
	_, digest, err := release.EncodeManifest(manifest)
	check(w.t, err)

	return Package{Digest: digest, Manifest: manifest, Secrets: map[string]string{"password": "hunter2"}}
}

func (w *world) deploy(engine *Engine, label string, files map[string]string) (Tree, Promotion) {
	w.t.Helper()
	tree, err := engine.Prepare(context.Background(), w.pack(files))
	check(w.t, err)
	promotion, err := engine.Promote(tree, label)
	check(w.t, err)

	return tree, promotion
}

func (w *world) write(name, content string) {
	w.t.Helper()
	target := filepath.Join(w.directory, FilesDirectory, filepath.FromSlash(name))
	check(w.t, os.MkdirAll(filepath.Dir(target), 0o777))
	check(w.t, os.WriteFile(target, []byte(content), 0o666))
}

func snapshot(t *testing.T, directory string) map[string]string {
	t.Helper()
	files := map[string]string{}
	check(t, filepath.WalkDir(directory, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(name)
		relative, _ := filepath.Rel(directory, name)
		files[filepath.ToSlash(relative)] = string(content)

		return err
	}))

	return files
}

func (w *world) live() map[string]string {
	return snapshot(w.t, filepath.Join(w.directory, FilesDirectory))
}

func (w *world) backups() []string {
	return slices.Collect(maps.Values(snapshot(w.t, filepath.Join(w.directory, StateDirectory, backupsPath))))
}

func expect(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Fatalf("live files differ\n got: %v\nwant: %v", got, want)
	}
}

func rendered(files ...map[string]string) map[string]string {
	result := map[string]string{}
	for _, group := range files {
		for name, content := range group {
			result[strings.TrimSuffix(name, "*")] = strings.ReplaceAll(content, "${password}", "hunter2")
		}
	}

	return result
}

var (
	oldFiles = map[string]string{
		"app.yml": "old ${password}", "plugins/old.jar": "old jar", "plugins/Old/config.yml": "old config",
		"retired/deep/only.txt": "gone", "start.sh*": "#!old", "same.txt": "same", "swap": "a file", "nest/inner": "nested",
	}
	newFiles = map[string]string{
		"app.yml": "new ${password}", "plugins/new.jar": "new jar", "start.sh*": "#!new", "same.txt": "same",
		"swap/inner": "now a directory", "nest": "now a file", "server.properties": "managed now", "equal.txt": "equal",
	}
	unmanaged = map[string]string{"world/level.dat": "world", "plugins/Old/data.db": "database"}
	adopted   = map[string]string{"server.properties": "the operator's own", "equal.txt": "equal"}
)

func (w *world) populate() {
	engine := w.open(nil)
	w.deploy(engine, "one", oldFiles)
	check(w.t, engine.Confirm())
	for name, content := range rendered(unmanaged, adopted) {
		w.write(name, content)
	}
	check(w.t, engine.Close())
}

// crashAt fails the numbered step and everything after it, as the end of the process would.
func crashAt(step int, seen *int) Hook {
	return func(string) error {
		*seen++
		if *seen >= step {
			return errCrash
		}

		return nil
	}
}

func TestPromotionSurvivesInterruptionAtEveryStep(t *testing.T) {
	t.Parallel()
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("incoming tree damaged %v", corrupt), func(t *testing.T) {
			finished := false
			outcomes := map[string]int{}

			for step := 1; !finished; step++ {
				w := newWorld(t)
				w.populate()
				w.write("app.yml", "edited by hand")
				w.write("plugins/old.jar", "edited jar")

				setup := w.open(nil)
				tree, err := setup.Prepare(context.Background(), w.pack(newFiles))
				check(t, err)
				check(t, setup.Close())

				seen := 0
				engine := w.open(crashAt(step, &seen))
				_, err = engine.Promote(tree, "two")
				finished = err == nil
				check(t, engine.Close())

				if corrupt {
					check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, treesPath, tree.ID, contentName, "plugins", "new.jar"), []byte("rot"), 0o600))
				}

				engine = w.open(nil)
				pending, err := engine.Pending()
				check(t, err)
				recovery, err := engine.Recover()
				if err != nil {
					t.Fatalf("step %d: %v", step, err)
				}
				if recovery.Interrupted != pending {
					t.Fatalf("step %d: interrupted = %v with journal %v", step, recovery.Interrupted, pending)
				}
				state, err := engine.State()
				check(t, err)
				outcomes[state.Active.Release]++

				switch state.Active.Release {
				case "two":
					expect(t, w.live(), rendered(unmanaged, newFiles))
					for _, content := range []string{"edited by hand", "edited jar", adopted["server.properties"]} {
						if !slices.Contains(w.backups(), content) {
							t.Fatalf("step %d: %q was not backed up", step, content)
						}
					}
				case "one":
					want := rendered(oldFiles, unmanaged, adopted)
					if !pending {
						want["app.yml"], want["plugins/old.jar"] = "edited by hand", "edited jar"
					}
					expect(t, w.live(), want)
				default:
					t.Fatalf("step %d: active release %q", step, state.Active.Release)
				}
				if state.Good.Release != "one" {
					t.Fatalf("step %d: last known good is %q", step, state.Good.Release)
				}
				check(t, engine.Close())
			}

			if outcomes["one"] == 0 || outcomes["two"] == 0 {
				t.Fatalf("both outcomes must occur, got %v", outcomes)
			}
			t.Logf("outcomes %v", outcomes)
		})
	}
}

func TestRecoverySurvivesInterruption(t *testing.T) {
	if testing.Short() {
		t.Skip("interrupts several hundred recoveries")
	}
	t.Parallel()
	for _, corrupt := range []bool{false, true} {
		for first := 5; first < 60; first += 13 {
			for second := 1; ; second++ {
				w := newWorld(t)
				w.populate()
				engine := w.open(nil)
				tree, err := engine.Prepare(context.Background(), w.pack(newFiles))
				check(t, err)
				check(t, engine.Close())
				seen := 0
				engine = w.open(crashAt(first, &seen))
				_, _ = engine.Promote(tree, "two")
				check(t, engine.Close())
				if corrupt {
					check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, treesPath, tree.ID, contentName, "nest"), []byte("rot"), 0o600))
				}
				seen = 0
				engine = w.open(crashAt(second, &seen))
				_, interrupted := engine.Recover()
				check(t, engine.Close())
				engine = w.open(nil)
				_, err = engine.Recover()
				check(t, err)
				state, err := engine.State()
				check(t, err)
				if state.Active.Release == "two" {
					expect(t, w.live(), rendered(unmanaged, newFiles))
				} else {
					expect(t, w.live(), rendered(oldFiles, unmanaged, adopted))
				}
				check(t, engine.Close())
				if interrupted == nil {
					break
				}
			}
		}
	}
}

func TestRollbackReturnsFilesTheReleaseTookOver(t *testing.T) {
	w := newWorld(t)
	w.populate()
	engine := w.open(nil)
	defer engine.Close()

	_, promotion := w.deploy(engine, "two", newFiles)
	if !slices.Equal(promotion.Drifted, []string{"server.properties"}) {
		t.Fatalf("drifted = %v", promotion.Drifted)
	}
	w.write("app.yml", "changed while two was running")
	_, err := engine.Rollback()
	check(t, err)
	expect(t, w.live(), rendered(oldFiles, unmanaged, adopted))
	if !slices.Contains(w.backups(), "changed while two was running") {
		t.Fatal("the edit was lost")
	}
	state, err := engine.State()
	check(t, err)
	if state.Active.Release != "one" || state.Previous.Release != "two" || len(state.Adopted) != 0 {
		t.Fatalf("state = %+v", state)
	}
}

func TestFailedPromotionRestoresPreviousRelease(t *testing.T) {
	w := newWorld(t)
	w.populate()
	setup := w.open(nil)
	tree, err := setup.Prepare(context.Background(), w.pack(newFiles))
	check(t, err)
	check(t, setup.Close())

	engine := w.open(func(step string) error {
		if step == "files:rename:swap/inner" {
			return errors.New("disk full")
		}

		return nil
	})
	defer engine.Close()
	if _, err := engine.Promote(tree, "two"); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	expect(t, w.live(), rendered(oldFiles, unmanaged, adopted))
	if pending, err := engine.Pending(); pending || err != nil {
		t.Fatalf("pending = %v, %v", pending, err)
	}
}

func TestDamagedInstanceIsRepairedByNewRelease(t *testing.T) {
	w := newWorld(t)
	w.populate()
	engine := w.open(nil)
	tree, err := engine.Prepare(context.Background(), w.pack(newFiles))
	check(t, err)
	state, err := engine.State()
	check(t, err)
	check(t, engine.Close())

	seen := 0
	engine = w.open(crashAt(20, &seen))
	_, err = engine.Promote(tree, "two")
	if err == nil {
		t.Fatal("expected a crash")
	}
	check(t, engine.Close())
	for _, id := range []string{tree.ID, state.Active.Tree} {
		check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, treesPath, id, contentName, "same.txt"), []byte("rot"), 0o600))
	}

	engine = w.open(nil)
	defer engine.Close()
	if _, err := engine.Recover(); !errors.Is(err, ErrDamaged) {
		t.Fatalf("err = %v", err)
	}
	w.deploy(engine, "three", map[string]string{"app.yml": "repaired"})
	expect(t, w.live(), rendered(unmanaged, adopted, map[string]string{"app.yml": "repaired"}))
}

func TestUnchangedContentIsNotRewritten(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	first, _ := w.deploy(engine, "one", oldFiles)
	check(t, engine.Close())
	clear(w.objects)

	engine = w.open(func(step string) error {
		if strings.HasPrefix(step, "files:") {
			t.Errorf("unexpected live change %s", step)
		}

		return nil
	})
	defer engine.Close()
	second, promotion := w.deploy(engine, "two", oldFiles)
	if !second.Reused || second.ID != first.ID || promotion.Written != 0 {
		t.Fatalf("tree = %+v, promotion = %+v", second, promotion)
	}
	state, err := engine.State()
	check(t, err)
	if state.Active.Release != "two" || state.Previous.Tree != "" {
		t.Fatalf("state = %+v", state)
	}

	changed := w.pack(oldFiles)
	changed.Secrets = map[string]string{"password": "rotated"}
	third, err := engine.Prepare(context.Background(), changed)
	check(t, err)
	if third.Reused {
		t.Fatal("a changed secret reused the old tree")
	}
}

func TestDamagedTreeIsRebuiltAndDriftRestored(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	first, _ := w.deploy(engine, "one", oldFiles)
	check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, treesPath, first.ID, contentName, "same.txt"), []byte("SAME"), 0o600))
	w.write("same.txt", "drift")
	check(t, os.Remove(filepath.Join(w.directory, FilesDirectory, "swap")))
	drifted, err := engine.Inspect()
	check(t, err)
	if !slices.Equal(drifted, []string{"same.txt", "swap"}) {
		t.Fatalf("drifted = %v", drifted)
	}
	second, _ := w.deploy(engine, "one", oldFiles)
	if second.Reused {
		t.Fatal("a damaged tree was reused")
	}
	expect(t, w.live(), rendered(oldFiles))
}

func TestPreparationRejectsBeforeTouchingLiveFiles(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()

	missing := w.pack(map[string]string{"a": "${missing}", "b": "${missing}", "c": "fine"})
	_, err := engine.Prepare(context.Background(), missing)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), `"a"`) || !strings.Contains(err.Error(), `"b"`) {
		t.Fatalf("every faulty file must be named, got %v", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatal("the error leaks a secret")
	}

	secretless := w.pack(map[string]string{"a": "x"})
	secretless.Secrets = nil
	reservedName := w.pack(map[string]string{"a": "x"})
	literal := "x"
	reservedName.Digest = ""
	reservedName.Manifest.Variables = []release.Variable{{Name: "runtime.instance.id", Literal: &literal}}
	tampered := w.pack(map[string]string{"a": "x"})
	tampered.Manifest.Files[0].Size++
	unknown := w.pack(nil)
	unknown.Manifest.Format, unknown.Digest = 99, ""

	for name, source := range map[string]Package{
		"traversal":        w.pack(map[string]string{"../escape": "x"}),
		"case collision":   w.pack(map[string]string{"Same": "x", "same": "y"}),
		"parent is a file": w.pack(map[string]string{"a": "x", "a/b": "y"}),
		"missing secret":   secretless,
		"reserved name":    reservedName,
		"wrong digest":     tampered,
		"unknown format":   unknown,
	} {
		if _, err := engine.Prepare(context.Background(), source); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	source := w.pack(map[string]string{"a": "expected"})
	w.objects[source.Manifest.Files[0].Digest] = []byte("tampered")
	if _, err := engine.Prepare(context.Background(), source); !errors.Is(err, ErrMismatch) {
		t.Errorf("err = %v", err)
	}
	expect(t, w.live(), map[string]string{})
	if trees, _ := engine.list(treesPath); len(trees) != 0 {
		t.Errorf("unfinished trees remain: %v", trees)
	}
}

func TestPromotionRefusesObstructions(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.write("config/users.db", "unmanaged")
	tree, err := engine.Prepare(context.Background(), w.pack(map[string]string{"a": "x", "config": "file"}))
	check(t, err)
	if err := engine.Check(Pointer{Tree: tree.ID}); !errors.Is(err, ErrObstructed) {
		t.Fatalf("err = %v", err)
	}
	if _, err := engine.Promote(tree, "one"); !errors.Is(err, ErrObstructed) {
		t.Fatalf("err = %v", err)
	}
	expect(t, w.live(), map[string]string{"config/users.db": "unmanaged"})
}

func TestPromotionNeverFollowsSymbolicLinks(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	outside := t.TempDir()
	files := filepath.Join(w.directory, FilesDirectory)
	if err := os.Symlink(outside, filepath.Join(files, "linked")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("creating symbolic links needs a privilege")
		}
		t.Fatal(err)
	}
	tree, err := engine.Prepare(context.Background(), w.pack(map[string]string{"linked/a": "x"}))
	check(t, err)
	if _, err := engine.Promote(tree, "one"); !errors.Is(err, ErrObstructed) {
		t.Fatalf("err = %v", err)
	}

	check(t, os.Remove(filepath.Join(files, "linked")))
	w.deploy(engine, "one", map[string]string{"linked/a": "x", "file": "managed"})
	target := filepath.Join(outside, "target")
	check(t, os.WriteFile(target, []byte("untouched"), 0o600))
	check(t, os.WriteFile(filepath.Join(outside, "a"), []byte("untouched"), 0o600))
	check(t, os.Remove(filepath.Join(files, "file")))
	check(t, os.Symlink(target, filepath.Join(files, "file")))
	check(t, os.RemoveAll(filepath.Join(files, "linked")))
	check(t, os.Symlink(outside, filepath.Join(files, "linked")))

	_, promotion := w.deploy(engine, "two", map[string]string{"file": "managed"})
	if !slices.Equal(promotion.Drifted, []string{"linked/a", "file"}) {
		t.Fatalf("drifted = %v", promotion.Drifted)
	}
	expect(t, snapshot(t, outside), map[string]string{"target": "untouched", "a": "untouched"})
	info, err := os.Lstat(filepath.Join(files, "file"))
	check(t, err)
	if !info.Mode().IsRegular() {
		t.Fatal("the link was not replaced")
	}
}

func TestExecutableModeIsRestored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable permission")
	}
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "one", oldFiles)
	target := filepath.Join(w.directory, FilesDirectory, "start.sh")
	check(t, os.Chmod(target, 0o644))
	_, promotion := w.deploy(engine, "one", oldFiles)
	info, err := os.Stat(target)
	check(t, err)
	if info.Mode().Perm() != 0o777 || promotion.Written != 1 || len(promotion.Drifted) != 0 {
		t.Fatalf("mode = %v, promotion = %+v", info.Mode(), promotion)
	}
	parent, err := os.Stat(w.directory)
	check(t, err)
	if parent.Mode().Perm() != 0o700 {
		t.Fatalf("instance directory mode = %v", parent.Mode())
	}
}

func TestPruneKeepsWhatRollbackNeeds(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	engine.settings.Backups, engine.settings.Age = 1, time.Nanosecond
	w.deploy(engine, "good", oldFiles)
	check(t, engine.Confirm())
	w.write("server.properties", "the operator's own")
	w.deploy(engine, "taker", map[string]string{"server.properties": "managed"})
	for index := range 6 {
		w.write("server.properties", fmt.Sprint("edit ", index))
		w.deploy(engine, fmt.Sprint("release ", index), map[string]string{"server.properties": fmt.Sprint(index)})
		check(t, engine.Prune())
	}
	trees, err := engine.list(treesPath)
	check(t, err)
	if len(trees) != 3 {
		t.Fatalf("kept trees = %v", trees)
	}
	backups := w.backups()
	slices.Sort(backups)
	if !slices.Equal(backups, []string{"edit 5", "the operator's own"}) {
		t.Fatalf("backups = %v", backups)
	}
	_, err = engine.Rollback()
	check(t, err)
	expect(t, w.live(), rendered(oldFiles, map[string]string{"server.properties": "the operator's own"}))
}

func TestFirstReleaseHasNothingToRollBackTo(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "one", oldFiles)
	if _, err := engine.Rollback(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
}
