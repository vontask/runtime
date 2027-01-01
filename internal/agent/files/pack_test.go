package files

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const ample = 1 << 40

func bundle(t *testing.T) Bundle {
	t.Helper()
	read := func(path string, target any) error {
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return json.Unmarshal(content, target)
	}
	write := func(path string, value any) error {
		content, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return os.WriteFile(path, content, 0o600)
	}
	return Bundle{Directory: filepath.Join(t.TempDir(), "bundle"), Records: Records{Read: read, Write: write}}
}

func noise(seed byte, size int) string {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(content)
	return string(content)
}

func pack(t *testing.T, tree *Tree, name string, target Bundle) *Packing {
	t.Helper()
	packing, err := tree.Pack(t.Context(), name, target)
	if err != nil {
		t.Fatal(err)
	}
	return packing
}

// interrupt packs until a first section exists, and then stops as an agent does that is shut down.
func interrupt(t *testing.T, tree *Tree, target Bundle) []byte {
	t.Helper()
	packing := pack(t, tree, "world", target)
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- packing.Fill(ctx, 1) }()
	count, err := packing.Await(t.Context(), 0, 1<<20)
	if err != nil || count != 1<<20 {
		t.Fatal(count, err)
	}
	first := make([]byte, packing.progress.Written)
	if _, err := packing.ReadAt(first, 0); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := packing.Stop(); err != nil {
		t.Fatal(err)
	}
	return first
}

func unpack(t *testing.T, content []byte) map[string]string {
	t.Helper()
	compressed, err := gzip.NewReader(bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for archive := tar.NewReader(compressed); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		found[header.Name] = string(body)
	}
	if _, err := io.Copy(io.Discard, compressed); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestPackingContinuesInTheMiddleOfAFile(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(nil)})
	files := map[string]string{
		"world/a": "small", "world/big": noise(1, 40<<20), "world/z/last": "last", "world/z.txt": "z",
	}
	for name, content := range files {
		put(t, location, name, content)
	}
	target := bundle(t)
	first := interrupt(t, tree, target)

	packing := pack(t, tree, "world", target)
	offset := int64(len(first))
	if packing.progress.Written != offset || !packing.progress.Cursor.Open {
		t.Fatalf("progress = %+v", packing.progress)
	}
	// Nobody needs the first section any more, and it must not be needed to go on either.
	if err := packing.Release(offset); err != nil {
		t.Fatal(err)
	}
	if err := packing.Fill(t.Context(), ample); err != nil {
		t.Fatal(err)
	}
	size, digest, complete := packing.Result()
	rest := make([]byte, size-offset)
	if _, err := packing.ReadAt(rest, offset); err != nil || !complete {
		t.Fatal(err, complete)
	}
	if _, err := packing.Await(t.Context(), 0, 1); err == nil {
		t.Error("a deleted section was promised")
	}
	if count, err := packing.Await(t.Context(), size-3, 10); count != 3 || err != nil {
		t.Error(count, err)
	}
	if err := packing.Stop(); err != nil {
		t.Fatal(err)
	}
	whole := append(first, rest...)
	if sum := sha256.Sum256(whole); hex.EncodeToString(sum[:]) != digest {
		t.Error("the digest continued wrongly")
	}
	if size > packing.Bound() {
		t.Errorf("size = %d, bound = %d", size, packing.Bound())
	}
	found := unpack(t, whole)
	if len(found) != len(files)+2 {
		t.Errorf("found %d entries", len(found))
	}
	for name, content := range files {
		if found[name] != content {
			t.Errorf("%s differs", name)
		}
	}

	list, err := os.ReadFile(packing.List())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(list)), "\n")
	if len(lines) != len(files) {
		t.Fatalf("the list has %d lines", len(lines))
	}
	for _, line := range lines {
		var file PackedFile
		if err := json.Unmarshal([]byte(line), &file); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(files[file.Path]))
		if file.Digest != hex.EncodeToString(sum[:]) || file.Size != int64(len(files[file.Path])) {
			t.Errorf("listed %+v", file)
		}
	}
	if err := target.Discard(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(target.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
}

func TestPackingNeverJoinsTwoVersions(t *testing.T) {
	original := noise(1, 40<<20)
	for name, test := range map[string]struct {
		change func(t *testing.T, location string)
		code   string
	}{
		"appended":  {change: func(t *testing.T, l string) { put(t, l, "world/big", original+"more") }},
		"rewritten": {change: func(t *testing.T, l string) { put(t, l, "world/big", noise(2, 40<<20)) }, code: CodeChanged},
		"shorter":   {change: func(t *testing.T, l string) { put(t, l, "world/big", "short") }, code: CodeChanged},
		"deleted": {change: func(t *testing.T, l string) {
			if err := os.Remove(filepath.Join(l, "world", "big")); err != nil {
				t.Fatal(err)
			}
		}, code: CodeChanged},
	} {
		t.Run(name, func(t *testing.T) {
			tree, location := open(t, Options{Claims: owning(nil)})
			put(t, location, "world/big", original)
			put(t, location, "world/small", "small")
			target := bundle(t)
			first := interrupt(t, tree, target)
			test.change(t, location)

			later := time.Now().Add(time.Minute)
			_ = os.Chtimes(filepath.Join(location, "world", "big"), later, later)

			packing := pack(t, tree, "world", target)
			err := packing.Fill(t.Context(), ample)
			if test.code != "" {
				want(t, test.code, err)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			size, _, _ := packing.Result()
			rest := make([]byte, size-int64(len(first)))
			if _, err := packing.ReadAt(rest, int64(len(first))); err != nil {
				t.Fatal(err)
			}
			if err := packing.Stop(); err != nil {
				t.Fatal(err)
			}
			if unpack(t, append(first, rest...))["world/big"] != original {
				t.Error("the entry is not the version that was begun")
			}
		})
	}
}

func TestPackingWaitsForItsReader(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "world/big", noise(1, 60<<20))
	packing := pack(t, tree, "world", bundle(t))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := packing.Fill(ctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if len(packing.progress.Sections) != 1 {
		t.Errorf("%d sections were written although nobody asked", len(packing.progress.Sections))
	}
}

func TestPackingLeavesOutSecretsAndRespectsLimits(t *testing.T) {
	claims := owning(map[string]bool{"world/secret.yml": true})
	for _, reveal := range []bool{false, true} {
		tree, location := open(t, Options{Claims: claims, Reveal: reveal})
		put(t, location, "world/secret.yml", "password")
		put(t, location, "world/open.txt", "open")
		packing := pack(t, tree, "world", bundle(t))
		if packing.Rendered() != reveal {
			t.Errorf("rendered = %v", packing.Rendered())
		}
		if err := packing.Fill(t.Context(), ample); err != nil {
			t.Fatal(err)
		}
		size, _, _ := packing.Result()
		content := make([]byte, size)
		if _, err := packing.ReadAt(content, 0); err != nil {
			t.Fatal(err)
		}
		if err := packing.Stop(); err != nil {
			t.Fatal(err)
		}
		if _, found := unpack(t, content)["world/secret.yml"]; found != reveal || (packing.Skipped() == 0) != reveal {
			t.Errorf("reveal = %v, found = %v, skipped = %d", reveal, found, packing.Skipped())
		}
	}

	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "world/a", "123456")
	limited := bundle(t)
	limited.Bytes = 5
	_, err := tree.Pack(t.Context(), "world", limited)
	want(t, CodeSize, err)
	_, err = tree.Pack(t.Context(), "../outside", bundle(t))
	if err == nil {
		t.Error("a path outside the instance was packed")
	}
}

func TestSnapshotKeepsTheFileAsItWas(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "server.log", "first line\n")
	original, err := tree.Original("server.log")
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	file, err := os.OpenFile(filepath.Join(location, "server.log"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("second line\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "copy")
	if err := original.Snapshot(t.Context(), target); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "first line\n" {
		t.Errorf("content = %q, err = %v", content, err)
	}
}

// link leads to a folder. Windows lets everyone create junctions, but not symbolic links.
func link(t *testing.T, target string, path string) {
	t.Helper()
	target, path = filepath.Clean(target), filepath.Clean(path)
	err := os.Symlink(target, path)
	if err != nil && runtime.GOOS == "windows" {
		output, failure := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", path, target).CombinedOutput()
		if failure != nil {
			t.Fatalf("mklink: %v: %s", failure, output)
		}
	} else if err != nil {
		t.Fatal(err)
	}
}

func TestExcerptsNoticeChangedFiles(t *testing.T) {
	name := filepath.Join(t.TempDir(), "region")

	if err := os.WriteFile(name, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(name)

	if err != nil {
		t.Fatal(err)
	}

	defer file.Close()

	info, err := file.Stat()

	if err != nil {
		t.Fatal(err)
	}

	source := excerpt{file: file}
	listed := PackedFile{Size: info.Size(), ModifiedAt: info.ModTime().UTC()}

	if source.altered(listed) {
		t.Fatal("an untouched file counts as changed")
	}

	later := info.ModTime().Add(time.Second)

	if err := os.Chtimes(name, later, later); err != nil {
		t.Fatal(err)
	}

	if !source.altered(listed) {
		t.Fatal("a file written while it was packed does not count as changed")
	}
}

func TestTransfersNeverFollowLinksOutside(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, "file", "OUTSIDE")
	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "world/inside", "inside")
	link(t, outside, filepath.Join(location, "world", "link"))
	if original, err := tree.Original("world/link/file"); err == nil {
		_ = original.Close()
		t.Error("a file outside the instance was opened")
	}
	if partial, err := tree.Partial("world/link/new", "id", 3, false); err == nil {
		_ = partial.Close()
		t.Error("a file outside the instance was created")
	}
	if _, err := tree.Pack(t.Context(), "world/link", bundle(t)); err == nil {
		t.Error("a folder outside the instance was packed")
	}
	packing := pack(t, tree, "world", bundle(t))
	if err := packing.Fill(t.Context(), ample); err != nil {
		t.Fatal(err)
	}
	size, _, _ := packing.Result()
	content := make([]byte, size)
	if _, err := packing.ReadAt(content, 0); err != nil {
		t.Fatal(err)
	}
	if err := packing.Stop(); err != nil {
		t.Fatal(err)
	}
	if found := unpack(t, content); len(found) != 2 || found["world/inside"] != "inside" || packing.Skipped() != 1 {
		t.Errorf("found %v, skipped %d", found, packing.Skipped())
	}
}

func TestPackingIncludesVolumesAndRespectsPatterns(t *testing.T) {
	tree, location := open(t, Options{Claims: owning(nil)})
	put(t, location, "server.properties", "live")
	world := t.TempDir()
	empty := t.TempDir()
	put(t, world, "level.dat", "world")
	put(t, world, "region/r.0.mca", "region")
	put(t, world, "skip/temp.txt", "drop")
	put(t, world, ".runtime-session.tmp", "drop")
	target := bundle(t)
	target.Volumes = []VolumeRoot{{Name: "world", Directory: world}, {Name: "empty", Directory: empty}}
	target.Exclude = []string{"volume:world/skip/**"}
	packing := pack(t, tree, ".", target)
	if err := packing.Fill(t.Context(), ample); err != nil {
		t.Fatal(err)
	}
	size, _, complete := packing.Result()
	if !complete {
		t.Fatal("the archive is incomplete")
	}
	content := make([]byte, size)
	if _, err := packing.ReadAt(content, 0); err != nil {
		t.Fatal(err)
	}
	if err := packing.Stop(); err != nil {
		t.Fatal(err)
	}
	found := unpack(t, content)
	wants := map[string]string{
		"server.properties":                            "live",
		".runtime-backup/volumes/world/level.dat":      "world",
		".runtime-backup/volumes/world/region/r.0.mca": "region",
	}
	for name, want := range wants {
		if found[name] != want {
			t.Errorf("archive %s = %q, want %q", name, found[name], want)
		}
	}
	for _, absent := range []string{".runtime-backup/volumes/world/skip/temp.txt", ".runtime-backup/volumes/world/.runtime-session.tmp"} {
		if _, ok := found[absent]; ok {
			t.Errorf("archive includes left-out file %s", absent)
		}
	}
	raw, err := os.ReadFile(packing.List())
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]PackedFile{}
	markers := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var entry PackedFile
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Kind == KindVolume {
			markers[entry.Volume] = true
			continue
		}
		listed[entry.Volume+":"+entry.Path] = entry
	}
	if markers["world"] != true || markers["empty"] != true || len(markers) != 2 {
		t.Errorf("volume markers = %v", markers)
	}
	if listed["world:level.dat"].Digest == "" || listed[":server.properties"].Volume != "" || listed["world:level.dat"].Volume != "world" {
		t.Errorf("listed entries = %+v", listed)
	}
	if _, ok := listed["world:skip/temp.txt"]; ok {
		t.Error("an excluded volume file was listed")
	}
}

func TestPackingVolumesResumesAndDetectsChanges(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "changed"}[changed], func(t *testing.T) {
			tree, location := open(t, Options{Claims: owning(nil)})
			put(t, location, "small", "live")
			world := t.TempDir()
			original := noise(7, 40<<20)
			put(t, world, "big", original)
			target := bundle(t)
			target.Volumes = []VolumeRoot{{Name: "world", Directory: world}}
			first := pack(t, tree, ".", target)
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			go func() { ended <- first.Fill(ctx, 1) }()
			if count, err := first.Await(t.Context(), 0, 1<<20); err != nil || count != 1<<20 {
				t.Fatal(count, err)
			}
			cancel()
			if err := <-ended; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if err := first.Stop(); err != nil {
				t.Fatal(err)
			}
			if changed {
				put(t, world, "big", noise(8, 40<<20))
			}
			later := pack(t, tree, ".", target)
			err := later.Fill(t.Context(), ample)
			if changed {
				want(t, CodeChanged, err)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			size, _, complete := later.Result()
			if !complete {
				t.Fatal("the resumed archive is incomplete")
			}
			content := make([]byte, size)
			if _, err := later.ReadAt(content, 0); err != nil {
				t.Fatal(err)
			}
			if err := later.Stop(); err != nil {
				t.Fatal(err)
			}
			if found := unpack(t, content); found["small"] != "live" || len(found[".runtime-backup/volumes/world/big"]) != len(original) {
				t.Errorf("resumed archive differs: small %q, big length %d", found["small"], len(found[".runtime-backup/volumes/world/big"]))
			}
		})
	}
}
