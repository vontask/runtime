package command_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

const cliThemeManifest = `{
  "api": "v0alpha1",
  "id": "acme/cli-theme",
  "name": "CLI theme",
  "version": "1.0.0",
  "kind": "theme",
  "runtime": "^0.1.0",
  "publisher": {"name": "Acme"},
  "description": "A theme used by command tests.",
  "theme": {
    "tokens": {"light": {"--color-bg": "#fff"}, "dark": {"--color-bg": "#000"}},
    "css": "theme.css"
  }
}`

func extensionSession() *session {
	return &session{environment: map[string]string{}}
}

func writeThemeDirectory(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()

	write := func(relative, content string) {
		t.Helper()

		path := filepath.Join(directory, filepath.FromSlash(relative))

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("manifest.json", cliThemeManifest)
	write("theme.css", "body { background: url(assets/bg.png); }\n")
	write("assets/bg.png", "png")

	return directory
}

func TestExtensionPackInspectVerifyAndSign(t *testing.T) {
	run := extensionSession()
	directory := writeThemeDirectory(t)
	archivePath := filepath.Join(t.TempDir(), "theme.vrpkg")

	packed := run.exec("extension", "pack", directory, "--file", archivePath, "-o", "json")

	if packed.code != 0 {
		t.Fatalf("pack exited %d: %s", packed.code, packed.errors)
	}

	var pack struct {
		Digest    string `json:"digest"`
		Path      string `json:"path"`
		SizeBytes int    `json:"sizeBytes"`
		Files     int    `json:"files"`
	}

	if err := json.Unmarshal([]byte(packed.output), &pack); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(archivePath)

	if err != nil {
		t.Fatal(err)
	}

	if pack.Digest != extension.ArchiveDigest(content) || pack.Files != 3 || pack.SizeBytes != len(content) {
		t.Errorf("pack report: %+v", pack)
	}

	// Packing again in a second directory gives the same digest.
	otherPath := filepath.Join(t.TempDir(), "again.vrpkg")
	again := run.exec("extension", "pack", directory, "--file", otherPath, "-o", "json")

	if again.code != 0 || !strings.Contains(again.output, pack.Digest) {
		t.Errorf("second pack: %d %s", again.code, again.errors)
	}

	inspected := run.exec("extension", "inspect", archivePath, "-o", "json")

	if inspected.code != 0 {
		t.Fatalf("inspect exited %d: %s", inspected.code, inspected.errors)
	}

	var report struct {
		Digest   string `json:"digest"`
		Manifest struct {
			ID      string `json:"id"`
			Version string `json:"version"`
		} `json:"manifest"`
		Files []struct {
			Path  string `json:"path"`
			Bytes int    `json:"bytes"`
		} `json:"files"`
	}

	if err := json.Unmarshal([]byte(inspected.output), &report); err != nil {
		t.Fatal(err)
	}

	if report.Digest != pack.Digest || report.Manifest.ID != "acme/cli-theme" || len(report.Files) != 3 {
		t.Errorf("inspect report: %+v", report)
	}

	if table := run.exec("extension", "inspect", archivePath); table.code != 0 || !strings.Contains(table.output, "acme/cli-theme") {
		t.Errorf("inspect table: %d %s", table.code, table.errors)
	}

	verified := run.exec("extension", "verify", archivePath, "-o", "json")

	if verified.code != 0 || !strings.Contains(verified.output, `"signed": false`) {
		t.Errorf("verify unsigned: %d %s %s", verified.code, verified.output, verified.errors)
	}

	if failed := run.exec("extension", "verify", archivePath, "--require-signature"); failed.code != 2 {
		t.Errorf("unsigned package passed --require-signature: %d %s", failed.code, failed.errors)
	}

	keyDir := t.TempDir()
	privatePath := filepath.Join(keyDir, "publisher.key")
	publicPath := filepath.Join(keyDir, "publisher.pub")

	keygen := run.exec("extension", "keygen", "--private-key", privatePath, "--public-key", publicPath, "-o", "json")

	if keygen.code != 0 {
		t.Fatalf("keygen exited %d: %s", keygen.code, keygen.errors)
	}

	privateContent, err := os.ReadFile(privatePath)

	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(keygen.output, string(privateContent)) || strings.Contains(keygen.output, "PRIVATE KEY") {
		t.Error("private key leaked into keygen output")
	}

	if data, err := os.ReadFile(privatePath); err != nil || !strings.Contains(string(data), "PRIVATE KEY") {
		t.Errorf("private key file: %v %s", err, data)
	}

	if secondKeygen := run.exec("extension", "keygen", "--private-key", privatePath); secondKeygen.code != 2 {
		t.Errorf("keygen overwrote an existing private key: %d", secondKeygen.code)
	}

	signed := run.exec("extension", "sign", archivePath, "--key", privatePath, "-o", "json")

	if signed.code != 0 {
		t.Fatalf("sign exited %d: %s", signed.code, signed.errors)
	}

	if strings.Contains(signed.output, string(privateContent)) || strings.Contains(signed.output, "PRIVATE KEY") {
		t.Error("private key leaked into sign output")
	}

	verified = run.exec("extension", "verify", archivePath, "--key", publicPath, "-o", "json")

	if verified.code != 0 || !strings.Contains(verified.output, `"signed": true`) || !strings.Contains(verified.output, `"trusted": true`) {
		t.Errorf("verify signed: %d %s %s", verified.code, verified.output, verified.errors)
	}

	// Signing in place is deterministic.
	before, err := os.ReadFile(archivePath)

	if err != nil {
		t.Fatal(err)
	}

	if resigned := run.exec("extension", "sign", archivePath, "--key", privatePath); resigned.code != 0 {
		t.Fatalf("resign exited %d: %s", resigned.code, resigned.errors)
	}

	after, err := os.ReadFile(archivePath)

	if err != nil || string(before) != string(after) {
		t.Errorf("resigning changed the archive: %v", err)
	}

	// Another trusted key is refused.
	otherPrivate := filepath.Join(keyDir, "other.key")
	otherPublic := filepath.Join(keyDir, "other.pub")

	if result := run.exec("extension", "keygen", "--private-key", otherPrivate, "--public-key", otherPublic, "-o", "name"); result.code != 0 {
		t.Fatalf("second keygen: %s", result.errors)
	}

	if wrong := run.exec("extension", "verify", archivePath, "--key", otherPublic); wrong.code != 2 ||
		!strings.Contains(wrong.errors, "trusted key") {
		t.Errorf("wrong trusted key: %d %s", wrong.code, wrong.errors)
	}

	if missing := run.exec("extension", "pack", filepath.Join(t.TempDir(), "missing")); missing.code != 2 {
		t.Errorf("missing directory: %d", missing.code)
	}

	if corrupt := run.exec("extension", "verify", filepath.Join(t.TempDir(), "missing.vrpkg")); corrupt.code != 2 {
		t.Errorf("missing archive: %d", corrupt.code)
	}
}

func TestExtensionPackWritesToStandardOutput(t *testing.T) {
	run := extensionSession()
	directory := writeThemeDirectory(t)

	result := run.exec("extension", "pack", directory, "--file", "-")

	if result.code != 0 {
		t.Fatalf("pack exited %d: %s", result.code, result.errors)
	}

	if _, err := extension.OpenArchive([]byte(result.output)); err != nil {
		t.Errorf("standard output is not a valid archive: %v", err)
	}
}

func TestExtensionPackRefusesInvalidDirectory(t *testing.T) {
	run := extensionSession()
	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "manifest.json"), []byte(`{"api":"v0alpha1"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	result := run.exec("extension", "pack", directory, "--file", filepath.Join(t.TempDir(), "x.vrpkg"))

	if result.code != 2 || !strings.Contains(result.errors, "/id") {
		t.Errorf("invalid manifest: %d %s", result.code, result.errors)
	}
}
