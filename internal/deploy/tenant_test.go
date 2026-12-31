package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEvacuateRepeatsAnInterruptedMove(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(source, "world", "region.dat"), "complete")
	write(filepath.Join(target, "world", "region.dat"), "part")
	write(filepath.Join(target, "moved.dat"), "earlier")
	for range 2 {
		if err := Evacuate(source, target); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"world/region.dat": "complete", "moved.dat": "earlier"} {
		if content, err := os.ReadFile(filepath.Join(target, name)); err != nil || string(content) != want {
			t.Errorf("%s = %q, %v", name, content, err)
		}
	}
	if left, err := os.ReadDir(source); err != nil || len(left) != 0 {
		t.Errorf("left = %v, %v", left, err)
	}
}

func TestDuplicateKeepsLinksAndContent(t *testing.T) {
	source, target := t.TempDir(), t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	directory := filepath.Join(source, "data", "deep")
	if err := errors.Join(os.WriteFile(outside, []byte("private"), 0o600), os.MkdirAll(directory, 0o700),
		os.WriteFile(filepath.Join(directory, "file"), []byte("kept"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(directory, "link")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if err := duplicate(source, target, "data"); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(target, "data", "deep", "file"))
	link, failure := os.Readlink(filepath.Join(target, "data", "deep", "link"))
	if err != nil || failure != nil || string(content) != "kept" || link != outside {
		t.Errorf("content = %q, %v, link = %q, %v", content, err, link, failure)
	}
}

func TestSuppliedDirectoryMustExist(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := openTenancy(Settings{Files: missing}); err == nil {
		t.Error("a missing directory was accepted")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory was created: %v", err)
	}
}
