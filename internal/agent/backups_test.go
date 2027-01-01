package agent

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/agent/files"
)

func writeList(t *testing.T, lines ...files.PackedFile) string {
	t.Helper()

	location := filepath.Join(t.TempDir(), "list.jsonl")

	var content strings.Builder

	for _, line := range lines {
		encoded, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}

		content.Write(encoded)
		content.WriteByte('\n')
	}

	if err := os.WriteFile(location, []byte(content.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	return location
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestReadManifestAcceptsLegacyAndRejectsDamage(t *testing.T) {
	legacy := writeList(t, files.PackedFile{Path: "world/level.dat", Size: 5, Digest: digestOf("world")})
	manifest, err := readManifest(legacy, Archive{Entries: 100, Bytes: 1024}, nil)

	if err != nil || len(manifest.Volumes) != 0 || len(manifest.Files) != 1 {
		t.Fatalf("legacy list = %+v, %v", manifest, err)
	}

	cases := map[string][]files.PackedFile{
		"traversal": {{
			Path: "../outside", Size: 1, Digest: digestOf("x"),
		}},
		"reserved": {{
			Path: ".runtime-session/file", Size: 1, Digest: digestOf("x"),
		}},
		"duplicate": {
			{Path: "a", Size: 1, Digest: digestOf("x")},
			{Path: "a", Size: 1, Digest: digestOf("x")},
		},
		"undeclared volume": {{
			Path: "a", Volume: "world", Size: 1, Digest: digestOf("x"),
		}},
		"invalid volume marker": {{
			Volume: "../world", Kind: files.KindVolume,
		}},
		"rendered volume": {
			{Volume: "world", Kind: files.KindVolume},
			{Path: "a", Volume: "world", Size: 1, Digest: digestOf("x"), Rendered: true},
		},
		"unknown kind": {{
			Path: "a", Kind: "link",
		}},
	}

	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := readManifest(writeList(t, entries...), Archive{Entries: 100, Bytes: 1024}, nil); err == nil {
				t.Fatal("the list was accepted")
			}
		})
	}

	listed := writeList(t,
		files.PackedFile{Path: "a", Size: 10, Digest: digestOf("1234567890")},
		files.PackedFile{Volume: "world", Kind: files.KindVolume},
	)

	if _, err := readManifest(listed, Archive{Entries: 1, Bytes: 1024}, nil); err == nil {
		t.Fatal("a list above the entry limit was accepted")
	}

	if _, err := readManifest(listed, Archive{Entries: 10, Bytes: 1}, nil); err == nil {
		t.Fatal("a list above the byte limit was accepted")
	}

	if _, err := readManifest(listed, Archive{Entries: 10, Bytes: 1024}, []string{"missing"}); err == nil {
		t.Fatal("a missing selected volume was accepted")
	}

	if _, err := readManifest(listed, Archive{Entries: 10, Bytes: 1024}, []string{"world"}); err != nil {
		t.Fatalf("selected volume was refused: %v", err)
	}
}

type archiveEntry struct {
	name     string
	content  string
	typeflag byte
	link     string
}

func writeArchive(t *testing.T, entries ...archiveEntry) string {
	t.Helper()

	location := filepath.Join(t.TempDir(), "archive.tar.gz")
	file, err := os.Create(location)

	if err != nil {
		t.Fatal(err)
	}

	compressed := gzip.NewWriter(file)
	writer := tar.NewWriter(compressed)

	for _, entry := range entries {
		kind := entry.typeflag

		if kind == 0 {
			kind = tar.TypeReg
		}

		header := &tar.Header{
			Name: entry.name, Mode: 0o600, Size: int64(len(entry.content)), Typeflag: kind, Linkname: entry.link,
		}

		if kind != tar.TypeReg {
			header.Size = 0
		}

		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}

		if kind == tar.TypeReg {
			if _, err := writer.Write([]byte(entry.content)); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := errors.Join(writer.Close(), compressed.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}

	return location
}

func TestExtractBackupVerifiesVolumesAndRefusesDamage(t *testing.T) {
	manifest := &backupManifest{
		Files: map[manifestKey]files.PackedFile{
			{Path: "live.txt"}:                         {Path: "live.txt", Size: 4, Digest: digestOf("live")},
			{Volume: "world", Path: "level.dat"}:       {Volume: "world", Path: "level.dat", Size: 5, Digest: digestOf("world")},
			{Volume: "world", Path: "region/r.0"}:      {Volume: "world", Path: "region/r.0", Size: 1, Digest: digestOf("r")},
			{Volume: "empty", Path: "absent-expected"}: {Volume: "empty", Path: "absent-expected", Size: 1, Digest: digestOf("z"), Rendered: false},
		},
		Volumes:   []string{"world", "empty"},
		volumeSet: map[string]bool{"world": true, "empty": true},
	}
	// The empty volume has no files; remove the placeholder from the valid manifest.
	delete(manifest.Files, manifestKey{Volume: "empty", Path: "absent-expected"})

	valid := writeArchive(t,
		archiveEntry{name: "live.txt", content: "live"},
		archiveEntry{name: ".runtime-backup/volumes/world/level.dat", content: "world"},
		archiveEntry{name: ".runtime-backup/volumes/world/region/r.0", content: "r"},
	)
	liveStaging := filepath.Join(t.TempDir(), "live")
	volumeStaging := map[string]string{
		"world": filepath.Join(t.TempDir(), "world"),
		"empty": filepath.Join(t.TempDir(), "empty"),
	}

	if _, err := extractBackup(valid, liveStaging, volumeStaging, manifest, Archive{Entries: 100, Bytes: 1024}); err != nil {
		t.Fatal(err)
	}

	for location, want := range map[string]string{
		filepath.Join(liveStaging, "live.txt"):                 "live",
		filepath.Join(volumeStaging["world"], "level.dat"):     "world",
		filepath.Join(volumeStaging["world"], "region", "r.0"): "r",
	} {
		content, err := os.ReadFile(location)
		if err != nil || string(content) != want {
			t.Fatalf("%s = %q, %v", location, content, err)
		}
	}

	if info, err := os.Stat(volumeStaging["empty"]); err != nil || !info.IsDir() {
		t.Fatalf("empty volume staging = %v, %v", info, err)
	}

	cases := map[string][]archiveEntry{
		"link": {
			{name: "live.txt", content: "live"},
			{name: "link", typeflag: tar.TypeSymlink, link: "live.txt"},
			{name: ".runtime-backup/volumes/world/level.dat", content: "world"},
			{name: ".runtime-backup/volumes/world/region/r.0", content: "r"},
		},
		"unlisted file": {
			{name: "live.txt", content: "live"},
			{name: "other.txt", content: "other"},
			{name: ".runtime-backup/volumes/world/level.dat", content: "world"},
			{name: ".runtime-backup/volumes/world/region/r.0", content: "r"},
		},
		"traversal": {
			{name: "live.txt", content: "live"},
			{name: "../escape.txt", content: "escape"},
			{name: ".runtime-backup/volumes/world/level.dat", content: "world"},
			{name: ".runtime-backup/volumes/world/region/r.0", content: "r"},
		},
		"undeclared volume": {
			{name: "live.txt", content: "live"},
			{name: ".runtime-backup/volumes/world/level.dat", content: "world"},
			{name: ".runtime-backup/volumes/world/region/r.0", content: "r"},
			{name: ".runtime-backup/volumes/other/file", content: "x"},
		},
		"missing file": {
			{name: "live.txt", content: "live"},
			{name: ".runtime-backup/volumes/world/level.dat", content: "world"},
		},
		"wrong digest": {
			{name: "live.txt", content: "live"},
			{name: ".runtime-backup/volumes/world/level.dat", content: "other"},
			{name: ".runtime-backup/volumes/world/region/r.0", content: "r"},
		},
	}

	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			live := filepath.Join(t.TempDir(), "live")
			volumes := map[string]string{
				"world": filepath.Join(t.TempDir(), "world"),
				"empty": filepath.Join(t.TempDir(), "empty"),
			}

			if _, err := extractBackup(writeArchive(t, entries...), live, volumes, manifest,
				Archive{Entries: 100, Bytes: 1024}); err == nil {
				t.Fatal("the archive was accepted")
			}
		})
	}
}

func TestSwapRestoreRollsBackAndResumes(t *testing.T) {
	root := t.TempDir()
	journal := filepath.Join(root, "restore.journal")
	firstTarget := filepath.Join(root, "first")
	firstStaging := filepath.Join(root, "first.restore")
	firstReplaced := filepath.Join(root, "first.replaced")
	secondTarget := filepath.Join(root, "second")
	secondStaging := filepath.Join(root, "second.restore")
	secondReplaced := filepath.Join(root, "second.replaced")

	for location, content := range map[string]string{
		firstTarget: "old first", firstStaging: "new first", firstReplaced: "",
		secondTarget: "old second", secondStaging: "new second", secondReplaced: "",
	} {
		if content == "" {
			continue
		}

		if err := os.MkdirAll(location, 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(location, "data"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The second entry has no staging or target, so the swap fails after moving the first entry and rolls back.
	if err := errors.Join(os.RemoveAll(secondStaging), os.RemoveAll(secondTarget)); err != nil {
		t.Fatal(err)
	}

	plan := restorePlan{
		RestoreID: "r1",
		Entries: []swapEntry{
			{Target: firstTarget, Staging: firstStaging, Replaced: firstReplaced, HadTarget: true},
			{Target: secondTarget, Staging: secondStaging, Replaced: secondReplaced, HadTarget: true},
		},
	}

	if err := swapRestore(&plan, journal); err == nil {
		t.Fatal("the incomplete swap succeeded")
	}

	content, err := os.ReadFile(filepath.Join(firstTarget, "data"))
	if err != nil || string(content) != "old first" {
		t.Fatalf("first target after rollback = %q, %v", content, err)
	}

	if _, err := os.Stat(secondTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second target was created by the rollback: %v", err)
	}

	// A journal left by a crash after the first swap finishes the remaining entry without extracting again.
	for location, content := range map[string]string{firstTarget: "new first", firstReplaced: "old first"} {
		if err := os.MkdirAll(location, 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(location, "data"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.MkdirAll(secondTarget, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(secondTarget, "data"), []byte("old second"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(secondStaging, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(secondStaging, "data"), []byte("new second"), 0o600); err != nil {
		t.Fatal(err)
	}

	plan.Entries[0].Staging = firstStaging
	plan.Entries[1].Staging = secondStaging

	if err := swapRestore(&plan, journal); err != nil {
		t.Fatal(err)
	}

	for target, want := range map[string]string{firstTarget: "new first", secondTarget: "new second"} {
		content, err := os.ReadFile(filepath.Join(target, "data"))
		if err != nil || string(content) != want {
			t.Fatalf("%s = %q, %v", target, content, err)
		}
	}
}

// A restarted agent recreates missing directories before it continues a swap that was interrupted between the renames.
func TestSwapRestoreKeepsOriginalBesideRecreatedTarget(t *testing.T) {
	for name, interrupted := range map[string]func(entry swapEntry) error{
		"continued":   placeEntry,
		"rolled back": rollbackEntry,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			entry := swapEntry{
				Target: filepath.Join(root, "files"), Staging: filepath.Join(root, "staged"),
				Replaced: filepath.Join(root, "replaced"), HadTarget: true,
			}

			for location, content := range map[string]string{entry.Staging: "restored", entry.Replaced: "original"} {
				if err := os.MkdirAll(location, 0o700); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(filepath.Join(location, "data"), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if err := os.Mkdir(entry.Target, 0o700); err != nil {
				t.Fatal(err)
			}

			if err := interrupted(entry); err != nil {
				t.Fatal(err)
			}

			want := map[string]string{entry.Target: "restored", entry.Replaced: "original"}

			if name == "rolled back" {
				want = map[string]string{entry.Target: "original"}
			}

			for location, content := range want {
				found, err := os.ReadFile(filepath.Join(location, "data"))

				if err != nil || string(found) != content {
					t.Fatalf("%s holds %q, %v, want %q", filepath.Base(location), found, err, content)
				}
			}
		})
	}
}
