//go:build unix

package tree_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/tree"
)

func TestUnpackKeepsOwnersAndRootAccess(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can change owners")
	}

	base := t.TempDir()
	live := filepath.Join(base, "live")
	write(t, filepath.Join(live, "world", "level.dat"), []byte("level"), 0o640)

	if err := os.Symlink("world", filepath.Join(live, "link")); err != nil {
		t.Fatal(err)
	}

	owners := map[string]int{"": 1000, "world": 1001, "world/level.dat": 1002, "link": 1003}

	for name, user := range owners {
		if err := os.Lchown(filepath.Join(live, name), user, user+1); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Chmod(live, 0o777); err != nil {
		t.Fatal(err)
	}

	roots := []tree.Root{{Prefix: "files", Directory: live}}
	first, final, out := filepath.Join(base, "first"), filepath.Join(base, "final"), filepath.Join(base, "out")
	header, err := tree.Spool(t.Context(), roots, first)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := tree.Unpack(t.Context(), first, out); err != nil {
		t.Fatal(err)
	}

	// Only the owner changes, so the second pass carries no content and must still apply it.
	owners["world/level.dat"] = 2000

	if err := os.Lchown(filepath.Join(live, "world", "level.dat"), 2000, 2001); err != nil {
		t.Fatal(err)
	}

	if header, err = tree.SpoolPass(t.Context(), roots, header.Entries, final); err != nil || header.ContentBytes != 0 {
		t.Fatalf("second pass = %+v, %v", header, err)
	}

	if _, err := tree.UnpackPass(t.Context(), final, out, true); err != nil {
		t.Fatal(err)
	}

	for name, user := range owners {
		info, err := os.Lstat(filepath.Join(out, "files", name))

		if err != nil {
			t.Fatal(err)
		}

		want, _ := os.Lstat(filepath.Join(live, name))

		if tree.Owner(info) != tree.Owner(want) || info.Mode() != want.Mode() {
			t.Errorf("%q belongs to %s with mode %v, want user %d", name, tree.Owner(info), info.Mode(), user)
		}
	}
}
