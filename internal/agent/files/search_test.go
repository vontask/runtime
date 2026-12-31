package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/discovery"
)

func everything(bounds Bounds) *Search {
	return &Search{Bounds: bounds, Enter: func(string) bool { return true }}
}

var spacious = Bounds{Entries: 10_000, Folders: 1_000, Depth: 32, Time: time.Minute}

func walk(t *testing.T, tree *Tree, search *Search) ([]string, string) {
	t.Helper()
	var names []string
	limit, err := tree.Walk(t.Context(), search, func(found Found) error {
		names = append(names, found.Path)

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return names, limit
}

func TestWalkVisitsTheTopFirst(t *testing.T) {
	tree, location := open(t, Options{})
	for _, name := range []string{
		"z.txt", "a/b/c.txt", "a/x.txt", ".runtime/state.json", "world/level.dat", "world/region/r.mca", "skip/s.txt",
	} {
		put(t, location, name, name)
	}
	search := everything(spacious)
	search.Enter = func(folder string) bool { return folder != "skip" }
	var worlds, contents []string
	limit, err := tree.Walk(t.Context(), search, func(found Found) error {
		if found.World {
			worlds = append(worlds, found.Path)

			return nil
		}
		file, _, err := found.Open()
		if err != nil {
			return err
		}
		defer file.Close()
		content, err := io.ReadAll(file)
		contents = append(contents, string(content))

		return err
	})
	if err != nil || limit != "" || !slices.Equal(worlds, []string{"world"}) ||
		!slices.Equal(contents, []string{"z.txt", "a/x.txt", "a/b/c.txt"}) {
		t.Fatalf("%v %v limit %q: %v", worlds, contents, limit, err)
	}
}

func TestWalkNeverFollowsLinks(t *testing.T) {
	tree, location := open(t, Options{})
	outside := t.TempDir()
	put(t, outside, "secret.txt", "outside")
	put(t, location, "a.txt", "a")
	if err := os.Symlink(outside, filepath.Join(location, "folder")); err != nil {
		t.Skip("links need a privilege here:", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(location, "file.txt")); err != nil {
		t.Fatal(err)
	}
	if names, limit := walk(t, tree, everything(spacious)); !slices.Equal(names, []string{"a.txt"}) || limit != "" {
		t.Fatalf("%v %q", names, limit)
	}
}

func TestWalkNamesItsLimit(t *testing.T) {
	tree, location := open(t, Options{})
	for index := range 5 {
		put(t, location, "f"+strconv.Itoa(index)+"/deep/er/a.txt", "a")
		put(t, location, "t"+strconv.Itoa(index), "a")
	}
	for expected, change := range map[string]func(*Bounds){
		discovery.LimitFiles:   func(bounds *Bounds) { bounds.Entries = 12 },
		discovery.LimitFolders: func(bounds *Bounds) { bounds.Folders = 3 },
		discovery.LimitDepth:   func(bounds *Bounds) { bounds.Depth = 2 },
		discovery.LimitTime:    func(bounds *Bounds) { bounds.Time = -1 },
	} {
		bounds := spacious
		change(&bounds)
		names, limit := walk(t, tree, everything(bounds))
		if limit != expected || len(names) == 10 {
			t.Errorf("%d files with limit %q instead of %q", len(names), limit, expected)
		}
	}
	if names, limit := walk(t, tree, everything(spacious)); len(names) != 10 || limit != "" {
		t.Errorf("%d files, limit %q", len(names), limit)
	}
}

func TestWalkContinuesPastAClosedFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions do not stop this user")
	}
	tree, location := open(t, Options{})
	put(t, location, "closed/a.txt", "a")
	put(t, location, "open/b.txt", "b")
	if err := os.Chmod(filepath.Join(location, "closed"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(location, "closed"), 0o755) })
	if names, limit := walk(t, tree, everything(spacious)); !slices.Equal(names, []string{"open/b.txt"}) ||
		limit != discovery.LimitUnreadable {
		t.Fatalf("%v %q", names, limit)
	}
}

func TestWalkYieldsAndEnds(t *testing.T) {
	tree, location := open(t, Options{})
	put(t, location, "a.txt", "a")
	put(t, location, "b.txt", "b")
	engaged := errors.New("engaged")
	search := everything(spacious)
	search.Yield = func() error { return engaged }
	_, err := tree.Walk(t.Context(), search, func(Found) error {
		time.Sleep(2 * stint)

		return nil
	})
	if !errors.Is(err, engaged) {
		t.Errorf("err = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tree.Walk(ctx, everything(spacious), func(Found) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}
