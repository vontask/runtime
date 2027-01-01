package tree_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/tree"
)

func write(t *testing.T, name string, content []byte, mode os.FileMode) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(name, content, mode); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}

func sample(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	files := filepath.Join(base, "live")
	volumes := filepath.Join(base, "volumes")
	write(t, filepath.Join(files, "world", "level.dat"), bytes.Repeat([]byte("level"), 400), 0o640)
	write(t, filepath.Join(files, "server.properties"), []byte("motd=hello\n"), 0o600)
	write(t, filepath.Join(volumes, "data", "database.db"), []byte("rows\n"), 0o664)
	when := time.Unix(1700000000, 123000000)
	if err := os.Chtimes(filepath.Join(files, "server.properties"), when, when); err != nil {
		t.Fatal(err)
	}
	// Directory timestamps can update lazily after creating entries; fix them for a deterministic repeated spool.
	if err := os.Chtimes(filepath.Join(files, "world"), when, when); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("server.properties", filepath.Join(files, "link")); err != nil {
			t.Fatal(err)
		}
	}
	return base, filepath.Join(base, "spool")
}

func TestSpoolAndUnpackPreserveContentModesTimesAndLinks(t *testing.T) {
	ctx := context.Background()
	base, spool := sample(t)
	roots := []tree.Root{
		{Prefix: "files", Directory: filepath.Join(base, "live")},
		{Prefix: "volumes/data", Directory: filepath.Join(base, "volumes", "data")},
	}
	header, err := tree.Spool(ctx, roots, spool)
	if err != nil {
		t.Fatal(err)
	}
	if len(header.Entries) < 4 || header.ListDigest == "" || header.ContentBytes <= 0 {
		t.Fatalf("unexpected manifest %+v", header)
	}
	again, err := tree.ReadHeader(spool)
	if err != nil {
		t.Fatal(err)
	}
	if again.ListDigest != header.ListDigest {
		t.Fatal("the manifest changed on reading")
	}
	// A second spool of the same unchanged tree is byte for byte the same.
	second := spool + "2"
	if _, err := tree.Spool(ctx, roots, second); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(spool)
	repeated, _ := os.ReadFile(second)
	if !bytes.Equal(first, repeated) {
		t.Fatal("two spools of one tree differ")
	}
	out := filepath.Join(t.TempDir(), "incoming")
	if _, err := tree.Unpack(ctx, spool, out); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(out, "files", "world", "level.dat"))
	if err != nil || len(content) != 2000 || content[0] != 'l' {
		t.Fatalf("file content: %v, %d bytes", err, len(content))
	}
	info, err := os.Stat(filepath.Join(out, "files", "server.properties"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode is %v", info.Mode().Perm())
	}
	if info.ModTime().Unix() != 1700000000 {
		t.Fatalf("time is %v", info.ModTime())
	}
	if runtime.GOOS != "windows" {
		link, err := os.Readlink(filepath.Join(out, "files", "link"))
		if err != nil || link != "server.properties" {
			t.Fatalf("link is %q, %v", link, err)
		}
	}
	volume, err := os.ReadFile(filepath.Join(out, "volumes", "data", "database.db"))
	if err != nil || string(volume) != "rows\n" {
		t.Fatalf("volume content: %q, %v", volume, err)
	}
}

func TestIncrementalPassCarriesOnlyChangedFilesAndRemovesDeletedOnes(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	files := filepath.Join(base, "live")
	volumes := filepath.Join(base, "volumes", "data")
	large := bytes.Repeat([]byte("unchanged-"), 4096)
	write(t, filepath.Join(files, "unchanged.bin"), large, 0o640)
	write(t, filepath.Join(files, "world", "level.dat"), []byte("original"), 0o640)
	write(t, filepath.Join(files, "old.txt"), []byte("remove me"), 0o600)
	write(t, filepath.Join(volumes, "db.bin"), []byte("rows"), 0o600)
	roots := []tree.Root{
		{Prefix: "files", Directory: files},
		{Prefix: "volumes/data", Directory: volumes},
	}
	initial := filepath.Join(base, "initial")
	first, err := tree.Spool(ctx, roots, initial)
	if err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(base, "staging")
	if _, err := tree.Unpack(ctx, initial, staging); err != nil {
		t.Fatal(err)
	}
	// Changes after the first pass: one changed file, one new file, one removed file, and changed volume content.
	write(t, filepath.Join(files, "world", "level.dat"), bytes.Repeat([]byte("changed-"), 10), 0o640)
	write(t, filepath.Join(files, "new.txt"), []byte("new"), 0o600)
	if err := os.Remove(filepath.Join(files, "old.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(volumes, "db.bin"), []byte("changed rows"), 0o600)
	final := filepath.Join(base, "final")
	second, err := tree.SpoolPass(ctx, roots, first.Entries, final)
	if err != nil {
		t.Fatal(err)
	}
	if second.ListDigest == first.ListDigest {
		t.Fatal("the final list digest did not change")
	}
	reused := 0
	for _, entry := range second.Entries {
		if entry.Path == "files/unchanged.bin" {
			if !entry.Reuse {
				t.Fatal("the unchanged large file was not reused")
			}
			reused++
		}
	}
	if reused != 1 || second.ContentBytes >= first.ContentBytes {
		t.Fatalf("reused=%d initial bytes=%d final bytes=%d", reused, first.ContentBytes, second.ContentBytes)
	}
	if _, err := tree.UnpackPass(ctx, final, staging, true); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(staging, "files", "world", "level.dat"))
	if err != nil || string(got) != string(bytes.Repeat([]byte("changed-"), 10)) {
		t.Fatalf("changed file: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(staging, "files", "new.txt")); err != nil || string(got) != "new" {
		t.Fatalf("new file: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(staging, "files", "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("removed file remains: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(staging, "volumes", "data", "db.bin")); err != nil || string(got) != "changed rows" {
		t.Fatalf("volume file: %q %v", got, err)
	}
	// A missing or damaged reused file fails verification instead of completing with a partial tree.
	damagedStaging := filepath.Join(base, "damaged")
	if _, err := tree.Unpack(ctx, initial, damagedStaging); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(damagedStaging, "files", "unchanged.bin")); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.UnpackPass(ctx, final, damagedStaging, true); !errors.Is(err, tree.ErrChanged) {
		t.Fatalf("missing reused file ended with %v", err)
	}
}

func TestUnpackRejectsDamageAndUnsafePaths(t *testing.T) {
	ctx := context.Background()
	base, spool := sample(t)
	roots := []tree.Root{{Prefix: "files", Directory: filepath.Join(base, "live")}}
	if _, err := tree.Spool(ctx, roots, spool); err != nil {
		t.Fatal(err)
	}
	damaged := spool + ".damaged"
	content, err := os.ReadFile(spool)
	if err != nil {
		t.Fatal(err)
	}
	content[len(content)-3] ^= 0xff
	if err := os.WriteFile(damaged, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Unpack(ctx, damaged, filepath.Join(t.TempDir(), "out")); !errors.Is(err, tree.ErrChanged) {
		t.Fatalf("damaged spool ended with %v", err)
	}
	for _, name := range []string{"../escape", "/absolute", "files/../x", "other/file", "files/a/../../b", "volumes/../x"} {
		if tree.SafePath(name) {
			t.Errorf("%q was accepted", name)
		}
	}
	encoded, err := json.Marshal(tree.Header{Format: tree.Format, Entries: []tree.Entry{{
		Path: "../escape", Kind: "file", Size: 0,
		Digest: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := binary.Write(&raw, binary.BigEndian, uint32(len(encoded))); err != nil {
		t.Fatal(err)
	}
	raw.Write(encoded)
	bad := filepath.Join(t.TempDir(), "bad")
	if err := os.WriteFile(bad, raw.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Unpack(ctx, bad, filepath.Join(t.TempDir(), "out")); !errors.Is(err, tree.ErrInvalid) {
		t.Fatalf("unsafe manifest ended with %v", err)
	}
}
