//go:build unix

package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/tree"
)

func TestRestoredEntriesKeepTheirAccess(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can change owners")
	}

	base := t.TempDir()
	live, staging := filepath.Join(base, "live"), filepath.Join(base, "staging")

	for _, name := range []string{"live", "staging/world", "staging/plugins"} {
		if err := os.MkdirAll(filepath.Join(base, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{"live/managed", "staging/managed", "staging/world/level.dat", "staging/plugins/a.jar"} {
		if err := os.WriteFile(filepath.Join(base, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for name, user := range map[string]int{"": 1000, "managed": 1005} {
		if err := os.Chown(filepath.Join(live, name), user, user); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Chmod(live, 0o777); err != nil {
		t.Fatal(err)
	}

	original := map[string]standing{
		"world": {mode: 0o750, owner: "1001:1002"}, "world/level.dat": {mode: 0o664, owner: "1001:1002"},
		"plugins/a.jar": {mode: 0o644},
	}

	if err := settleAccess(staging, live, original); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]standing{
		"":                {mode: 0o777, owner: "1000:1000"},
		"world":           {mode: 0o750, owner: "1001:1002"},
		"world/level.dat": {mode: 0o664, owner: "1001:1002"},
		// An archive of another program lists no owners and may leave out folders.
		"plugins":       {mode: 0o777, owner: "1000:1000"},
		"plugins/a.jar": {mode: 0o644, owner: "1000:1000"},
		"managed":       {mode: 0o600, owner: "1005:1005"},
	} {
		info, err := os.Lstat(filepath.Join(staging, name))

		if err != nil {
			t.Fatal(err)
		}

		if got := (standing{mode: info.Mode().Perm(), owner: tree.Owner(info)}); got != want {
			t.Errorf("%q has %+v, want %+v", name, got, want)
		}
	}
}
