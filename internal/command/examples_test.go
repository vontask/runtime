package command_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/extension"
)

func TestExamplePackagesPackAndInspect(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "extensions")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read examples: %v", err)
	}

	run := extensionSession()
	total := 0

	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "dist" || entry.Name() == "scripts" {
			continue
		}

		manifestContent, err := os.ReadFile(filepath.Join(root, entry.Name(), "manifest.json"))
		if err != nil {
			t.Fatalf("example %s manifest: %v", entry.Name(), err)
		}

		var manifest extension.Manifest
		if err := json.Unmarshal(manifestContent, &manifest); err != nil {
			t.Fatalf("example %s manifest JSON: %v", entry.Name(), err)
		}

		total++

		t.Run(entry.Name(), func(t *testing.T) {
			directory := t.TempDir()
			if err := copyExampleDirectory(filepath.Join(root, entry.Name()), directory); err != nil {
				t.Fatal(err)
			}

			if manifest.Backend != "" {
				wasmPath := filepath.Join(directory, filepath.FromSlash(manifest.Backend))
				if _, err := os.Stat(wasmPath); os.IsNotExist(err) {
					if err := os.WriteFile(wasmPath, []byte("\x00asm\x01\x00\x00\x00"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}

			archivePath := filepath.Join(t.TempDir(), entry.Name()+".vrpkg")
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
					ID   string `json:"id"`
					Kind string `json:"kind"`
				} `json:"manifest"`
			}

			if err := json.Unmarshal([]byte(inspected.output), &report); err != nil {
				t.Fatalf("decode inspect report: %v", err)
			}

			if report.Manifest.ID != manifest.ID || report.Manifest.Kind != string(manifest.Kind) {
				t.Fatalf("inspected manifest = %+v", report.Manifest)
			}

			content, err := os.ReadFile(archivePath)
			if err != nil {
				t.Fatal(err)
			}

			archive, err := extension.OpenArchive(content)
			if err != nil {
				t.Fatalf("open archive: %v", err)
			}

			if archive.Manifest.ID != manifest.ID || archive.Manifest.Kind != manifest.Kind {
				t.Fatalf("archive manifest = %+v", archive.Manifest)
			}

			if manifest.Kind == extension.KindTheme {
				if archive.Manifest.Theme == nil || len(archive.Manifest.Theme.Tokens.Light) == 0 || len(archive.Manifest.Theme.Tokens.Dark) == 0 {
					t.Fatalf("theme tokens missing from archive manifest")
				}
			}

			if manifest.Kind == extension.KindPlugin && archive.Manifest.Dashboard != nil {
				if len(archive.Manifest.Dashboard.ExtensionPoints) == 0 && archive.Manifest.Dashboard.Entry == "" {
					t.Fatalf("plugin archive has no dashboard parts")
				}
			}
		})
	}

	if total < 3 {
		t.Fatalf("expected at least theme, maintenance-notes and operations examples, found %d", total)
	}
}

func TestCommittedDashboardSDKCopiesMatchBuild(t *testing.T) {
	for _, name := range []string{"runtime-extension.js", "runtime-extension.css"} {
		published, err := os.ReadFile(filepath.Join("..", "..", "sdk", "dashboard", "dist", name))
		if err != nil {
			t.Fatal(err)
		}

		for _, folder := range []string{
			filepath.Join("..", "..", "examples", "extensions", "maintenance-notes", "dashboard"),
			filepath.Join("..", "..", "examples", "extensions", "operations", "dashboard"),
			filepath.Join("extensiontemplates", "dashboard", "dashboard"),
			filepath.Join("extensiontemplates", "plugin", "dashboard"),
		} {
			committed, err := os.ReadFile(filepath.Join(folder, name))
			if err != nil {
				t.Fatalf("%s: %v", folder, err)
			}

			if string(committed) != string(published) {
				t.Fatalf("%s/%s differs from sdk/dashboard/dist; run task examples:build", folder, name)
			}
		}
	}
}

func copyExampleDirectory(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}

		target := filepath.Join(destination, relative)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		return os.WriteFile(target, content, 0o644)
	})
}
