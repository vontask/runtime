package command_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtensionServerCommandsReachTheContract(t *testing.T) {
	stub := newFake(t, func(received call) reply {
		if received.route.Operation.OperationID == "inspectExtensionPackage" {
			answer := automatic(received)
			body := answer.body.(map[string]any)
			body["installable"] = true
			body["requiresConfirmation"] = false
			body["blockers"] = []any{}
			body["digest"] = strings.Repeat("a", 64)

			return answer
		}

		return automatic(received)
	})
	run := stub.session(t)
	directory := t.TempDir()
	archivePath := filepath.Join(directory, "pkg.vrpkg")
	keyPath := filepath.Join(directory, "key.pem")
	cssPath := filepath.Join(directory, "theme.css")
	tokensPath := filepath.Join(directory, "tokens.json")
	exportPath := filepath.Join(directory, "exported.vrpkg")

	for path, content := range map[string]string{
		archivePath: "archive",
		keyPath:     "public-key",
		cssPath:     "body { color: red; }",
		tokensPath:  `{"light":{"--color-background":"#fff"},"dark":{"--color-background":"#000"}}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	commands := [][]string{
		{"extension", "install", archivePath},
		{"extension", "install", archivePath, "--confirm-unsigned", "--digest", strings.Repeat("a", 64)},
		{"extension", "list"}, {"extension", "show", "acme/status"},
		{"extension", "remove", "acme/status", "1.0.0"},
		{"extension", "remove", "acme/status", "1.0.0", "--delete-storage"},
		{"extension", "publisher-keys", "list"},
		{"extension", "publisher-keys", "add", "acme", "--public-key-file", keyPath, "--label", "Release"},
		{"extension", "publisher-keys", "remove", firstID},
		{"extension", "themes", "list"},
		{"extension", "themes", "activate", firstID, "--revision", "1"},
		{"extension", "themes", "deactivate", "--revision", "1"},
		{"extension", "themes", "export", firstID, "-f", exportPath},
		{"extension", "themes", "custom", cssPath, "--tokens", tokensPath},
		{"extension", "status"}, {"extension", "enable"}, {"extension", "disable"},
		{"extensions", "status"},
	}

	for _, arguments := range commands {
		for _, format := range []string{"table", "json"} {
			if len(arguments) >= 3 && arguments[2] == "export" {
				_ = os.Remove(exportPath)
			}

			result := run.exec(append(arguments, "-o", format)...)

			if result.code != 0 {
				t.Errorf("%v (%s) exited %d: %s", arguments, format, result.code, result.errors)
			}
		}
	}

	used := map[string]bool{}

	for _, received := range stub.recorded() {
		used[received.route.Operation.OperationID] = true
	}

	for _, operation := range []string{
		"inspectExtensionPackage", "installExtensionPackage", "listExtensionPackages", "getExtensionPackage",
		"removeExtensionPackageVersion", "listExtensionPublisherKeys", "addExtensionPublisherKey",
		"removeExtensionPublisherKey", "listExtensionThemes", "activateExtensionTheme",
		"deactivateExtensionTheme", "exportExtensionTheme", "createCustomTheme", "getExtensionState",
		"setExtensionState",
	} {
		if !used[operation] {
			t.Errorf("no command called %s", operation)
		}
	}

	if content, err := os.ReadFile(exportPath); err != nil || string(content) != "bytes" {
		t.Errorf("exported file: %q, %v", content, err)
	}
}
