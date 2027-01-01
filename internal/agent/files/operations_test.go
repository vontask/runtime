package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

func copyFile(t *testing.T, tree *Tree, name, target string, replace bool) error {
	t.Helper()
	copied, err := tree.Copy(t.Context(), name, target, roomy, 0)
	if err != nil {
		return err
	}
	defer copied.Discard()
	return copied.Commit(replace)
}

func TestCopyCopiesFilesFoldersAndModes(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(map[string]bool{"managed.txt": true})})
	put(t, location, "notes.txt", "hello")
	put(t, location, "data/deep/file.txt", "content")
	put(t, location, "data/empty/keep", "")
	if err := tree.Create("data/hollow"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(location, "notes.txt"), 0o751); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyFile(t, tree, "notes.txt", "copy.txt", false); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "copy.txt") != "hello" {
		t.Error("the file content is wrong")
	}
	if info, err := os.Stat(filepath.Join(location, "copy.txt")); err != nil ||
		runtime.GOOS != "windows" && info.Mode().Perm() != 0o751 {
		t.Errorf("mode = %v, %v", info, err)
	}
	copied, err := tree.Copy(t.Context(), "data", "backup", roomy, 0)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Count() != 2 {
		t.Errorf("count = %d", copied.Count())
	}
	if err := copied.Commit(false); err != nil {
		t.Fatal(err)
	}
	copied.Discard()
	if get(t, location, "backup/deep/file.txt") != "content" {
		t.Error("the folder was not copied")
	}
	if info, err := os.Stat(filepath.Join(location, "backup/hollow")); err != nil || !info.IsDir() {
		t.Errorf("the empty folder is missing: %v", err)
	}
	leftovers(t, location)
}

func TestCopyChecksCollisionsAndSecrets(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(map[string]bool{"managed.txt": false, "secret.txt": true})})
	put(t, location, "notes.txt", "one")
	put(t, location, "other.txt", "two")
	put(t, location, "folder/item.txt", "item")
	put(t, location, "managed.txt", "configuration")
	put(t, location, "secret.txt", "hidden")
	want(t, CodeExists, copyFile(t, tree, "notes.txt", "other.txt", false))
	if get(t, location, "other.txt") != "two" {
		t.Error("a file was replaced without replace")
	}
	want(t, CodeExists, copyFile(t, tree, "notes.txt", "folder", true))
	want(t, CodeExists, copyFile(t, tree, "folder", "notes.txt", true))
	if err := os.Mkdir(filepath.Join(location, "newfolder"), 0o755); err != nil {
		t.Fatal(err)
	}
	want(t, CodeExists, copyFile(t, tree, "folder", "newfolder", true))
	want(t, CodeManaged, copyFile(t, tree, "managed.txt", "copy.txt", false))
	want(t, CodeManaged, copyFile(t, tree, "notes.txt", "managed.txt", true))
	want(t, CodeManaged, copyFile(t, tree, "secret.txt", "copy.txt", false))
	want(t, CodePath, copyFile(t, tree, "notes.txt", "notes.txt", false))
	want(t, CodePath, copyFile(t, tree, "folder", "folder/inner", false))
	want(t, CodePath, copyFile(t, tree, "folder", "folder", true))
	want(t, CodeMissing, copyFile(t, tree, "absent", "copy.txt", false))
	want(t, CodeMissing, copyFile(t, tree, "notes.txt", "absent/copy.txt", false))
	tree.options.Managed = true
	want(t, CodeSecret, copyFile(t, tree, "secret.txt", "copy.txt", false))
	if err := copyFile(t, tree, "managed.txt", "allowed.txt", false); err != nil {
		t.Errorf("managed copy: %v", err)
	}
	tree.options.Reveal = true
	if err := copyFile(t, tree, "secret.txt", "revealed.txt", false); err != nil {
		t.Errorf("secret copy with reveal: %v", err)
	}
	if get(t, location, "revealed.txt") != "hidden" {
		t.Error("the revealed copy is wrong")
	}
	if err := copyFile(t, tree, "notes.txt", "other.txt", true); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "other.txt") != "one" {
		t.Error("replace did not put the copy in place")
	}
	leftovers(t, location)
}

func TestCopyNeverFollowsLinksAndCleansUp(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, "file", "OUTSIDE")
	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "good.txt", "good")
	put(t, location, "folder/good.txt", "good")
	link(t, outside, filepath.Join(location, "folder", "away.txt"))
	err := copyFile(t, tree, "folder", "copy", false)
	if !isCode(err, CodeLink) && !isCode(err, CodeSpecial) {
		t.Errorf("err = %v, want %s or %s", err, CodeLink, CodeSpecial)
	}
	if _, err := os.Stat(filepath.Join(location, "copy")); err == nil {
		t.Error("a partial destination was kept")
	}
	err = copyFile(t, tree, "folder/away.txt", "escaped.txt", false)
	if !isCode(err, CodeLink) && !isCode(err, CodeSpecial) {
		t.Errorf("err = %v, want %s or %s", err, CodeLink, CodeSpecial)
	}
	if _, err := os.Stat(filepath.Join(location, "escaped.txt")); err == nil {
		t.Error("a link was copied")
	}
	if get(t, outside, "file") != "OUTSIDE" {
		t.Error("the link target changed")
	}
	if info, err := os.Stat(filepath.Join(location, "copy")); err == nil && !info.IsDir() {
		t.Error("unexpected copy")
	}
	leftovers(t, location)
}

func TestCopyRespectsBoundsAndCancellation(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "data/a", "1234")
	put(t, location, "data/b", "5678")
	_, err := tree.Copy(t.Context(), "data", "copy", roomy, 2)
	want(t, CodeSize, err)
	if _, err := os.Stat(filepath.Join(location, "copy")); err == nil {
		t.Error("the oversized copy was left")
	}
	_, err = tree.Copy(t.Context(), "data", "copy", 5, 0)
	want(t, CodeSize, err)
	if _, err := os.Stat(filepath.Join(location, "copy")); err == nil {
		t.Error("the copy over the byte limit was left")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = tree.Copy(canceled, "data", "copy", roomy, 0)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(location, "copy")); err == nil {
		t.Error("the cancelled copy was left")
	}
	copied, err := tree.Copy(t.Context(), "data", "copy", roomy, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := copied.Commit(false); err != nil {
		t.Fatal(err)
	}
	copied.Discard()
	// A file that changes after it was opened is refused by the helper that checks it.
	file, info, err := openFile(mustOpenRoot(t, location), "data/a")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	put(t, location, "data/a", "changed")
	want(t, CodeChanged, unchanged(mustOpenRoot(t, location), "data/a", info))
	// A file that was replaced by another one is noticed as well.
	put(t, location, "data/b", "other")
	file2, info2, err := openFile(mustOpenRoot(t, location), "data/b")
	if err != nil {
		t.Fatal(err)
	}
	defer file2.Close()
	if err := os.Remove(filepath.Join(location, "data/b")); err != nil {
		t.Fatal(err)
	}
	put(t, location, "data/b", "different")
	want(t, CodeChanged, unchanged(mustOpenRoot(t, location), "data/b", info2))
	leftovers(t, location)
}

func isCode(err error, code string) bool {
	var refusal *Refusal
	return errors.As(err, &refusal) && refusal.Code == code
}

func mustOpenRoot(t *testing.T, location string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func TestModeChangesPermissionBitsSafely(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(map[string]bool{
		"managed.txt": false, "folder/managed.txt": false, "secret.txt": true,
	})})
	put(t, location, "notes.txt", "hello")
	put(t, location, "folder/item", "x")
	put(t, location, "folder/managed.txt", "y")
	if err := os.Mkdir(filepath.Join(location, "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, location, "managed.txt", "managed")
	put(t, location, "secret.txt", "hidden")
	if err := os.Mkdir(filepath.Join(location, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(location, "target"), filepath.Join(location, "linked"))
	if runtime.GOOS == "windows" {
		if err := tree.SetMode("notes.txt", 0o444); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.Join(location, "notes.txt")); err != nil || info.Mode().Perm()&0o200 != 0 {
			t.Errorf("read-only was not applied: %v %v", info, err)
		}
		if err := tree.SetMode("notes.txt", 0o644); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := tree.SetMode("notes.txt", 0o600); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.Join(location, "notes.txt")); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, %v", info, err)
		}
		if err := tree.SetMode("plain", 0o750); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(filepath.Join(location, "plain")); err != nil || info.Mode().Perm() != 0o750 {
			t.Errorf("folder mode = %v, %v", info, err)
		}
	}
	want(t, CodeManaged, tree.SetMode("managed.txt", 0o600))
	want(t, CodeManaged, tree.SetMode("folder", 0o700))
	want(t, CodeManaged, tree.SetMode("secret.txt", 0o600))
	linked := tree.SetMode("linked", 0o700)
	if !isCode(linked, CodeLink) && !isCode(linked, CodeSpecial) {
		t.Errorf("linked mode: %v", linked)
	}
	want(t, CodePath, tree.SetMode(".", 0o700))
	want(t, CodeMode, tree.SetMode("notes.txt", 0o1000))
	want(t, CodeMode, tree.SetMode("notes.txt", -1))
	want(t, CodeMissing, tree.SetMode("absent", 0o600))
	tree.options.Managed = true
	want(t, CodeSecret, tree.SetMode("secret.txt", 0o600))
	if err := tree.SetMode("managed.txt", 0o640); err != nil {
		t.Errorf("managed mode: %v", err)
	}
	tree.options.Reveal = true
	if err := tree.SetMode("secret.txt", 0o600); err != nil {
		t.Errorf("secret mode with reveal: %v", err)
	}
}

func TestSearchFiltersAndBounds(t *testing.T) {
	tree, location := open(t, Options{
		Claims:  owning(map[string]bool{"config/app.yml": true, "secret.txt": true}),
		Drifted: []string{"config/app.yml"},
	})
	put(t, location, "notes.txt", "Order more lamp oil.\nAsk Jonas about the market feed.\n")
	put(t, location, "logs/today.log", "WARN lamp failed\nlamps are bright\nLAMP line three\nlamp line four\n")
	put(t, location, "config/app.yml", "lamp: secret\n")
	put(t, location, "secret.txt", "lamp secret\n")
	put(t, location, "image.bin", strings.Repeat("1234", 1000))
	if err := os.Mkdir(filepath.Join(location, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	found, err := tree.Search(t.Context(), "", protocol.FileFilter{Name: "LAMP"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 0 {
		t.Errorf("names matched content: %+v", found.Matches)
	}

	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Content: "lamp"})
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, len(found.Matches))

	for index, match := range found.Matches {
		paths[index] = match.Path

		if match.Path == "logs/today.log" {
			if len(match.Lines) != 3 || match.Lines[0].Text != "WARN lamp failed" ||
				match.Lines[2].Text != "LAMP line three" || match.Lines[2].Number != 3 {
				t.Errorf("lines = %+v", match.Lines)
			}
		}
	}

	wantPaths := []string{"logs/today.log", "notes.txt"}
	if !slices.Equal(paths, wantPaths) {
		t.Errorf("paths = %q, want %q", paths, wantPaths)
	}

	if found.Report.Skips.Total() != 2 {
		t.Errorf("skipped = %d", found.Report.Skips.Total())
	}

	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Name: "secret", Content: "lamp"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 0 || found.Report.Skips.Total() != 1 {
		t.Errorf("secret content search: %+v", found)
	}

	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Rendered: boolPointer(true)})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 3 {
		t.Errorf("rendered search: %+v", found.Matches)
	}

	tree.options.Reveal = true
	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Content: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 2 {
		t.Errorf("revealed search: %+v", found.Matches)
	}

	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Kind: "folder"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 3 {
		t.Errorf("folders: %+v", found.Matches)
	}

	found, err = tree.Search(t.Context(), "", protocol.FileFilter{MinSize: int64Pointer(1), MaxSize: int64Pointer(100), Kind: "file"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 4 {
		t.Errorf("size filter: %+v", found.Matches)
	}

	found, err = tree.Search(t.Context(), "logs", protocol.FileFilter{Name: "today"})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 1 || found.Matches[0].Path != "today.log" {
		t.Errorf("rooted search: %+v", found.Matches)
	}

	now := time.Now().Add(time.Hour)
	found, err = tree.Search(t.Context(), "", protocol.FileFilter{ModifiedAfter: &now})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 0 {
		t.Errorf("modified filter: %+v", found.Matches)
	}

	begin := time.Now().Add(-time.Hour)
	found, err = tree.Search(t.Context(), "", protocol.FileFilter{ModifiedBefore: &begin})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 0 {
		t.Errorf("modified filter: %+v", found.Matches)
	}

	managed := true
	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Managed: &managed})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 3 {
		t.Errorf("managed filter: %+v", found.Matches)
	}

	drifted := true
	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Drifted: &drifted})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 2 {
		t.Errorf("drifted filter: %+v", found.Matches)
	}

	found, err = tree.Search(t.Context(), "", protocol.FileFilter{Name: "l", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Matches) != 1 || !slices.Equal(found.Report.LimitedBy, []string{"results"}) {
		t.Errorf("limited search: %+v", found)
	}

	want(t, CodeFilter, errFrom(tree.Search(t.Context(), "", protocol.FileFilter{})))
	want(t, CodeFilter, errFrom(tree.Search(t.Context(), "", protocol.FileFilter{Kind: "other"})))
	want(t, CodeFilter, errFrom(tree.Search(t.Context(), "", protocol.FileFilter{MinSize: int64Pointer(-1)})))
	want(t, CodeFilter, errFrom(tree.Search(t.Context(), "", protocol.FileFilter{MinSize: int64Pointer(2), MaxSize: int64Pointer(1)})))
	want(t, CodeMissing, errFrom(tree.Search(t.Context(), "absent", protocol.FileFilter{Name: "x"})))
	want(t, CodePath, errFrom(tree.Search(t.Context(), "../outside", protocol.FileFilter{Name: "x"})))

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = tree.Search(canceled, "", protocol.FileFilter{Name: "x"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled search: %v", err)
	}
}

func errFrom(result SearchResult, err error) error {
	_ = result
	return err
}

func boolPointer(value bool) *bool {
	return &value
}

func int64Pointer(value int64) *int64 {
	return &value
}
