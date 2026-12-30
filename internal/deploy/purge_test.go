package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPurgeErasesSecretsAndKeepsOtherData(t *testing.T) {
	prepare := func() *world {
		w := newWorld(t)
		w.write("config/adopted.yml", "written by an operator")
		w.write("world/level.dat", "application data")
		engine := w.open(nil)
		defer engine.Close()
		w.deploy(engine, "r1", map[string]string{"old.yml": "a ${password}", "plain.yml": "plain"})
		w.write("old.yml", "edited hunter2")
		w.deploy(engine, "r2", map[string]string{"config/adopted.yml": "b ${password}", "app.yml": "c ${password}", "plain.yml": "plain"})
		w.write("app.yml", "edited hunter2")
		w.write("plain.yml", "edited plain")
		w.deploy(engine, "r3", map[string]string{"config/adopted.yml": "b ${password}", "app.yml": "d ${password}", "plain.yml": "plain"})
		w.write("app.yml", "edited again hunter2")

		return w
	}
	verify := func(w *world) {
		t.Helper()
		everything := snapshot(t, w.directory)
		var names, contents []string
		for name, content := range everything {
			names, contents = append(names, name), append(contents, content)
		}
		if strings.Contains(strings.Join(contents, "\n"), "hunter2") {
			t.Fatalf("a secret was retained: %v", everything)
		}
		text := strings.Join(contents, "\n")
		if w.live()["world/level.dat"] != "application data" || w.live()["plain.yml"] != "plain" {
			t.Fatalf("live = %v", w.live())
		}
		if !strings.Contains(text, "written by an operator") || !strings.Contains(text, "edited plain") {
			t.Fatalf("other backups were erased: %v", names)
		}
		if _, err := os.Stat(filepath.Join(w.directory, StateDirectory, statePath)); !os.IsNotExist(err) {
			t.Fatalf("state record: %v", err)
		}
	}

	w, steps := prepare(), 0
	engine := w.open(crashAt(1<<30, &steps))
	steps = 0
	check(t, engine.Purge())
	check(t, engine.Close())
	verify(w)
	for step := 1; step <= steps; step++ {
		w, seen := prepare(), 0
		engine := w.open(nil)
		engine.files.hook, engine.state.hook = crashAt(step, &seen), crashAt(step, &seen)
		if engine.Purge() == nil {
			t.Fatalf("step %d was not interrupted", step)
		}
		check(t, engine.Close())
		engine = w.open(nil)
		check(t, engine.Purge())
		check(t, engine.Purge())
		check(t, engine.Close())
		verify(w)
	}
	t.Logf("interrupted at %d steps", steps)
}

func TestPurgeWithDamagedRecordsStillErasesSecrets(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	w.deploy(engine, "r1", map[string]string{"app.yml": "${password}"})
	w.write("app.yml", "edited hunter2")
	w.deploy(engine, "r2", map[string]string{"app.yml": "again ${password}"})
	check(t, os.WriteFile(filepath.Join(w.directory, StateDirectory, statePath), []byte("{"), 0o600))
	check(t, engine.Purge())
	check(t, engine.Close())
	if left := snapshot(t, w.directory); len(left) != 0 {
		t.Fatalf("left = %v", left)
	}
}
