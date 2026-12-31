package deploy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

func TestAdjustKeepsWhatTheApplicationWrote(t *testing.T) {
	directory := t.TempDir()
	engine, err := Open(Settings{Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	live := filepath.Join(directory, FilesDirectory)
	set := func(path, key, value string) release.Setting {
		return release.Setting{Path: path, Patch: json.RawMessage(`{"operations":[{"op":"set","path":["` + key + `"],"value":` + value + `}]}`)}
	}
	if err := os.WriteFile(filepath.Join(live, "server.properties"), []byte("# mine\nmotd=hello\nserver-port=1\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	settings := []release.Setting{set("server.properties", "server-port", `"25565"`), set("config/new.json", "a", "true"), set("x.yml", "b", `"c"`)}
	changed, err := engine.Adjust(settings)
	if err != nil || len(changed) != 3 {
		t.Fatalf("%v: %v", changed, err)
	}
	content, _ := os.ReadFile(filepath.Join(live, "server.properties"))
	if string(content) != "# mine\nmotd=hello\nserver-port=25565\n" {
		t.Errorf("%q", content)
	}
	if changed, err = engine.Adjust(settings); err != nil || len(changed) != 0 {
		t.Errorf("again: %v: %v", changed, err)
	}
	if err := os.WriteFile(filepath.Join(live, "broken.json"), []byte("{"), 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Adjust([]release.Setting{set("broken.json", "a", "1")}); err == nil {
		t.Error("a damaged file was replaced")
	}
	outside := t.TempDir()
	if os.Symlink(outside, filepath.Join(live, "link")) == nil {
		if _, err := engine.Adjust([]release.Setting{set("link/a.json", "a", "1")}); !errors.Is(err, ErrObstructed) {
			t.Errorf("through a link: %v", err)
		}
	}
}
