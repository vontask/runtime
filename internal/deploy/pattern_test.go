package deploy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func settingFor(path string, patch string) release.Setting {
	return release.Setting{Path: path, Patch: json.RawMessage(`{"operations":[` + patch + `]}`)}
}

func TestAdjustAppliesWildcardSettingsDeterministically(t *testing.T) {
	directory := t.TempDir()
	engine, err := Open(Settings{Directory: directory})

	if err != nil {
		t.Fatal(err)
	}

	defer engine.Close()

	live := filepath.Join(directory, FilesDirectory)

	for name, content := range map[string]string{
		"config/a.properties":       "# keep\nport=1\nname=old\n",
		"config/b.properties":       "port=2\nname=old\n",
		"config/.hidden.properties": "port=9\n",
		"config/other.txt":          "port=3\n",
		"config/a.toml":             "# keep\nport = 1\nenabled = false\n",
		"config/b.toml":             "port = 2\nenabled = false\n",
		"one/settings.json":         `{"a":false}`,
		"two/settings.json":         `{"a":false}`,
		"three/other.json":          `{"a":false}`,
	} {
		target := filepath.Join(live, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Mkdir(filepath.Join(live, "config", "folder.properties"), 0o755); err != nil {
		t.Fatal(err)
	}

	settings := []release.Setting{
		settingFor("config/*.properties", `{"op":"set","path":["port"],"value":"25565"}`),
		settingFor("config/*.toml",
			`{"op":"set","path":["port"],"value":25565},{"op":"set","path":["enabled"],"value":true}`),
		settingFor("*/settings.json", `{"op":"set","path":["a"],"value":true}`),
	}

	changed, err := engine.Adjust(settings)

	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"config/a.properties", "config/b.properties",
		"config/a.toml", "config/b.toml",
		"one/settings.json", "two/settings.json",
	}

	if !slices.Equal(changed, want) {
		t.Fatalf("changed = %v, want %v", changed, want)
	}

	for name, expected := range map[string]string{
		"config/a.properties":       "# keep\nport=25565\nname=old\n",
		"config/b.properties":       "port=25565\nname=old\n",
		"config/.hidden.properties": "port=9\n",
		"config/other.txt":          "port=3\n",
		"config/a.toml":             "# keep\nport = 25565\nenabled = true\n",
		"config/b.toml":             "port = 25565\nenabled = true\n",
		"one/settings.json":         `{"a":true}`,
		"two/settings.json":         `{"a":true}`,
		"three/other.json":          `{"a":false}`,
	} {
		content, err := os.ReadFile(filepath.Join(live, filepath.FromSlash(name)))

		if err != nil {
			t.Fatal(err)
		}

		if string(content) != expected {
			t.Errorf("%s = %q, want %q", name, content, expected)
		}
	}

	if changed, err = engine.Adjust(settings); err != nil || len(changed) != 0 {
		t.Errorf("again: %v: %v", changed, err)
	}

	if changed, err = engine.Adjust([]release.Setting{
		settingFor("missing/*.yml", `{"op":"set","path":["a"],"value":"b"}`),
	}); err != nil || len(changed) != 0 {
		t.Errorf("missing pattern: %v: %v", changed, err)
	}

	if _, err := os.Stat(filepath.Join(live, "missing")); !os.IsNotExist(err) {
		t.Errorf("a wildcard created a directory: %v", err)
	}
}

func TestPatternManifestFormatIsAccepted(t *testing.T) {
	world := newWorld(t)
	engine := world.open(nil)

	defer engine.Close()

	source := world.pack(map[string]string{"a": "x"})
	source.Manifest.Format = release.FormatPatterns
	_, digest, err := release.EncodeManifest(source.Manifest)

	if err != nil {
		t.Fatal(err)
	}

	source.Digest = digest

	if _, err := engine.Prepare(context.Background(), source); err != nil {
		t.Fatal(err)
	}
}

func TestAdjustRefusesTraversalAndSymlinkedDirectories(t *testing.T) {
	directory := t.TempDir()
	engine, err := Open(Settings{Directory: directory})

	if err != nil {
		t.Fatal(err)
	}

	defer engine.Close()

	live := filepath.Join(directory, FilesDirectory)
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "outside.yml")

	if err := os.WriteFile(outsideFile, []byte("a: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(live, "inside.yml"), []byte("a: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, pattern := range []string{"../*.yml", "**/*.yml", "[ab]*.yml", "{a,b}*.yml", ".runtime/*.yml"} {
		_, err := engine.Adjust([]release.Setting{
			settingFor(pattern, `{"op":"set","path":["a"],"value":"changed"}`),
		})

		if err == nil {
			t.Errorf("%q was accepted", pattern)
		}
	}

	content, _ := os.ReadFile(outsideFile)

	if string(content) != "a: old\n" {
		t.Errorf("outside file changed to %q", content)
	}

	if os.Symlink(outside, filepath.Join(live, "link")) == nil {
		changed, err := engine.Adjust([]release.Setting{
			settingFor("link/*.yml", `{"op":"set","path":["a"],"value":"changed"}`),
		})

		if err != nil || len(changed) != 0 {
			t.Errorf("through a link: %v: %v", changed, err)
		}

		content, _ = os.ReadFile(outsideFile)

		if string(content) != "a: old\n" {
			t.Errorf("a link changed the file outside to %q", content)
		}
	}
}
