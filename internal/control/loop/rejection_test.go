package loop_test

import (
	"context"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// during runs a step while a reconciliation has read the changes and is still comparing them with the source. That
// needs the configuration, which is locked until the step is done.
func (f *fixture) during(t *testing.T, step func()) {
	t.Helper()

	tx, err := f.control.Pool.Begin(t.Context())

	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()

	if _, err := tx.Exec(t.Context(), "LOCK TABLE entry_versions IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	f.touch(t)

	const waiting = "SELECT count(*) FROM pg_locks WHERE relation = 'entry_versions'::regclass AND NOT granted"

	for range 400 {
		if query[int](t, f, waiting) > 0 {
			step()

			return
		}

		time.Sleep(25 * time.Millisecond)
	}

	t.Fatal("no reconciliation compared the change")
}

// The rejection used to be overtaken. Loop proposed the same draft again, so the live file was never restored.
func TestRejectionDuringReconciliationIsKept(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal)

	change := f.reach(t, f.edit(t, 0, "notes.txt", edited).ID, generated.LoopProposed, "")

	f.settled(t)
	f.during(t, func() {
		expect[any](t, f.root, 200, post, f.proposal(change)+"/reject", object{"comment": "Not like this"})
	})
	f.reach(t, change.ID, generated.LoopRejected, "proposal_rejected")
	f.settled(t)

	if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 {
		t.Errorf("the rejected change has %d proposals", count)
	}
}

// The same holds for a new file that Loop proposed to adopt.
func TestRejectionOfAFileDuringReconciliationIsKept(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal, adopting())
	f.discover(t, 0, fresh("a.yml", "a: 1\n"))
	f.become(t, 0, "a.yml", generated.AdoptionProposed, "")
	f.settled(t)

	proposal := query[string](t, f, "SELECT id::text FROM proposals")

	f.during(t, func() {
		expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposal+"/reject", object{"comment": "No"})
	})
	f.become(t, 0, "a.yml", generated.AdoptionRejected, "proposal_rejected")
	f.settled(t)

	if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 {
		t.Errorf("the rejected file has %d proposals", count)
	}
}
