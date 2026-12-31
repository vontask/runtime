package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/capture"
	"github.com/vontask/runtime/internal/protocol"
)

func (w *world) locate(name string) string {
	return filepath.Join(w.directory, FilesDirectory, filepath.FromSlash(name))
}

func (w *world) kept(backup string) string {
	w.t.Helper()
	content, err := os.ReadFile(filepath.Join(w.directory, StateDirectory, filepath.FromSlash(backup)))
	check(w.t, err)

	return string(content)
}

func TestSourceLeadsBackToTheTemplate(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	tree, _ := w.deploy(engine, "one", map[string]string{"app.conf": "a=${password}\nb=1\n", "deep/plain.txt": "plain"})
	// The cache may evict the template at any time.
	check(t, os.RemoveAll(w.cache.directory))

	source, err := engine.Source("app.conf")
	check(t, err)
	if string(source.Template) != "a=${password}\nb=1\n" || len(source.Spans) != 1 || !source.Spans[0].Secret || !source.Expanded {
		t.Fatalf("%+v", source)
	}
	result, err := capture.Compare(source, []byte("a=hunter2\nb=2\n"), nil)
	check(t, err)
	if result.Form != protocol.FormContent || string(result.Content) != "a=${password}\nb=2\n" {
		t.Fatalf("%+v", result)
	}
	source, err = engine.Source("deep/plain.txt")
	check(t, err)
	if string(source.Template) != "plain" || string(source.Rendered) != "plain" || source.Expanded || len(source.Secrets) != 1 {
		t.Fatalf("%+v", source)
	}
	if _, err := engine.Source("other"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	for name, content := range snapshot(t, filepath.Join(w.directory, StateDirectory)) {
		if (strings.HasSuffix(name, originsName) || strings.Contains(name, templatesName)) && strings.Contains(content, "hunter2") {
			t.Fatalf("%s contains a secret", name)
		}
	}

	// A damaged template is noticed, and the next preparation makes a new tree instead of keeping it.
	check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, treesPath, tree.ID, templatesName, "app.conf"), []byte("rot"), 0o600))
	if _, err := engine.Source("app.conf"); !errors.Is(err, ErrDamaged) {
		t.Fatal(err)
	}
	check(t, os.MkdirAll(w.cache.directory, 0o700))
	again, _ := w.deploy(engine, "one", map[string]string{"app.conf": "a=${password}\nb=1\n", "deep/plain.txt": "plain"})
	if again.Reused {
		t.Fatal("the damaged tree was reused")
	}
	if _, err := engine.Source("app.conf"); err != nil {
		t.Fatal(err)
	}
}

func TestTreeWithoutPositionsStaysInUse(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	files := map[string]string{"app.conf": "a=${password}", "plain.txt": "plain"}
	tree, _ := w.deploy(engine, "one", files)

	// This is what an earlier version left behind.
	directory := filepath.Join(treesPath, tree.ID)
	tree.Origins = ""
	digest, err := engine.state.encode(directory+"/"+manifestName, tree)
	check(t, err)
	_, err = engine.state.replace(directory+"/"+readyName, strings.NewReader(digest), 0o600, "")
	check(t, err)
	check(t, engine.state.erase(directory+"/"+originsName))
	check(t, engine.state.erase(directory+"/"+templatesName))

	again, _ := w.deploy(engine, "two", files)
	if !again.Reused || again.ID != tree.ID {
		t.Fatal("the tree was made again")
	}
	if _, err := engine.Source("app.conf"); !errors.Is(err, ErrNoSource) {
		t.Fatal(err)
	}
	if source, err := engine.Source("plain.txt"); err != nil || string(source.Template) != "plain" {
		t.Fatalf("%+v %v", source, err)
	}
	w.write("app.conf", "edited")
	if restored, err := engine.Restore([]string{"app.conf"}); err != nil || len(restored) != 1 {
		t.Fatalf("%v %v", restored, err)
	}
}

func TestRestoreBacksUpOnlyWhatDiffers(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	files := map[string]string{"app.yml": "new ${password}", "same.txt": "same", "deep/gone.txt": "gone", "start.sh*": "run"}
	w.deploy(engine, "one", files)
	w.write("app.yml", "edited")
	w.write("world/level.dat", "world")
	check(t, os.RemoveAll(w.locate("deep")))

	restored, err := engine.Restore([]string{"app.yml", "same.txt", "deep/gone.txt"})
	check(t, err)
	if len(restored) != 2 || w.kept(restored[0].Backup) != "edited" || restored[0].Previous == "" || restored[1].Backup != "" || restored[1].Previous != "" {
		t.Fatalf("%+v", restored)
	}
	expect(t, w.live(), rendered(files, map[string]string{"world/level.dat": "world"}))
	if _, err := engine.Restore([]string{"world/level.dat"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		check(t, os.Chmod(w.locate("start.sh"), 0o600))
		restored, err := engine.Restore([]string{"start.sh"})
		if err != nil || len(restored) != 1 || restored[0].Backup != "" {
			t.Fatalf("%+v %v", restored, err)
		}
	}

	// Copies of rendered files expire like those of a promotion.
	stale, err := engine.Stale(w.now.AddDate(1, 0, 0))
	check(t, err)
	if !slices.Contains(stale, restored[0].Backup) {
		t.Fatalf("%v", stale)
	}
	// Restorations obey the limit for backups.
	engine.settings.Space = 1
	for range 5 {
		w.write("app.yml", "edited again")
		_, err := engine.Restore([]string{"app.yml"})
		check(t, err)
	}
	if found := w.backups(); len(found) != 1 {
		t.Fatalf("%v", found)
	}
}

func TestRestoreNeverLosesNewerContent(t *testing.T) {
	w := newWorld(t)
	edits := 0
	limit := 2
	engine := w.open(func(step string) error {
		if step == "files:rename:app.yml" && edits < limit {
			edits++
			check(t, os.WriteFile(w.locate("app.yml"), []byte("edit "+strings.Repeat("x", edits)), 0o600))
		}

		return nil
	})
	defer engine.Close()
	files := map[string]string{"app.yml": "new ${password}"}
	limit = 0
	w.deploy(engine, "one", files)
	w.write("app.yml", "first")
	limit = 2
	restored, err := engine.Restore([]string{"app.yml"})
	check(t, err)
	if len(restored) != 1 || w.kept(restored[0].Backup) != "edit xx" {
		t.Fatalf("%+v", restored)
	}
	for _, content := range []string{"first", "edit x", "edit xx"} {
		if !slices.Contains(w.backups(), content) {
			t.Errorf("%q was lost", content)
		}
	}
	expect(t, w.live(), rendered(files))

	// A file that never rests is left to its writer.
	w.write("app.yml", "busy")
	limit = 100
	if restored, err := engine.Restore([]string{"app.yml"}); !errors.Is(err, ErrChanged) || len(restored) != 0 {
		t.Fatalf("%v %v", restored, err)
	}
	if live := w.live()["app.yml"]; !strings.HasPrefix(live, "edit ") || len(w.live()) != 1 {
		t.Fatalf("%q", w.live())
	}
}

func TestRestoreSurvivesInterruptionAtEveryStep(t *testing.T) {
	files := map[string]string{"app.yml": "new ${password}", "deep/two.txt": "two", "three.txt": "three"}
	names := []string{"app.yml", "deep/two.txt", "three.txt"}
	for step, finished := 1, false; !finished; step++ {
		w := newWorld(t)
		engine := w.open(nil)
		w.deploy(engine, "one", files)
		check(t, engine.Close())
		w.write("app.yml", "edited one")
		w.write("three.txt", "edited three")
		check(t, os.RemoveAll(w.locate("deep")))

		seen := 0
		engine = w.open(crashAt(step, &seen))
		_, err := engine.Restore(names)
		finished = err == nil
		check(t, engine.Close())
		for name, edited := range map[string]string{"app.yml": "edited one", "three.txt": "edited three"} {
			live := w.live()[name]
			if live != edited && (live != rendered(files)[name] || !slices.Contains(w.backups(), edited)) {
				t.Fatalf("step %d: %s is %q with backups %q", step, name, live, w.backups())
			}
		}

		engine = w.open(nil)
		_, err = engine.Recover()
		check(t, err)
		for name := range w.live() {
			if strings.Contains(name, ".runtime-") {
				t.Fatalf("step %d: %s was left", step, name)
			}
		}
		_, err = engine.Restore(names)
		check(t, err)
		expect(t, w.live(), rendered(files))
		check(t, engine.Close())
	}
}

func TestRestoreNeverFollowsLinks(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	files := map[string]string{"app.yml": "new ${password}", "deep/two.txt": "two", "folder": "file", "last.txt": "last"}
	w.deploy(engine, "one", files)
	outside := t.TempDir()
	check(t, os.WriteFile(filepath.Join(outside, "two.txt"), []byte("outside"), 0o600))
	for _, name := range []string{"app.yml", "folder", "deep/two.txt", "deep"} {
		check(t, os.Remove(w.locate(name)))
	}
	if err := os.Symlink(outside, w.locate("deep")); err != nil {
		t.Skip(err)
	}
	check(t, os.Symlink(filepath.Join(outside, "two.txt"), w.locate("app.yml")))
	check(t, os.Mkdir(w.locate("folder"), 0o700))
	w.write("last.txt", "edited")

	findings, err := engine.Survey(nil)
	check(t, err)
	for _, found := range findings {
		if found.Special == (found.Path == "last.txt") || found.Missing || found.Failure != nil || !found.Differs() {
			t.Errorf("%+v", found)
		}
	}
	restored, err := engine.Restore([]string{"app.yml", "deep/two.txt", "folder", "last.txt"})
	if !errors.Is(err, ErrObstructed) || len(restored) != 2 {
		t.Fatalf("%+v %v", restored, err)
	}
	if w.kept(restored[0].Backup) != filepath.Join(outside, "two.txt") || !strings.HasSuffix(restored[0].Backup, ".link") {
		t.Fatalf("%+v", restored)
	}
	if got := snapshot(t, outside); len(got) != 1 || got["two.txt"] != "outside" {
		t.Fatalf("%v", got)
	}
	info, err := os.Lstat(w.locate("app.yml"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("%v %v", info, err)
	}
}

func TestRestoreWaitsForAPromotion(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "one", oldFiles)
	_, err := engine.state.encode(journalPath, Journal{ID: "x"})
	check(t, err)
	if _, err := engine.Restore([]string{"app.yml"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestSurveyReadsOnlyWhatMayHaveChanged(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "one", map[string]string{"a.txt": "one", "b.txt": "two", "deep/c.txt": "three"})
	survey := func(known map[string]Signature) map[string]Finding {
		findings, err := engine.Survey(known)
		check(t, err)
		result := map[string]Finding{}
		for _, found := range findings {
			result[found.Path] = found
		}

		return result
	}
	first := survey(nil)
	known := map[string]Signature{}
	for name, found := range first {
		if found.Differs() || found.Signature.Digest != found.Entry.Digest {
			t.Fatalf("%+v", found)
		}
		known[name] = found.Signature
	}

	// A change that keeps size and time is only found by a complete survey.
	check(t, os.WriteFile(w.locate("a.txt"), []byte("ONE"), 0o600))
	check(t, os.Chtimes(w.locate("a.txt"), known["a.txt"].Modified, known["a.txt"].Modified))
	check(t, os.Chmod(w.locate("a.txt"), 0o666))
	w.write("b.txt", "longer")
	check(t, os.RemoveAll(w.locate("deep")))
	second := survey(known)
	if second["a.txt"].Differs() || !second["b.txt"].Differs() || !second["deep/c.txt"].Missing {
		t.Fatalf("%+v", second)
	}
	if !survey(nil)["a.txt"].Differs() {
		t.Fatal("the complete survey found nothing")
	}
}

func TestMarked(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	marked := func(want bool) {
		t.Helper()
		if got, err := engine.Marked(); err != nil || got != want {
			t.Fatalf("%v %v", got, err)
		}
	}
	marked(true)
	w.deploy(engine, "one", map[string]string{"a.txt": "a"})
	marked(true)
	check(t, os.Remove(w.locate(markerName)))
	marked(false)
	w.write(markerName, "a file")
	marked(false)
	w.deploy(engine, "two", map[string]string{"a.txt": "b"})
	marked(false)
	check(t, os.Remove(w.locate(markerName)))
	w.deploy(engine, "three", map[string]string{"a.txt": "c"})
	marked(true)

	if runtime.GOOS != "windows" {
		check(t, os.Rename(w.locate("."), w.directory+"-moved"))
		marked(false)
		check(t, os.MkdirAll(w.locate(markerName), 0o700))
		marked(false)
	}
	// An earlier version left no directory, which proves nothing.
	state, err := engine.State()
	check(t, err)
	state.Marked = false
	_, err = engine.state.encode(statePath, state)
	check(t, err)
	marked(true)
	check(t, engine.Close())
}
