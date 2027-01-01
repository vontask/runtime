package tree_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/tree"
)

type mirrored struct {
	t      *testing.T
	source string
	out    string
	owner  string
	admit  func(total, missing int64) error
	report func(done, total int64)
}

func newMirrored(t *testing.T) *mirrored {
	base := t.TempDir()
	m := &mirrored{t: t, source: filepath.Join(base, "source"), out: filepath.Join(base, "out")}
	write(t, filepath.Join(m.source, "world", "level.dat"), bytes.Repeat([]byte("level"), 400), 0o640)
	write(t, filepath.Join(m.source, "start.sh"), []byte("exec java"), 0o750)

	return m
}

func (m *mirrored) run(final bool) (tree.Tally, error) {
	m.t.Helper()
	root, err := os.OpenRoot(m.source)
	if err != nil {
		m.t.Fatal(err)
	}
	defer root.Close()
	mirror := tree.Mirror{
		Source: root, Destination: m.out, Prefix: "files", Owner: m.owner, Final: final,
		Skip:   func(name string, _ bool) (bool, error) { return name == "cache", nil },
		Admit:  func(total, missing int64) error { return nil },
		Report: func(int64, int64) {},
	}
	if m.admit != nil {
		mirror.Admit = m.admit
	}
	if m.report != nil {
		mirror.Report = m.report
	}

	return mirror.Run(m.t.Context())
}

func (m *mirrored) read(name string) string {
	content, _ := os.ReadFile(filepath.Join(m.out, "files", filepath.FromSlash(name)))

	return string(content)
}

func TestMirrorCarriesOnlyChanges(t *testing.T) {
	m := newMirrored(t)
	write(t, filepath.Join(m.source, "cache", "big"), []byte("left behind"), 0o600)
	first, err := m.run(false)
	if err != nil || first.Copied != 2009 || first.Bytes != 2009 {
		t.Fatalf("first pass = %+v, %v", first, err)
	}
	write(t, filepath.Join(m.source, "world", "new.dat"), []byte("new"), 0o600)
	if err := os.Remove(filepath.Join(m.source, "start.sh")); err != nil {
		t.Fatal(err)
	}
	final, err := m.run(true)
	if err != nil || final.Copied != 3 || final.Header.ListDigest == "" {
		t.Fatalf("final pass = %+v, %v", final, err)
	}
	for _, name := range []string{"start.sh", "cache"} {
		if _, err := os.Stat(filepath.Join(m.out, "files", name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is in the copy: %v", name, err)
		}
	}
	if m.read("world/new.dat") != "new" {
		t.Error("the new file is missing")
	}
}

// Neither a write that keeps size and time nor damage to the copy may pass the final comparison.
func TestFinalMirrorComparesContent(t *testing.T) {
	m := newMirrored(t)
	when := time.Unix(1700000000, 0)
	source := filepath.Join(m.source, "start.sh")
	if err := os.Chtimes(source, when, when); err != nil {
		t.Fatal(err)
	}
	if _, err := m.run(false); err != nil {
		t.Fatal(err)
	}
	write(t, source, []byte("exec JAVA"), 0o750)
	if err := os.Chtimes(source, when, when); err != nil {
		t.Fatal(err)
	}
	if _, err := m.run(true); err != nil || m.read("start.sh") != "exec JAVA" {
		t.Fatalf("copy = %q, %v", m.read("start.sh"), err)
	}
}

func TestFinalMirrorNoticesWriter(t *testing.T) {
	for name, change := range map[string]func(m *mirrored){
		"write":  func(m *mirrored) { write(t, filepath.Join(m.source, "start.sh"), []byte("another"), 0o750) },
		"create": func(m *mirrored) { write(t, filepath.Join(m.source, "late"), []byte("late"), 0o600) },
		"delete": func(m *mirrored) { _ = os.Remove(filepath.Join(m.source, "start.sh")) },
	} {
		t.Run(name, func(t *testing.T) {
			m := newMirrored(t)
			// The last report comes after every file was read and before the source is looked at again.
			m.report = func(done, total int64) {
				if done == total {
					change(m)
				}
			}
			if _, err := m.run(true); !errors.Is(err, tree.ErrChanged) {
				t.Fatalf("error = %v", err)
			}
			m.report = nil
			if _, err := m.run(true); err != nil {
				t.Fatalf("after the writer stopped: %v", err)
			}
		})
	}
}

func TestMirrorStopsBeforeWriting(t *testing.T) {
	m := newMirrored(t)
	full := errors.New("full")
	m.admit = func(int64, int64) error { return full }
	if _, err := m.run(false); !errors.Is(err, full) {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.out, "files")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something was written: %v", err)
	}
}

func TestMirrorRefusesEscapingLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege")
	}
	for name, links := range map[string]map[string]string{
		"absolute": {"link": "/etc/passwd"},
		"parent":   {"link": "../secret"},
		"deep":     {"world/link": "../../secret"},
		"chained":  {"here": ".", "world/inner": "../here/..", "last": "world/inner/../secret"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMirrored(t)
			write(t, filepath.Join(filepath.Dir(m.source), "secret"), []byte("secret"), 0o600)
			for link, target := range links {
				if err := os.Symlink(target, filepath.Join(m.source, link)); err != nil {
					t.Fatal(err)
				}
			}
			for _, final := range []bool{false, true} {
				if _, err := m.run(final); !errors.Is(err, tree.ErrRefused) {
					t.Errorf("final %v: error = %v", final, err)
				}
			}
		})
	}
	m := newMirrored(t)
	for link, target := range map[string]string{"latest": "world/level.dat", "world/up": "../start.sh", "dangling": "absent"} {
		if err := os.Symlink(target, filepath.Join(m.source, link)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.run(true); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(m.out, "files", "latest")); err != nil || target != "world/level.dat" {
		t.Errorf("link = %q, %v", target, err)
	}
}
