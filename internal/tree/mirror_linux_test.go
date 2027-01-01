package tree_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/vontask/runtime/internal/tree"
)

func TestMirrorRefusesSpecialFiles(t *testing.T) {
	m := newMirrored(t)
	if err := syscall.Mkfifo(filepath.Join(m.source, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.run(false); !errors.Is(err, tree.ErrRefused) {
		t.Fatalf("error = %v", err)
	}
}

func TestMirrorMapsOwnerAndKeepsModes(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can change owners")
	}
	m := newMirrored(t)
	m.owner = "1000:1001"
	if err := os.Chmod(filepath.Join(m.source, "world"), 0o710); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("start.sh", filepath.Join(m.source, "link")); err != nil {
		t.Fatal(err)
	}
	for _, final := range []bool{false, true} {
		if _, err := m.run(final); err != nil {
			t.Fatal(err)
		}
	}
	for name, mode := range map[string]os.FileMode{"world": 0o710, "world/level.dat": 0o640, "start.sh": 0o750, "link": 0} {
		info, err := os.Lstat(filepath.Join(m.out, "files", name))
		if err != nil || tree.Owner(info) != "1000:1001" || mode != 0 && info.Mode().Perm() != mode {
			t.Errorf("%s = %v, %v", name, info, err)
		}
		if source, err := os.Lstat(filepath.Join(m.source, name)); err != nil || tree.Owner(source) != "0:0" {
			t.Errorf("the source's %s = %v, %v", name, source, err)
		}
	}
}
