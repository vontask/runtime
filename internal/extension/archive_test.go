package extension_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func themeFiles(t testing.TB) []extension.File {
	t.Helper()

	return []extension.File{
		{Path: extension.ManifestPath, Data: []byte(themeManifest)},
		{
			Path: "theme.css",
			Data: []byte("@font-face { font-family: Example; src: url(\"assets/font.woff2\") format(\"woff2\"); }\n" +
				".card { background-image: image-set(\"assets/preview.png\" 1x); }\n"),
		},
		{Path: "assets/font.woff2", Data: []byte("font-bytes")},
		{Path: "assets/preview.png", Data: []byte("preview-bytes")},
	}
}

func signedThemeArchive(t *testing.T) []byte {
	t.Helper()

	content, err := extension.BuildArchive(themeFiles(t))

	if err != nil {
		t.Fatal(err)
	}

	return content
}

func pluginFiles(t *testing.T) []extension.File {
	t.Helper()

	return []extension.File{
		{Path: extension.ManifestPath, Data: []byte(pluginManifest)},
		{Path: "backend/plugin.wasm", Data: []byte("wasm-bytes")},
		{Path: "dashboard/index.html", Data: []byte("<!doctype html>")},
		{Path: "dashboard/overview.html", Data: []byte("<section></section>")},
		{Path: "dashboard/instance.html", Data: []byte("<section></section>")},
		{Path: "dashboard/servers.html", Data: []byte("<section></section>")},
	}
}

func TestArchiveRoundTripAndDeterminism(t *testing.T) {
	files := themeFiles(t)
	first, err := extension.BuildArchive(files)

	if err != nil {
		t.Fatal(err)
	}

	reversed := make([]extension.File, len(files))

	for index := range files {
		reversed[len(files)-1-index] = files[index]
	}

	second, err := extension.BuildArchive(reversed)

	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(first, second) {
		t.Fatal("archive bytes depend on input order")
	}

	reader, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))

	if err != nil {
		t.Fatal(err)
	}

	previous := ""

	for _, entry := range reader.File {
		if entry.Name < previous {
			t.Errorf("entry order is not sorted at %q", entry.Name)
		}

		previous = entry.Name

		if entry.Modified.Year() != 2000 || entry.Modified.Month() != 1 || entry.Modified.Day() != 1 ||
			entry.Modified.Hour() != 0 || entry.Modified.Minute() != 0 || entry.Modified.Second() != 0 {
			t.Errorf("entry %q timestamp = %v", entry.Name, entry.Modified)
		}

		if !entry.Mode().IsRegular() || entry.Mode().Perm() != 0o644 {
			t.Errorf("entry %q mode = %v", entry.Name, entry.Mode())
		}
	}

	var written bytes.Buffer

	if err := extension.WriteArchive(&written, files); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(written.Bytes(), first) {
		t.Error("WriteArchive differs from BuildArchive")
	}

	archive, err := extension.OpenArchive(first)

	if err != nil {
		t.Fatal(err)
	}

	if archive.Digest != extension.ArchiveDigest(first) || archive.SizeBytes != len(first) {
		t.Errorf("digest metadata: %s %d", archive.Digest, archive.SizeBytes)
	}

	if archive.Manifest.ID != "acme/aurora" {
		t.Errorf("manifest = %+v", archive.Manifest)
	}

	content, ok := archive.File("theme.css")

	if !ok || !strings.Contains(string(content), "image-set") {
		t.Errorf("File lookup: %v %q", ok, content)
	}

	content[0] = 'X'

	if again, _ := archive.File("theme.css"); again[0] != '@' {
		t.Error("File returned shared storage")
	}

	read, err := extension.ReadArchive(bytes.NewReader(first))

	if err != nil || read.Digest != archive.Digest || len(read.Files) != len(archive.Files) {
		t.Errorf("ReadArchive: %v", err)
	}
}

type rawEntry struct {
	name   string
	data   []byte
	modify func(*zip.FileHeader)
	method uint16
}

func rawZip(t testing.TB, entries []rawEntry) []byte {
	t.Helper()

	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)

	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}

		if entry.method != 0 {
			header.Method = entry.method
		}

		if entry.modify != nil {
			entry.modify(header)
		}

		stream, err := writer.CreateHeader(header)

		if err != nil {
			t.Fatal(err)
		}

		if _, err := stream.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return buffer.Bytes()
}

func TestArchiveRefusesUnsafeEntries(t *testing.T) {
	manifest := rawEntry{name: extension.ManifestPath, data: []byte(themeManifest)}

	cases := []struct {
		name    string
		entries []rawEntry
		message string
	}{
		{"directory", []rawEntry{manifest, {name: "assets/", modify: func(header *zip.FileHeader) { header.SetMode(os.ModeDir | 0o755) }}}, "directory"},
		{"symlink", []rawEntry{manifest, {name: "link", data: []byte("theme.css"), modify: func(header *zip.FileHeader) { header.SetMode(os.ModeSymlink | 0o777) }}}, "link"},
		{"duplicate", []rawEntry{manifest, manifest}, "duplicate"},
		{"case collision", []rawEntry{manifest, {name: "A.txt", data: []byte("a")}, {name: "a.txt", data: []byte("b")}}, "collide"},
		{"traversal", []rawEntry{manifest, {name: "../evil.txt", data: []byte("x")}}, "path"},
		{"absolute", []rawEntry{manifest, {name: "/evil.txt", data: []byte("x")}}, "path"},
		{"backslash", []rawEntry{manifest, {name: "dir\\evil.txt", data: []byte("x")}}, "path"},
		{"empty segment", []rawEntry{manifest, {name: "dir//evil.txt", data: []byte("x")}}, "empty segment"},
		{"dot segment", []rawEntry{manifest, {name: "./evil.txt", data: []byte("x")}}, "path"},
		{"reserved windows name", []rawEntry{manifest, {name: "dir/CON.txt", data: []byte("x")}}, "reserved"},
		{"trailing dot", []rawEntry{manifest, {name: "evil.txt.", data: []byte("x")}}, "path"},
		{"encrypted", []rawEntry{manifest, {name: "a.txt", data: []byte("x"), modify: func(header *zip.FileHeader) { header.Flags |= 0x1 }}}, "encrypted"},
		{"missing manifest", []rawEntry{{name: "a.txt", data: []byte("x")}}, "manifest.json"},
		{"bad css reference", []rawEntry{manifest, {name: "theme.css", data: []byte("body { background: url(https://example.com/a.png); }\n")}}, "line 1"},
		{"missing referenced file", []rawEntry{manifest, {name: "theme.css", data: []byte("body {}\n")}}, "preview.png"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			content := rawZip(t, testCase.entries)

			_, err := extension.OpenArchive(content)

			if err == nil {
				t.Fatal("unsafe archive accepted")
			}

			if !strings.Contains(err.Error(), testCase.message) {
				t.Errorf("error %q does not contain %q", err, testCase.message)
			}
		})
	}
}

func TestArchiveWriterValidatesEverything(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func([]extension.File) []extension.File
		message string
	}{
		{"missing manifest", func(files []extension.File) []extension.File {
			return files[1:]
		}, "manifest.json"},
		{"duplicate path", func(files []extension.File) []extension.File {
			return append(files, extension.File{Path: "theme.css", Data: []byte("body {}")})
		}, "duplicate"},
		{"case collision", func(files []extension.File) []extension.File {
			return append(files, extension.File{Path: "THEME.css", Data: []byte("body {}")})
		}, "collide"},
		{"reserved name", func(files []extension.File) []extension.File {
			return append(files, extension.File{Path: "assets/NUL.png", Data: []byte("x")})
		}, "reserved"},
		{"missing stylesheet", func(files []extension.File) []extension.File {
			result := make([]extension.File, 0, len(files))

			for _, file := range files {
				if file.Path != "theme.css" {
					result = append(result, file)
				}
			}

			return result
		}, "/theme/css"},
		{"missing preview", func(files []extension.File) []extension.File {
			result := make([]extension.File, 0, len(files))

			for _, file := range files {
				if file.Path != "assets/preview.png" {
					result = append(result, file)
				}
			}

			return result
		}, "/theme/preview"},
		{"bad css", func(files []extension.File) []extension.File {
			result := append([]extension.File(nil), files...)
			result[1] = extension.File{Path: "theme.css", Data: []byte(".a {}\n@import \"other.css\";\n")}

			return result
		}, "line 2"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			files := testCase.mutate(themeFiles(t))

			_, err := extension.BuildArchive(files)

			if err == nil || !strings.Contains(err.Error(), testCase.message) {
				t.Errorf("error = %v, want %q", err, testCase.message)
			}
		})
	}

	plugin := pluginFiles(t)
	missingBackend := append([]extension.File{}, plugin[:1]...)
	missingBackend = append(missingBackend, plugin[2:]...)

	if _, err := extension.BuildArchive(missingBackend); err == nil || !strings.Contains(err.Error(), "/backend") {
		t.Errorf("missing backend error: %v", err)
	}

	missingPoint := append([]extension.File{}, plugin[:3]...)
	missingPoint = append(missingPoint, plugin[4:]...)

	if _, err := extension.BuildArchive(missingPoint); err == nil || !strings.Contains(err.Error(), "/dashboard/extensionPoints/0/entry") {
		t.Errorf("missing extension point error: %v", err)
	}

	if _, err := extension.BuildArchive(plugin); err != nil {
		t.Errorf("valid plugin rejected: %v", err)
	}

	tooMany := make([]extension.File, 0, extension.MaxArchiveFiles+1)

	for index := 0; index <= extension.MaxArchiveFiles; index++ {
		tooMany = append(tooMany, extension.File{Path: "file" + strings.Repeat("x", 1) + string(rune('a'+index%26)) + string(rune('a'+index/26)) + string(rune('a'+index/676)), Data: nil})
	}

	if _, err := extension.BuildArchive(tooMany); err == nil || !strings.Contains(err.Error(), "files") {
		t.Errorf("too many files: %v", err)
	}

	tooLarge := []extension.File{{Path: extension.ManifestPath, Data: []byte(themeManifest)}}
	tooLarge = append(tooLarge, extension.File{Path: "theme.css", Data: bytes.Repeat([]byte("a"), extension.MaxExpandedBytes+1)})

	if _, err := extension.BuildArchive(tooLarge); err == nil || !strings.Contains(err.Error(), "MiB") {
		t.Errorf("expanded limit: %v", err)
	}
}

func TestArchiveReaderEnforcesSizeAndCountLimits(t *testing.T) {
	_, err := extension.ReadArchive(io.LimitReader(zeroReader{}, extension.MaxArchiveBytes+1))

	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("compressed limit: %v", err)
	}

	entries := make([]rawEntry, 0, extension.MaxArchiveFiles+1)

	for index := 0; index <= extension.MaxArchiveFiles; index++ {
		entries = append(entries, rawEntry{name: "f" + strings.Repeat("a", index%7) + string(rune('a'+index%26)) + strings.Repeat("z", index/26), data: []byte("x")})
	}

	// The generated names are not unique for a few indexes; count is checked before reading entries.
	content := rawZip(t, entries)

	if _, err := extension.OpenArchive(content); err == nil || !strings.Contains(err.Error(), "files") {
		t.Errorf("file count limit: %v", err)
	}

	if _, err := extension.OpenArchive([]byte("not a zip")); err == nil {
		t.Error("garbage archive accepted")
	}

	if _, err := extension.ReadArchive(nil); err == nil {
		t.Error("nil reader accepted")
	}
}

type zeroReader struct{}

func (zeroReader) Read(target []byte) (int, error) {
	for index := range target {
		target[index] = 0
	}

	return len(target), nil
}

func TestArchiveRejectsTamperedSignature(t *testing.T) {
	_, private := testKeyPair(t, 51)
	unsigned := signedThemeArchive(t)
	signed, err := extension.SignArchive(unsigned, private)

	if err != nil {
		t.Fatal(err)
	}

	reader, err := zip.NewReader(bytes.NewReader(signed), int64(len(signed)))

	if err != nil {
		t.Fatal(err)
	}

	var entries []rawEntry

	for _, entry := range reader.File {
		stream, err := entry.Open()

		if err != nil {
			t.Fatal(err)
		}

		content, err := io.ReadAll(stream)

		if err != nil {
			t.Fatal(err)
		}

		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}

		if entry.Name == "theme.css" {
			content = append(content, []byte("/* changed */")...)
		}

		entries = append(entries, rawEntry{name: entry.Name, data: content})
	}

	tampered := rawZip(t, entries)

	if _, err := extension.OpenArchive(tampered); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("tampered archive accepted: %v", err)
	}

	// Reading the original signed archive still reports the signature.
	archive, err := extension.OpenArchive(signed)

	if err != nil {
		t.Fatal(err)
	}

	if archive.Signature == nil {
		t.Fatal("signature missing")
	}

	encoded, err := json.Marshal(archive.Signature)

	if err != nil || !strings.Contains(string(encoded), "ed25519") {
		t.Errorf("signature encoding: %s %v", encoded, err)
	}
}

func TestValidationErrorFormatting(t *testing.T) {
	err := &extension.ValidationError{Problems: []extension.Problem{
		{Path: "/id", Message: "is required"},
		{Path: "", Message: "root"},
	}}

	if !strings.Contains(err.Error(), "/id: is required") || !strings.Contains(err.Error(), "/: root") {
		t.Errorf("error = %q", err.Error())
	}

	if (&extension.ValidationError{}).Error() != "validation failed" {
		t.Error("empty validation error")
	}

	var validation *extension.ValidationError

	if !errors.As(error(&extension.ValidationError{Problems: []extension.Problem{{Message: "x"}}}), &validation) {
		t.Error("errors.As")
	}
}
