package files

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWithdrawnItemsAreErasedOrPutBack(t *testing.T) {
	var items []Withdrawn
	meter := &Meter{}
	tree, location := open(t, Options{
		Claims: owning(map[string]bool{"managed/file.txt": false}), Meter: meter,
		Aside: func(item Withdrawn) error {
			items = append(items, item)
			return nil
		},
	})
	put(t, location, "one/deep/a.txt", "12345")
	put(t, location, "one/b.txt", "678")
	put(t, location, "two.txt", "two")
	put(t, location, "managed/file.txt", "configuration")

	// Nothing moves when one of the items must stay.
	want(t, CodeManaged, tree.Withdraw([]string{"one", "managed"}))
	want(t, CodeMissing, tree.Withdraw([]string{"absent"}))
	if len(items) != 0 || get(t, location, "one/b.txt") != "678" {
		t.Fatalf("announced: %v", items)
	}

	if err := tree.Withdraw([]string{"one", "two.txt"}); err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if _, err := os.Lstat(filepath.Join(location, item.Path)); err == nil {
			t.Errorf("%s is still in place", item.Path)
		}
		if remains, err := tree.Remains(item.Temporary); err != nil || !remains {
			t.Errorf("%s is gone: %v", item.Path, err)
		}
	}

	tree.SurveyWithdrawn(t.Context(), items[:1])
	if _, total := meter.Read(); total == nil || *total != (Total{Items: 4, Bytes: 8}) {
		t.Errorf("total: %+v", total)
	}
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if err := tree.Erase(stopped, items[0]); err == nil {
		t.Error("erasing went on after it was stopped")
	}
	for range 2 {
		if err := tree.Erase(t.Context(), items[0]); err != nil {
			t.Fatal(err)
		}
	}
	if done, _ := meter.Read(); done != (Total{Items: 4, Bytes: 8}) {
		t.Errorf("done: %+v", done)
	}
	if place, err := tree.Restore(items[0]); err != nil || place != "" {
		t.Errorf("an erased item was put back at %q, %v", place, err)
	}

	// Something else has the name by now, and keeps it.
	put(t, location, "two.txt", "newer")
	if place, err := tree.Restore(items[1]); err != nil || place != "two.txt.restored-1" {
		t.Errorf("put back at %q, %v", place, err)
	}
	if get(t, location, "two.txt") != "newer" || get(t, location, "two.txt.restored-1") != "two" {
		t.Error("the contents are wrong")
	}

	// No other path can be erased or moved, whatever a record says.
	for _, name := range []string{"two.txt", "../outside", "managed/file.txt"} {
		if err := tree.Erase(t.Context(), Withdrawn{Path: "x", Temporary: name}); err == nil {
			t.Errorf("%s was erased", name)
		}
		if _, err := tree.Restore(Withdrawn{Path: "x", Temporary: name}); err == nil {
			t.Errorf("%s was moved", name)
		}
	}
	leftovers(t, location)
}

func TestErasingNeverFollowsLinks(t *testing.T) {
	var items []Withdrawn
	tree, location := open(t, Options{
		Claims: owning(nil), Aside: func(item Withdrawn) error {
			items = append(items, item)
			return nil
		},
	})
	outside := t.TempDir()
	put(t, outside, "keep.txt", "keep")
	put(t, location, "folder/a.txt", "a")
	if err := os.Symlink(outside, filepath.Join(location, "folder", "link")); err != nil {
		t.Skip("links need a privilege here")
	}
	if err := tree.Withdraw([]string{"folder"}); err != nil {
		t.Fatal(err)
	}
	if err := tree.Erase(t.Context(), items[0]); err != nil {
		t.Fatal(err)
	}
	if get(t, outside, "keep.txt") != "keep" {
		t.Error("the link was followed")
	}
	leftovers(t, location)
}
