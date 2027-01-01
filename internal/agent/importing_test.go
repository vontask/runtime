package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/tree"
)

const importID = "0198a0c0-0000-7000-8000-000000000001"

// foreign is a directory of another system on the same machine.
type foreign struct {
	t    *testing.T
	root string
	data string
}

func newForeign(t *testing.T) *foreign {
	t.Helper()
	root := t.TempDir()
	source := &foreign{t: t, root: root, data: filepath.Join(root, "server")}
	source.write("world/level.dat", "level one")
	source.write("world/region/r.0.0.mca", strings.Repeat("region", 5000))
	source.write("world/region/r.0.1.mca", "soon deleted")
	source.write("logs/latest.log", "noise")
	source.write("app.yml", "the other system's own settings")

	return source
}

func (f *foreign) write(name, content string) {
	f.t.Helper()
	target := filepath.Join(f.data, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o640); err != nil {
		f.t.Fatal(err)
	}
}

func (f *foreign) delete(name string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.data, filepath.FromSlash(name))); err != nil {
		f.t.Fatal(err)
	}
}

// contentsOf describes every entry below a directory by its content.
func contentsOf(t *testing.T, directory string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.Walk(directory, func(name string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(directory, name)
		key := filepath.ToSlash(relative)
		switch {
		case info.IsDir():
			found[key] = "folder"
		case info.Mode()&os.ModeSymlink != 0:
			found[key], err = os.Readlink(name)
		default:
			var content []byte
			content, err = os.ReadFile(name)
			found[key] = fmt.Sprintf("%v %d %s", info.Mode(), info.ModTime().UnixNano(), content)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return found
}

func (f *foreign) request(id string, pass protocol.Pass, change func(*protocol.Import)) protocol.Operation {
	request := &protocol.Import{ID: importID, Pass: pass, Path: f.data, Exclude: []string{"logs/**"}}
	if change != nil {
		change(request)
	}

	return protocol.Operation{ID: id, Kind: protocol.KindImport, Import: request}
}

func (r *rig) settle(operation protocol.Operation) protocol.Result {
	r.t.Helper()
	r.push(operation)

	return r.result(operation.ID)
}

// expectImported compares everything but the files of the release with the source.
func (r *rig) expectImported(source *foreign, place string) {
	r.t.Helper()
	want, got := contentsOf(r.t, source.data), contentsOf(r.t, place)
	for _, name := range []string{"logs", "logs/latest.log", "app.yml"} {
		delete(want, name)
		delete(got, name)
	}
	for name := range got {
		if strings.HasPrefix(name, ".runtime") {
			delete(got, name)
		}
	}
	if fmt.Sprint(want) != fmt.Sprint(got) {
		r.t.Errorf("the instance has %v, want %v", got, want)
	}
}

func prepareImport(t *testing.T) (*rig, *foreign, func()) {
	t.Helper()
	r, source := newRig(t), newForeign(t)
	r.imports = []string{source.root}
	newGuarded(r)
	stop := r.start()
	volumes := func(workload *release.Workload) {
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/data/saved"}}
	}
	r.push(protocol.Operation{ID: "a1", Kind: protocol.KindDeploy, Release: r.native("r1", "settings of the release", volumes)})
	succeed(t, r.result("a1"))

	return r, source, stop
}

func TestImportCopiesInPasses(t *testing.T) {
	r, source, _ := prepareImport(t)
	before := contentsOf(t, source.data)
	first := r.settle(source.request("b1", protocol.PassCopy, nil))
	succeed(t, first)
	if first.Imported == nil || first.Imported.Copied == 0 || first.Imported.ListDigest != "" {
		t.Fatalf("first pass = %+v", first.Imported)
	}
	if fmt.Sprint(before) != fmt.Sprint(contentsOf(t, source.data)) {
		t.Error("the source was changed")
	}
	if _, err := os.Stat(filepath.Join(r.directory, "instances", "i1", "files", "world")); err == nil {
		t.Error("unverified data reached the instance")
	}
	for id, kind := range map[string]protocol.Kind{"b2": protocol.KindStart, "b3": protocol.KindRestart} {
		if result := r.settle(protocol.Operation{ID: id, Kind: kind, Running: true}); result.Code != codeImporting {
			t.Errorf("%s during an import = %+v", kind, result)
		}
	}
	source.write("world/level.dat", "level two, longer")
	source.write("world/players/new.dat", "a new player")
	source.delete("world/region/r.0.1.mca")
	final := r.settle(source.request("b4", protocol.PassFinal, nil))
	succeed(t, final)
	if final.Imported.ListDigest == "" || final.Imported.Copied >= first.Imported.Copied {
		t.Errorf("final pass = %+v after %+v", final.Imported, first.Imported)
	}
	live := filepath.Join(r.directory, "instances", "i1", "files")
	r.expectImported(source, live)
	if got := r.live("i1", "app.yml"); got != "settings of the release" {
		t.Errorf("the managed file is %q", got)
	}
	// A repeated operation whose result was lost reports the same outcome.
	again := r.settle(source.request("b5", protocol.PassFinal, nil))
	if succeed(t, again); *again.Imported != *final.Imported {
		t.Errorf("repeated = %+v, want %+v", again.Imported, final.Imported)
	}
	if result := r.settle(source.request("b6", protocol.PassDiscard, nil)); result.Code != codeReceived {
		t.Errorf("discarding a finished import = %+v", result)
	}
	succeed(t, r.settle(protocol.Operation{ID: "b7", Kind: protocol.KindStart, Running: true}))
}

func TestImportFillsVolume(t *testing.T) {
	r, source, _ := prepareImport(t)
	volume := func(request *protocol.Import) {
		request.Volume, request.Exclude = "world", []string{"logs/**", "app.yml"}
	}
	r.keep("i1", "world", "earlier")
	if result := r.settle(source.request("b1", protocol.PassCopy, volume)); result.Code != codeCrowded {
		t.Fatalf("occupied volume = %+v", result)
	}
	replace := func(request *protocol.Import) {
		volume(request)
		request.Replace = true
	}
	succeed(t, r.settle(source.request("b2", protocol.PassFinal, replace)))
	r.expectImported(source, r.volume("i1", "world"))
	if _, err := os.Stat(filepath.Join(r.volume("i1", "world"), "level.dat")); err == nil {
		t.Error("the replaced data is still there")
	}
}

// Wherever the final pass is interrupted, nothing starts on a partial copy, and the next attempt finishes the import.
func TestInterruptedImportIsFinished(t *testing.T) {
	for _, step := range []string{"import:verified", "import:journalled", "import:placed"} {
		t.Run(step, func(t *testing.T) {
			r, source, stop := prepareImport(t)
			var broken atomic.Bool
			r.fault = func(current string) error {
				if current == step && broken.Load() {
					return errors.New("the power failed")
				}

				return nil
			}
			succeed(t, r.settle(source.request("b1", protocol.PassCopy, nil)))
			broken.Store(true)
			if result := r.settle(source.request("b2", protocol.PassFinal, nil)); result.Status != protocol.StatusFailed {
				t.Fatalf("result = %+v", result)
			}
			if result := r.settle(protocol.Operation{ID: "b3", Kind: protocol.KindStart, Running: true}); result.Code != codeImporting {
				t.Fatalf("start = %+v", result)
			}
			stop()
			broken.Store(false)
			r.start()
			if result := r.settle(protocol.Operation{ID: "b4", Kind: protocol.KindStart, Running: true}); result.Code != codeImporting {
				t.Fatalf("start after a restart = %+v", result)
			}
			succeed(t, r.settle(source.request("b5", protocol.PassFinal, nil)))
			r.expectImported(source, filepath.Join(r.directory, "instances", "i1", "files"))
			succeed(t, r.settle(protocol.Operation{ID: "b6", Kind: protocol.KindStart, Running: true}))
		})
	}
}

func TestDiscardedImportLeavesInstanceData(t *testing.T) {
	r, source, _ := prepareImport(t)
	live := filepath.Join(r.directory, "instances", "i1", "files")
	before := contentsOf(t, live)
	succeed(t, r.settle(source.request("b1", protocol.PassCopy, nil)))
	succeed(t, r.settle(source.request("b2", protocol.PassDiscard, nil)))
	if after := contentsOf(t, live); fmt.Sprint(before) != fmt.Sprint(after) {
		t.Errorf("the data became %v", after)
	}
	if _, err := os.Stat(filepath.Join(r.directory, "instances", "i1", importsDirectory, importID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copy is still there: %v", err)
	}
	// Discarding is repeatable, because its result may be lost.
	succeed(t, r.settle(source.request("b3", protocol.PassDiscard, nil)))
	succeed(t, r.settle(protocol.Operation{ID: "b4", Kind: protocol.KindStart, Running: true}))
	if result := r.settle(source.request("b5", protocol.PassCopy, nil)); result.Code != codeRunning {
		t.Errorf("import into a running instance = %+v", result)
	}
}

func TestImportStaysBeneathItsRoots(t *testing.T) {
	r, source, _ := prepareImport(t)
	outside := newForeign(t)
	paths := map[string]string{
		"c1": outside.data, "c2": source.root, "c3": source.data + string(filepath.Separator) + "..", "c4": "server",
		"c5": r.directory,
	}
	for id, path := range paths {
		result := r.settle(source.request(id, protocol.PassCopy, func(request *protocol.Import) { request.Path = path }))
		if result.Code != codeForbidden {
			t.Errorf("import of %q = %+v", path, result)
		}
	}
	missing := func(request *protocol.Import) { request.Path = filepath.Join(source.root, "absent") }
	if result := r.settle(source.request("c6", protocol.PassCopy, missing)); result.Code != codeVanished {
		t.Errorf("missing source = %+v", result)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(outside.data, filepath.Join(source.root, "alias")); err != nil {
			t.Fatal(err)
		}
		alias := func(request *protocol.Import) { request.Path = filepath.Join(source.root, "alias") }
		if result := r.settle(source.request("c7", protocol.PassCopy, alias)); result.Code != codeForbidden {
			t.Errorf("source behind a link = %+v", result)
		}
	}
	// None of the refusals may have blocked the instance.
	succeed(t, r.settle(protocol.Operation{ID: "c8", Kind: protocol.KindStart, Running: true}))
}

func TestImportRootsAreChecked(t *testing.T) {
	directory := t.TempDir()
	for _, root := range []string{"relative", directory, filepath.Dir(directory), filepath.Join(directory, "instances")} {
		if err := checkImports([]string{root}, directory); err == nil {
			t.Errorf("root %q was accepted", root)
		}
	}
	if err := checkImports([]string{t.TempDir() + "2"}, directory); err != nil {
		t.Error(err)
	}
}

func TestImportRefusesAnOwnerItCannotAssign(t *testing.T) {
	for _, test := range []struct {
		user      string
		requested bool
		refused   bool
	}{
		{"0", false, false}, {"0:0", false, false}, {"1001", false, false}, {"1001:5", false, false},
		{"1000:1000", false, true}, {"1001", true, false}, {"1001:121", true, false}, {"1001:5", true, true},
		{"0:0", true, true}, {"1000", true, true},
	} {
		if err := checkOwner(test.user, test.requested, 1001, 121); (err != nil) != test.refused {
			t.Errorf("user %s, requested %v: %v", test.user, test.requested, err)
		}
	}
	if os.Geteuid() <= 0 {
		return
	}
	r, source, _ := prepareImport(t)
	other := func(request *protocol.Import) { request.Owner = fmt.Sprint(os.Geteuid() + 1) }
	if result := r.settle(source.request("b1", protocol.PassCopy, other)); result.Code != codeUnassignable {
		t.Errorf("import for another user = %+v", result)
	}
	// The refusal came before anything was blocked.
	succeed(t, r.settle(protocol.Operation{ID: "b2", Kind: protocol.KindStart, Running: true}))
}

// A real container works on data that was copied while another system still wrote it.
func TestDockerRunsOnImportedData(t *testing.T) {
	source := newForeign(t)
	s := newSite(t)
	s.stop()
	s.imports = []string{source.root}
	s.launch()
	// Only an agent that runs as root can give the copy to another user.
	user := "1000:1000"
	if self := os.Geteuid(); self > 0 {
		user = fmt.Sprintf("%d:%d", self, os.Getegid())
	}
	// The application runs as an ordinary user, reads what was imported, and writes beside it.
	const script = "sha256sum /data/world/level.dat /data/world/region/* /data/world/players/* >/data/world/sums && " +
		"echo changed >>/data/world/level.dat; exec sleep 600"
	deploy := protocol.Operation{
		ID: "o1", InstanceID: s.instance, Kind: protocol.KindDeploy,
		Release: s.script("r1", script, func(workload *release.Workload) { workload.User = user }),
	}
	settle := func(operation protocol.Operation) protocol.Result {
		t.Helper()
		operation.InstanceID = s.instance
		s.push(operation)
		var result protocol.Result
		s.wait(operation.ID+" ends", func() (found bool) {
			s.plane.with(func() { result, found = s.plane.results[operation.ID] })

			return found
		})

		return result
	}
	succeed(t, settle(deploy))
	succeed(t, settle(source.request("o2", protocol.PassCopy, nil)))
	if result := s.run("o3", protocol.KindStart, nil); result.Code != codeImporting {
		t.Fatalf("start = %+v", result)
	}
	source.write("world/level.dat", "level two")
	source.write("world/players/new.dat", "a new player")
	source.delete("world/region/r.0.1.mca")
	succeed(t, settle(source.request("o4", protocol.PassFinal, nil)))
	live := filepath.Join(s.directory, "instances", s.instance, "files")
	s.expectImported(source, live)
	if os.Geteuid() == 0 {
		for _, name := range []string{"world", "world/level.dat", "world/players/new.dat"} {
			info, err := os.Lstat(filepath.Join(live, filepath.FromSlash(name)))
			if err != nil || tree.Owner(info) != "1000:1000" {
				t.Errorf("%s belongs to %v, %v", name, tree.Owner(info), err)
			}
		}
	}
	succeed(t, s.run("o5", protocol.KindStart, nil))
	s.wait("the application has written", func() bool {
		content, _ := os.ReadFile(filepath.Join(live, "world", "level.dat"))

		return string(content) == "level twochanged\n"
	})
	sums := s.live(s.instance, "world/sums")
	for name, content := range map[string]string{
		"level.dat": "level two", "region/r.0.0.mca": strings.Repeat("region", 5000), "players/new.dat": "a new player",
	} {
		want := strings.TrimPrefix(release.HashContent([]byte(content)), "sha256:") + "  /data/world/" + name
		if !strings.Contains(sums, want) {
			t.Errorf("the container read %q, want %q", sums, want)
		}
	}
	if strings.Contains(sums, "r.0.1") {
		t.Errorf("the container saw a deleted file: %s", sums)
	}
}
