package transfers

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestSlotsTakeTurnsAndKeepOneFree(t *testing.T) {
	slots := newSlots(2)
	busy, quiet, work := uuid.New(), uuid.New(), uuid.New()

	take := func(class int, workspace uuid.UUID) func() {
		t.Helper()

		release, err := slots.take(t.Context(), class, workspace, work)

		if err != nil {
			t.Fatal(err)
		}

		return release
	}

	first := take(3, busy)

	served := make(chan string, 3)
	releases := make(chan func(), 3)
	wait := func(name string, workspace uuid.UUID) {
		waiting := &ticket{class: 3, workspace: workspace, work: uuid.New(), granted: make(chan struct{})}

		slots.mutex.Lock()
		slots.waiting = append(slots.waiting, waiting)
		slots.grant()
		slots.mutex.Unlock()

		go func() {
			<-waiting.granted
			served <- name
			releases <- slots.release
		}()
	}

	wait("busy", busy)
	wait("quiet", quiet)

	// The second place is free, but only a deployment gets it.
	select {
	case name := <-served:
		t.Fatalf("%s took the place that is kept for deployments", name)
	default:
	}

	urgent := take(0, busy)
	urgent()
	first()

	// The workspace that has had nothing so far goes first, although it asked last.
	if name := <-served; name != "quiet" {
		t.Fatalf("%s was served first", name)
	}

	(<-releases)()

	if name := <-served; name != "busy" {
		t.Fatalf("%s was served second", name)
	}

	(<-releases)()

	if slots.free != 2 || len(slots.waiting) != 0 {
		t.Fatalf("free = %d, waiting = %d", slots.free, len(slots.waiting))
	}

	ctx, cancel := context.WithCancel(t.Context())
	held := take(3, busy)

	cancel()

	if _, err := slots.take(ctx, 3, busy, work); err == nil {
		t.Fatal("a cancelled request got a place")
	}

	held()

	if slots.free != 2 || len(slots.waiting) != 0 {
		t.Fatalf("a cancelled request left free = %d, waiting = %d", slots.free, len(slots.waiting))
	}
}
