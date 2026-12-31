//go:build unix

package deploy

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestPipesAreNeverOpened(t *testing.T) {
	w := newWorld(t)
	engine := w.open(nil)
	defer engine.Close()
	w.deploy(engine, "one", map[string]string{"app.yml": "new ${password}"})
	check(t, os.Remove(w.locate("app.yml")))
	check(t, syscall.Mkfifo(w.locate("app.yml"), 0o600))
	done := make(chan struct{})
	go func() {
		defer close(done)
		findings, err := engine.Survey(nil)
		if err != nil || !findings[0].Special {
			t.Errorf("%+v %v", findings, err)
		}
		if _, err := engine.Restore([]string{"app.yml"}); !errors.Is(err, ErrObstructed) {
			t.Error(err)
		}
		// This is the race in which a pipe takes the place of a file after it was examined.
		if _, _, err := engine.files.open("app.yml"); !errors.Is(err, ErrChanged) {
			t.Error(err)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a pipe was opened")
	}
}
