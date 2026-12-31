//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDataDirectoryIsPrivate(t *testing.T) {
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := protect(directory); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "identity.json")
	if err := writeRecord(path, credentials{}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{directory: 0o700, path: 0o600} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
}
