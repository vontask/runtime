package command_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func TestExtensionNewKinds(t *testing.T) {
	run := extensionSession()

	for _, kind := range []string{"theme", "backend", "dashboard", "plugin"} {
		t.Run(kind, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "package-"+kind)
			created := run.exec("extension", "new", "acme/scaffold-"+kind, "--kind", kind, "--dir", directory, "-o", "json")
			if created.code != 0 {
				t.Fatalf("new exited %d: %s", created.code, created.errors)
			}

			if strings.Contains(created.output, "__") || strings.Contains(created.output, "extensiontemplates") {
				t.Fatalf("output still contains template tokens: %s", created.output)
			}

			manifestContent, err := os.ReadFile(filepath.Join(directory, "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}

			manifest, err := extension.DecodeManifest(manifestContent)
			if err != nil {
				t.Fatalf("generated manifest: %v", err)
			}

			if manifest.ID != "acme/scaffold-"+kind || manifest.API != extension.APIVersion {
				t.Fatalf("unexpected manifest: %+v", manifest)
			}

			wantTheme := kind == "theme"
			if (manifest.Kind == extension.KindTheme) != wantTheme {
				t.Fatalf("kind = %s", manifest.Kind)
			}

			if wantTheme {
				if manifest.Theme == nil || manifest.Theme.CSS == "" {
					t.Fatalf("theme section missing: %+v", manifest)
				}
			}

			if !wantTheme {
				hasBackend := manifest.Backend != ""
				hasDashboard := manifest.Dashboard != nil
				expectBackend := kind == "backend" || kind == "plugin"
				expectDashboard := kind == "dashboard" || kind == "plugin"
				if hasBackend != expectBackend || hasDashboard != expectDashboard {
					t.Fatalf("template shape mismatch: backend=%s dashboard=%v", manifest.Backend, manifest.Dashboard)
				}
			}

			if manifest.Backend != "" {
				wasmPath := filepath.Join(directory, filepath.FromSlash(manifest.Backend))
				if err := os.MkdirAll(filepath.Dir(wasmPath), 0o755); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(wasmPath, []byte("\x00asm\x01\x00\x00\x00"), 0o644); err != nil {
					t.Fatal(err)
				}

				module, err := os.ReadFile(filepath.Join(directory, "backend", "go.mod"))
				if err != nil {
					t.Fatal(err)
				}

				if strings.Contains(string(module), "__") {
					t.Fatalf("go.mod still contains a template token: %s", module)
				}

				source, err := os.ReadFile(filepath.Join(directory, "backend", "main.go"))
				if err != nil {
					t.Fatal(err)
				}

				if strings.Contains(string(source), "__") {
					t.Fatalf("main.go still contains a template token")
				}
			}

			if manifest.Dashboard != nil {
				for _, name := range []string{"runtime-extension.js", "runtime-extension.css"} {
					generated, err := os.ReadFile(filepath.Join(directory, "dashboard", name))
					if err != nil {
						t.Fatalf("dashboard asset %s: %v", name, err)
					}

					published, err := os.ReadFile(filepath.Join("..", "..", "sdk", "dashboard", "dist", name))
					if err != nil {
						t.Fatal(err)
					}

					if string(generated) != string(published) {
						t.Fatalf("generated %s differs from the built dashboard SDK", name)
					}
				}
			}

			archivePath := filepath.Join(t.TempDir(), "scaffold.vrpkg")
			packed := run.exec("extension", "pack", directory, "--file", archivePath, "-o", "json")
			if packed.code != 0 {
				t.Fatalf("pack exited %d: %s", packed.code, packed.errors)
			}

			inspected := run.exec("extension", "inspect", archivePath, "-o", "json")
			if inspected.code != 0 {
				t.Fatalf("inspect exited %d: %s %s", inspected.code, inspected.output, inspected.errors)
			}

			var report struct {
				Manifest struct {
					ID string `json:"id"`
				} `json:"manifest"`
			}

			if err := json.Unmarshal([]byte(inspected.output), &report); err != nil {
				t.Fatalf("decode inspect report: %v", err)
			}

			if report.Manifest.ID != "acme/scaffold-"+kind {
				t.Fatalf("inspected id = %q", report.Manifest.ID)
			}
		})
	}
}

func TestExtensionNewRefusesNonEmptyDirectory(t *testing.T) {
	run := extensionSession()
	directory := t.TempDir()
	keep := filepath.Join(directory, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := run.exec("extension", "new", "acme/refused", "--dir", directory)
	if result.code == 0 {
		t.Fatal("expected refusal for a non-empty directory")
	}

	if !strings.Contains(result.errors, "not empty") {
		t.Fatalf("unexpected error: %s", result.errors)
	}

	content, err := os.ReadFile(keep)
	if err != nil || string(content) != "mine" {
		t.Fatalf("existing file changed: %q %v", content, err)
	}
}

func TestExtensionNewValidatesArguments(t *testing.T) {
	run := extensionSession()

	for _, arguments := range [][]string{
		{"extension", "new", "Not/Valid"},
		{"extension", "new", "acme/-bad"},
		{"extension", "new", "acme/good", "--kind", "unknown"},
		{"extension", "new", "acme/good", "--kind", "theme", "--dir", filepath.Join(t.TempDir(), "file")},
	} {
		if len(arguments) > 5 && arguments[2] == "acme/good" && arguments[3] == "--kind" && arguments[4] == "theme" {
			path := arguments[len(arguments)-1]
			if err := os.WriteFile(path, []byte("file"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		if result := run.exec(arguments...); result.code == 0 {
			t.Fatalf("expected failure for %v", arguments)
		}
	}
}
