package files

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/release"
)

const roomy = 1 << 30

func open(t *testing.T, options Options) (*Tree, string) {
	t.Helper()
	location := t.TempDir()
	tree, err := Open(location, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tree.Close() })
	return tree, location
}

func owning(paths map[string]bool) func() (map[string]bool, error) {
	return func() (map[string]bool, error) { return paths, nil }
}

func put(t *testing.T, location string, name string, content string) {
	t.Helper()
	target := filepath.Join(location, filepath.FromSlash(name))
	if err := errors.Join(os.MkdirAll(filepath.Dir(target), 0o755), os.WriteFile(target, []byte(content), 0o644)); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, location string, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(location, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func want(t *testing.T, code string, err error) {
	t.Helper()
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Errorf("err = %v, want %s", err, code)
	}
}

func write(tree *Tree, name string, content string, replace bool, expected *string) error {
	staged, err := tree.Stage(context.Background(), name, strings.NewReader(content), roomy, "")
	if err != nil {
		return err
	}
	defer staged.Discard()
	return staged.Commit(replace, expected)
}

func leftovers(t *testing.T, location string) {
	t.Helper()
	_ = filepath.WalkDir(location, func(name string, entry os.DirEntry, _ error) error {
		if strings.HasPrefix(entry.Name(), reserved) {
			t.Errorf("%s was left behind", name)
		}
		return nil
	})
}

func TestListMarksWhatRuntimeOwns(t *testing.T) {
	tree, location := open(t, Options{
		Claims:  owning(map[string]bool{"config/app.yml": true, "server.jar": false}),
		Drifted: []string{"config/app.yml"},
	})
	put(t, location, "config/app.yml", "password")
	put(t, location, "server.jar", "jar")
	put(t, location, "world/level.dat", "world")
	put(t, location, reserved+"session-x.tmp", "half")
	entries, truncated, err := tree.List("")
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	var seen []string
	for _, entry := range entries {
		text := entry.Name + " " + entry.Kind
		if entry.Managed {
			text += " managed"
		}
		if entry.Rendered {
			text += " secret"
		}
		if entry.Drifted {
			text += " drifted"
		}
		seen = append(seen, text)
	}
	if !slices.Equal(seen, []string{"config folder managed secret drifted", "world folder", "server.jar file managed"}) {
		t.Errorf("entries = %q", seen)
	}
	_, _, err = tree.List("missing")
	want(t, CodeMissing, err)
	_, _, err = tree.List("server.jar")
	want(t, CodeKind, err)
	for _, name := range []string{"..", "../x", "/etc", "a//../../b"} {
		if _, _, err := tree.List(name); err == nil {
			t.Errorf("%q was listed", name)
		}
	}
}

func TestProtectedPathsCoverLinksAndArchives(t *testing.T) {
	tree, location := open(t, Options{Protected: []protection.Rule{{Path: "data/private"}}, Managed: true, Reveal: true})

	put(t, location, "data/private/key", "canary")
	put(t, location, "data/public", "safe")

	entries, _, err := tree.List("data")

	if err != nil || len(entries) != 1 || entries[0].Name != "public" {
		t.Fatal("listing disclosed a protected name", err)
	}

	_, _, err = tree.Read("data/private/key", 0)

	want(t, CodeProtected, err)
	want(t, CodeProtected, tree.Move("data", "elsewhere", false))
	want(t, CodeProtected, write(tree, "data/private/key", "replacement", true, nil))

	if err := os.Link(filepath.Join(location, "data/private/key"), filepath.Join(location, "alias")); err != nil {
		t.Fatal(err)
	}

	_, err = tree.Original("alias")

	want(t, CodeProtected, err)

	for _, name := range []string{"data", "alias"} {
		_, _, err := tree.Compress(t.Context(), []string{name}, "out.zip", roomy)

		want(t, CodeProtected, err)
	}

	if err := os.Symlink(filepath.Join(location, "data/private"), filepath.Join(location, "link")); err == nil {
		if _, _, err := tree.Read("link/key", 0); err == nil {
			t.Fatal("followed a symbolic link to a protected folder")
		}
	}
}

func TestReadProtectsSecretsAndSizes(t *testing.T) {
	claims := owning(map[string]bool{"app.yml": true})
	tree, location := open(t, Options{Claims: claims})
	put(t, location, "app.yml", "password")
	put(t, location, "notes.txt", "hello")
	_, _, err := tree.Read("app.yml", 0)
	want(t, CodeSecret, err)
	_, _, err = tree.Read("notes.txt", 4)
	want(t, CodeSize, err)
	_, _, err = tree.Read(".", 4)
	if err == nil {
		t.Error("a folder was read")
	}
	file, entry, err := tree.Read("notes.txt", 5)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(file)
	_ = file.Close()
	if string(content) != "hello" || entry.Size != 5 {
		t.Errorf("content = %q, entry = %+v", content, entry)
	}
	if err := os.Link(filepath.Join(location, "app.yml"), filepath.Join(location, "copy.yml")); err == nil {
		_, _, err = tree.Read("copy.yml", 0)
		want(t, CodeSecret, err)
		// Windows also recognises the link as an owned file.
		tree.options.Managed = true
		want(t, CodeSecret, tree.Move("copy.yml", "other.yml", false))
	}
	tree.options.Reveal = true
	if file, _, err = tree.Read("app.yml", 0); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
}

func TestWriteReplacesOnlyWhatWasMeant(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(map[string]bool{"app.yml": false, "plugins/a.jar": false})})
	put(t, location, "app.yml", "managed")
	put(t, location, "notes.txt", "one")
	want(t, CodeManaged, write(tree, "app.yml", "changed", true, nil))
	want(t, CodeManaged, write(tree, "plugins", "a file in the way", true, nil))
	want(t, CodeExists, write(tree, "notes.txt", "two", false, nil))
	stale := release.HashContent([]byte("zero"))
	want(t, CodeChanged, write(tree, "notes.txt", "two", true, &stale))
	fresh := release.HashContent([]byte("one"))
	if err := write(tree, "notes.txt", "two", true, &fresh); err != nil {
		t.Fatal(err)
	}
	want(t, CodeMissing, write(tree, "absent/notes.txt", "two", true, nil))
	for _, name := range []string{"../out", ".runtime/x", "a/" + reserved + "x", "", "a:b", "."} {
		if err := write(tree, name, "x", true, nil); err == nil {
			t.Errorf("%q was written", name)
		}
	}
	_, err := tree.Stage(t.Context(), "big", strings.NewReader("12345"), 4, "")
	want(t, CodeSize, err)
	_, err = tree.Stage(t.Context(), "wrong", strings.NewReader("12345"), roomy, fresh)
	want(t, CodeChanged, err)
	tree.options.Managed = true
	if err := write(tree, "app.yml", "changed", true, nil); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "app.yml") != "changed" || get(t, location, "notes.txt") != "two" {
		t.Error("the content is wrong")
	}
	leftovers(t, location)
}

func TestOwnershipIsCheckedAgainAtTheEnd(t *testing.T) {
	owned := map[string]bool{}
	tree, location := open(t, Options{Claims: func() (map[string]bool, error) { return owned, nil }})
	staged, err := tree.Stage(t.Context(), "app.yml", strings.NewReader("mine"), roomy, "")
	if err != nil {
		t.Fatal(err)
	}
	// A deployment takes the path over while the content is still arriving.
	put(t, location, "app.yml", "release")
	owned = map[string]bool{"app.yml": false}
	want(t, CodeManaged, staged.Commit(true, nil))
	staged.Discard()
	if get(t, location, "app.yml") != "release" {
		t.Error("the release's file was replaced")
	}
	leftovers(t, location)
}

func TestMoveAndDelete(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(map[string]bool{"config/app.yml": true})})
	put(t, location, "config/app.yml", "managed")
	put(t, location, "world/level.dat", "world")
	put(t, location, "other/file", "other")
	want(t, CodeManaged, tree.Move("config", "config2", false))
	want(t, CodeManaged, tree.Move("world", "config", true))
	want(t, CodePath, tree.Move("world", "world/inner", false))
	want(t, CodeExists, tree.Move("world", "other", true))
	want(t, CodeExists, tree.Move("world/level.dat", "other/file", false))
	if err := tree.Create("backup/old"); err != nil {
		t.Fatal(err)
	}
	want(t, CodeManaged, tree.Create("config/app.yml/below"))
	if err := tree.Move("world", "backup/old/world", false); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "backup/old/world/level.dat") != "world" {
		t.Error("the folder did not move")
	}
	remove := func(names ...string) (int, error) {
		count, erase, err := tree.Delete(names)
		if failure := erase(); failure != nil {
			t.Fatal(failure)
		}
		return count, err
	}
	_, err := remove("config")
	want(t, CodeManaged, err)
	_, err = remove(".")
	want(t, CodePath, err)
	count, err := remove("backup", "missing", "other")
	want(t, CodeMissing, err)
	if count != 1 || get(t, location, "other/file") != "other" {
		t.Errorf("count = %d", count)
	}
	tree.options.Managed = true
	want(t, CodeSecret, tree.Move("config", "config2", false))
	if count, err := remove("config", "other"); err != nil || count != 2 {
		t.Error(count, err)
	}
	leftovers(t, location)
}

func TestArchivesReturnWhatTheyHold(t *testing.T) {
	for _, name := range []string{"backup.zip", "backup.tar.gz"} {
		t.Run(name, func(t *testing.T) {
			tree, location := open(t, Options{Claims: owning(map[string]bool{"data/secret.yml": true})})
			put(t, location, "data/secret.yml", "password")
			put(t, location, "data/deep/file.txt", strings.Repeat("content", 1000))
			if err := tree.Create("data/empty"); err != nil {
				t.Fatal(err)
			}
			staged, skipped, err := tree.Compress(t.Context(), []string{"data"}, name, roomy)
			if err != nil {
				t.Fatal(err)
			}
			if err := staged.Commit(false, nil); err != nil {
				t.Fatal(err)
			}
			staged.Discard()
			if skipped != 1 {
				t.Errorf("%d entries were left out", skipped)
			}
			extract := func(replace bool) (int, error) {
				extraction, err := tree.Extract(t.Context(), name, "restored", roomy)
				if err != nil {
					return 0, err
				}
				defer extraction.Discard()
				return extraction.Commit(replace)
			}
			if count, err := extract(false); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			_, err = extract(false)
			want(t, CodeExists, err)
			if _, err := extract(true); err != nil {
				t.Fatal(err)
			}
			if get(t, location, "restored/data/deep/file.txt") != strings.Repeat("content", 1000) {
				t.Error("the content changed")
			}
			if info, err := os.Stat(filepath.Join(location, "restored/data/empty")); err != nil || !info.IsDir() {
				t.Error("the empty folder is missing")
			}
			if _, err := os.Stat(filepath.Join(location, "restored/data/secret.yml")); err == nil {
				t.Error("the archive holds a secret")
			}
			leftovers(t, location)
		})
	}
}

func zipped(t *testing.T, build func(*zip.Writer)) string {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	build(writer)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func TestHostileArchivesAreRefusedWhole(t *testing.T) {
	single := func(name string, mode os.FileMode) string {
		return zipped(t, func(writer *zip.Writer) {
			good, _ := writer.Create("good.txt")
			_, _ = good.Write([]byte("good"))
			header := &zip.FileHeader{Name: name}
			header.SetMode(mode)
			item, _ := writer.CreateHeader(header)
			_, _ = item.Write([]byte("/etc/passwd"))
		})
	}
	var hard bytes.Buffer
	compressor := gzip.NewWriter(&hard)
	archive := tar.NewWriter(compressor)
	_ = archive.WriteHeader(&tar.Header{Name: "passwd", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"})
	_ = errors.Join(archive.Close(), compressor.Close())
	bomb := zipped(t, func(writer *zip.Writer) {
		item, _ := writer.Create("zeros")
		_, _ = io.CopyN(item, zeros{}, 64<<20)
	})
	index := zipped(t, func(writer *zip.Writer) {
		for number := range 40_000 {
			_, _ = writer.CreateHeader(&zip.FileHeader{Name: "d" + strings.Repeat("x", 900) + string(rune('a'+number%26)) + strings.Repeat("y", number%50)})
		}
	})
	for name, test := range map[string]struct{ content, code string }{
		"parent":    {single("../outside.txt", 0o644), CodeArchive},
		"absolute":  {single("/etc/cron.d/x", 0o644), CodeArchive},
		"backslash": {single(`..\outside.txt`, 0o644), CodeArchive},
		"link":      {single("passwd", os.ModeSymlink|0o777), CodeArchive},
		"device":    {single("disk", os.ModeDevice|0o600), CodeArchive},
		"reserved":  {single(reserved+"x", 0o644), CodeArchive},
		"repeated":  {single("good.txt", 0o644), CodeArchive},
		"below":     {single("good.txt/below", 0o644), CodeArchive},
		"hard link": {hard.String(), CodeArchive},
		"bomb":      {bomb, CodeSize},
		"index":     {index, CodeArchive},
		"text":      {"hello", CodeArchive},
		"truncated": {single("fine", 0o644)[:60], CodeArchive},
		"managed":   {single("app.yml", 0o644), CodeManaged},
	} {
		t.Run(name, func(t *testing.T) {
			tree, location := open(t, Options{Claims: owning(map[string]bool{"out/app.yml": false})})
			put(t, location, "upload", test.content)
			extraction, err := tree.Extract(t.Context(), "upload", "out", 8<<20)
			if err == nil {
				_, err = extraction.Commit(true)
				extraction.Discard()
			}
			want(t, test.code, err)
			if _, err := os.Stat(filepath.Join(location, "out", "good.txt")); err == nil {
				t.Error("part of the archive was put in place")
			}
			if entries, _ := os.ReadDir(filepath.Dir(location)); len(entries) != 1 {
				t.Errorf("something was written outside: %v", entries)
			}
			leftovers(t, location)
		})
	}
}

type zeros struct{}

func (zeros) Read(target []byte) (int, error) {
	clear(target)
	return len(target), nil
}

func TestSweepDeletesOnlyUnfinishedFiles(t *testing.T) {
	_, location := open(t, Options{})
	put(t, location, "a/"+reserved+"session-x.tmp/file", "half")
	put(t, location, "a/keep", "keep")
	if err := Sweep(location, "a/"+reserved+"session-x.tmp"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a/keep", "../" + reserved + "session-x.tmp", "a"} {
		if Sweep(location, name) == nil {
			t.Errorf("%q was accepted", name)
		}
	}
	if get(t, location, "a/keep") != "keep" {
		t.Error("another file was deleted")
	}
	leftovers(t, location)
}

func TestArchivesFollowTheOperatorsLimit(t *testing.T) {
	for _, name := range []string{"backup.zip", "backup.tgz"} {
		wide, location := open(t, Options{})
		narrow, err := Open(location, Options{Entries: 3})
		if err != nil {
			t.Fatal(err)
		}
		defer narrow.Close()
		for _, file := range []string{"data/1", "data/2", "data/3"} {
			put(t, location, file, "x")
		}
		_, _, err = narrow.Compress(t.Context(), []string{"data"}, name, roomy)
		want(t, CodeArchive, err)
		staged, _, err := wide.Compress(t.Context(), []string{"data"}, name, roomy)
		if err != nil {
			t.Fatal(err)
		}
		if err := staged.Commit(false, nil); err != nil {
			t.Fatal(err)
		}
		staged.Discard()
		_, err = narrow.Extract(t.Context(), name, "out", roomy)
		want(t, CodeArchive, err)
		_, err = wide.Extract(t.Context(), name, "out", 2)
		want(t, CodeSize, err)
		leftovers(t, location)
	}
}

func TestPartialContentWaitsForItsTransfer(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(map[string]bool{"owned.txt": false})})
	put(t, location, "a/old", "old")
	if _, err := tree.Partial("a/new", "id", 6, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
	_, err := tree.Partial("owned.txt", "id", 6, false)
	want(t, CodeManaged, err)
	partial, err := tree.Partial("a/new", "id", 6, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := partial.WriteAt([]byte("def"), 3); err != nil {
		t.Fatal(err)
	}
	if err := partial.Close(); err != nil {
		t.Fatal(err)
	}
	if entries, _, err := tree.List("a"); err != nil || len(entries) != 1 {
		t.Fatalf("listed %v, %v", entries, err)
	}
	// Content of another size cannot belong to the same parts.
	if _, err := tree.Partial("a/new", "id", 7, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
	partial, err = tree.Partial("a/new", "id", 6, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := partial.WriteAt([]byte("abc"), 0); err != nil {
		t.Fatal(err)
	}
	if err := partial.Commit(false, nil); err != nil {
		t.Fatal(err)
	}
	if err := partial.Close(); err != nil {
		t.Fatal(err)
	}
	if get(t, location, "a/new") != "abcdef" {
		t.Error("the content changed")
	}
	left, err := tree.Partial("a/old", "gone", 6, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(left.Close(), Sweep(location, "a/"+PartialName("gone"))); err != nil {
		t.Fatal(err)
	}
	leftovers(t, location)
	original, err := tree.Original("a/old")
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	if err := original.Check(); err != nil {
		t.Fatal(err)
	}
	put(t, location, "a/old", "longer")
	want(t, CodeChanged, original.Check())
}
