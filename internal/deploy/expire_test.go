package deploy

import (
	"strings"
	"testing"
	"time"
)

func TestStaleRenderedContentIsErased(t *testing.T) {
	w := newWorld(t)
	w.write("adopted.yml", "written by an operator")
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "r1", map[string]string{"app.yml": "a ${password}", "plain.yml": "plain"})
	check(t, engine.Confirm())
	w.write("app.yml", "edited hunter2")
	w.write("plain.yml", "edited plain")
	w.deploy(engine, "r2", map[string]string{"app.yml": "b ${password}", "plain.yml": "plain"})
	check(t, engine.Confirm())
	middle := w.now.Add(time.Millisecond)
	w.write("app.yml", "edited later hunter2")
	w.deploy(engine, "r3", map[string]string{"app.yml": "c ${password}", "adopted.yml": "d ${password}"})

	stale, err := engine.Stale(middle)
	check(t, err)
	// The first tree, and the backup its replacement made. The second release is what a rollback needs.
	if len(stale) != 2 || !strings.HasPrefix(stale[0], treesPath) || !strings.HasSuffix(stale[1], "app.yml") {
		t.Fatalf("stale = %v", stale)
	}
	check(t, engine.Discard(stale))
	check(t, engine.Discard(stale))
	stale, err = engine.Stale(w.now.Add(time.Hour))
	check(t, err)
	if len(stale) != 1 || !strings.HasSuffix(stale[0], "app.yml") {
		t.Fatalf("stale = %v", stale)
	}
	check(t, engine.Discard(stale))
	text := ""
	for name, content := range snapshot(t, w.directory) {
		if strings.Contains(name, "backups/") {
			text += content + "\n"
		}
	}
	if strings.Contains(text, "hunter2") || !strings.Contains(text, "edited plain") || !strings.Contains(text, "written by an operator") {
		t.Fatalf("backups = %s", text)
	}
	if _, err := engine.Rollback(); err != nil {
		t.Fatal(err)
	}
	if live := w.live(); live["app.yml"] != "b hunter2" || live["adopted.yml"] != "written by an operator" {
		t.Fatalf("live = %v", live)
	}
}

func TestNothingIsStaleDuringAPromotion(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "r1", map[string]string{"app.yml": "a ${password}"})
	w.deploy(engine, "r2", map[string]string{"app.yml": "b ${password}"})
	tree, err := engine.Prepare(t.Context(), w.pack(map[string]string{"app.yml": "c ${password}"}))
	check(t, err)
	fail := func(step string) error {
		if pending, _ := engine.Pending(); pending && strings.Contains(step, journalPath) {
			return errCrash
		}

		return nil
	}
	engine.state.hook = fail
	if _, err := engine.Promote(tree, "r3"); err == nil {
		t.Fatal("the promotion was not interrupted")
	}
	engine.state.hook = nil
	stale, err := engine.Stale(w.now.Add(time.Hour))
	if err != nil || len(stale) != 0 {
		t.Fatalf("stale = %v, %v", stale, err)
	}
}

func TestErasureSurvivesInterruptionAtEveryStep(t *testing.T) {
	for step, finished := 1, false; !finished; step++ {
		w := newWorld(t)
		w.populate()
		setup := w.open(nil)
		w.write("app.yml", "edited hunter2")
		w.deploy(setup, "two", newFiles)
		check(t, setup.Confirm())
		w.deploy(setup, "three", oldFiles)
		check(t, setup.Confirm())
		check(t, setup.Close())
		live := w.live()

		seen := 0
		engine := w.open(crashAt(step, &seen))
		stale, err := engine.Stale(w.now.Add(time.Hour))
		check(t, err)
		if len(stale) < 2 {
			t.Fatalf("stale = %v", stale)
		}
		finished = engine.Discard(stale) == nil
		check(t, engine.Close())

		engine = w.open(nil)
		if _, err := engine.Recover(); err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		stale, err = engine.Stale(w.now.Add(time.Hour))
		check(t, err)
		check(t, engine.Discard(stale))
		if stale, err = engine.Stale(w.now.Add(time.Hour)); err != nil || len(stale) != 0 {
			t.Fatalf("step %d: stale = %v, %v", step, stale, err)
		}
		tree, err := engine.Active()
		check(t, err)
		check(t, engine.verify(tree))
		expect(t, w.live(), live)
		check(t, engine.Close())
	}
}
