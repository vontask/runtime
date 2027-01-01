package loop_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// refuseUpdates makes the database refuse updates of a table that meet a condition, so that the transaction with them is lost
// while everything that was committed before it stays. The condition can name the rows OLD and NEW.
func (f *fixture) refuseUpdates(t *testing.T, table, condition string) {
	t.Helper()

	f.execute(t, `CREATE FUNCTION interrupt_`+table+`() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN IF `+condition+` THEN RAISE EXCEPTION 'interrupted'; END IF; RETURN NEW; END $$`)
	f.execute(t, "CREATE TRIGGER interrupt BEFORE UPDATE ON "+table+
		" FOR EACH ROW EXECUTE FUNCTION interrupt_"+table+"()")
}

// halt ends the server as a crash in the middle of a reconciliation does: its claim stays, and expires later.
func (f *fixture) halt(t *testing.T, tables ...string) {
	t.Helper()

	f.control.Stop()

	for _, table := range tables {
		f.execute(t, "DROP TRIGGER interrupt ON "+table)
	}

	f.execute(t, `UPDATE loop_targets SET attempts = 0, due_at = now(), claim_id = gen_random_uuid(),
		claimed_until = now() - interval '1 second'`)
}

// restart starts a new server on the same database and sends later requests to it.
func (f *fixture) restart(t *testing.T, people ...*person) {
	t.Helper()

	f.control = controltest.Join(t, f.control, pollLoop)
	f.agent.url = f.control.URL

	for _, caller := range append(people, f.root) {
		caller.URL, caller.Origin = f.control.URL, f.control.URL
	}
}

const stray = "plugins/new.yml"

// underReview returns an edit and a discovered file that one open proposal holds, while policy asks for direct
// publication and an approval.
func (f *fixture) underReview(t *testing.T) (generated.LoopChange, uuid.UUID) {
	t.Helper()

	f.review(t)
	f.policy(t, generated.LoopObserve)

	edit := f.edit(t, 0, "notes.txt", edited)

	f.discover(t, 0, fresh(stray, "a: 1\n"))
	f.policy(t, generated.LoopDirect, adopting("plugins/**"))

	change := f.reach(t, edit.ID, generated.LoopProposed, "")

	f.become(t, 0, stray, generated.AdoptionProposed, "")
	f.settled(t)

	if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 {
		t.Fatalf("%d proposals", count)
	}

	return change, query[uuid.UUID](t, f, "SELECT draft_id FROM proposals WHERE id = $1", *change.ProposalID)
}

// attached checks that the proposal's draft holds the edit and the file.
func (f *fixture) attached(t *testing.T, change, draft uuid.UUID) {
	t.Helper()

	found := f.reach(t, change, generated.LoopProposed, "")

	f.become(t, 0, stray, generated.AdoptionProposed, "")
	f.settled(t)

	if found = f.change(t, change); found.DraftID == nil || *found.DraftID != draft || found.ProposalID == nil {
		t.Errorf("the edit is %s in draft %v of proposal %v, want draft %s", found.State, found.DraftID, found.ProposalID, draft)
	}

	if holder := query[uuid.UUID](t, f, "SELECT adoption_draft_id FROM discovery_files WHERE path = $1", stray); holder != draft {
		t.Errorf("the file is in draft %s, want %s", holder, draft)
	}
}

// interruptReturn stops the server after publication was refused and before the edit and the file are back in their
// proposal. What is stored is the same as after a stop anywhere between writing the open draft and that return.
func (f *fixture) interruptReturn(t *testing.T) {
	t.Helper()

	f.refuseUpdates(t, "loop_changes", `NEW.state = 'proposed' AND NEW.draft_id <> OLD.draft_id
		AND EXISTS (SELECT 1 FROM drafts d WHERE d.id = NEW.draft_id AND d.state <> 'open')`)
	f.refuseUpdates(t, "discovery_files", `NEW.adoption = 'proposed' AND NEW.adoption_draft_id <> OLD.adoption_draft_id
		AND EXISTS (SELECT 1 FROM drafts d WHERE d.id = NEW.adoption_draft_id AND d.state <> 'open')`)
	f.touch(t)
	f.fail(t)

	if moved := query[int](t, f, `SELECT count(*) FROM loop_changes c JOIN drafts d ON d.id = c.draft_id
		WHERE c.state = 'proposed' AND d.state = 'open'`); moved != 1 {
		t.Fatalf("%d edits were interrupted", moved)
	}

	if moved := query[int](t, f, `SELECT count(*) FROM discovery_files f JOIN drafts d ON d.id = f.adoption_draft_id
		WHERE f.adoption = 'proposed' AND d.state = 'open'`); moved != 1 {
		t.Fatalf("%d files were interrupted", moved)
	}
}

// A server that stops between the refusal of a publication and the return of its content leaves that content to its
// proposal, whatever somebody decides about it before another server starts.
func TestInterruptedReturnReachesItsProposal(t *testing.T) {
	approve := func(t *testing.T, caller *person, proposal string) {
		readiness := expect[generated.Proposal](t, caller, 200, get, proposal, nil).Readiness

		expect[any](t, caller, 200, post, proposal+"/approve", object{"content": *readiness.Content, "impact": *readiness.Impact})
	}

	t.Run("open", func(t *testing.T) {
		f := newFixture(t)
		ben := f.member(t, "ben", "admin", f.base, nil)
		change, draft := f.underReview(t)

		approve(t, ben, f.proposal(change))
		f.interruptReturn(t)
		f.halt(t, "loop_changes", "discovery_files")
		f.restart(t, ben)
		f.attached(t, change.ID, draft)

		if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 || f.revisions(t) != 0 {
			t.Errorf("%d proposals, %d revisions", count, f.revisions(t))
		}

		// The approval from before still counts.
		expect[any](t, ben, 200, post, f.proposal(change)+"/publish", nil)
		f.published(t, change.ID, draft)
	})

	t.Run("published", func(t *testing.T) {
		f := newFixture(t)
		ben := f.member(t, "ben", "admin", f.base, nil)
		change, draft := f.underReview(t)

		approve(t, ben, f.proposal(change))
		f.interruptReturn(t)
		expect[any](t, ben, 200, post, f.proposal(change)+"/publish", nil)
		f.halt(t, "loop_changes", "discovery_files")
		f.restart(t)
		f.published(t, change.ID, draft)
	})

	t.Run("rejected", func(t *testing.T) {
		f := newFixture(t)
		change, _ := f.underReview(t)

		f.interruptReturn(t)
		expect[any](t, f.root, 200, post, f.proposal(change)+"/reject", object{"comment": "No"})
		f.halt(t, "loop_changes", "discovery_files")
		f.restart(t)
		f.reach(t, change.ID, generated.LoopRejected, "proposal_rejected")
		f.become(t, 0, stray, generated.AdoptionRejected, "proposal_rejected")
		f.settled(t)

		if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 || f.revisions(t) != 0 {
			t.Errorf("%d proposals, %d revisions", count, f.revisions(t))
		}
	})
}

// published checks that the edit and the file count as published with a draft, once.
func (f *fixture) published(t *testing.T, change, draft uuid.UUID) {
	t.Helper()

	found := f.reach(t, change, generated.LoopPublished, "")

	f.become(t, 0, stray, generated.AdoptionPublished, "")
	f.settled(t)

	if found.DraftID == nil || *found.DraftID != draft {
		t.Errorf("the edit was published with draft %v, want %s", found.DraftID, draft)
	}

	if records := query[int](t, f, "SELECT count(*) FROM loop_events WHERE change_id = $1 AND state = 'published'",
		change); records != 1 {
		t.Errorf("the edit was published %d times", records)
	}

	if files := f.build(t); files["notes.txt"] != edited || files[stray] != "a: 1\n" {
		t.Errorf("published %q and %q", files["notes.txt"], files[stray])
	}
}

// A publication that fails for a moment after the approval policy was lifted does not loosen what the proposal holds, and
// nothing is published once the policy is back.
func TestFailedPublicationKeepsItsProposal(t *testing.T) {
	f := newFixture(t)
	change, draft := f.underReview(t)

	f.execute(t, `CREATE FUNCTION interrupt() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'interrupted'; END $$`)
	f.execute(t, "CREATE TRIGGER interrupt BEFORE INSERT ON revisions FOR EACH ROW EXECUTE FUNCTION interrupt()")

	gate := query[uuid.UUID](t, f, "SELECT id FROM policies WHERE kind = 'publication' AND deleted_at IS NULL")

	expect[any](t, f.root, 204, "DELETE", f.prefix+"/policies/"+gate.String(), nil)
	f.fail(t)
	f.review(t)
	f.execute(t, "DROP TRIGGER interrupt ON revisions")
	f.touch(t)
	f.settled(t)
	f.attached(t, change.ID, draft)

	if f.revisions(t) != 0 {
		t.Errorf("%d revisions", f.revisions(t))
	}
}

// Earlier versions forgot after such a stop that the content was proposed. Two servers that start at once repair it, and
// the proposal stays as it was reviewed.
func TestStrandedChangesReturnToTheirProposal(t *testing.T) {
	for name, holder := range map[string]string{"in the open draft": "d.id", "in no draft": "NULL"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change, draft := f.underReview(t)

			f.touch(t)
			f.settled(t)
			f.control.Stop()

			f.execute(t, `UPDATE loop_changes c SET state = 'pending', proposal_id = NULL, ruling = NULL,
				draft_id = `+holder+` FROM drafts d WHERE d.loop_application_id = $1 AND d.state = 'open'`, f.app)
			f.execute(t, `UPDATE discovery_files f SET adoption = 'waiting', adoption_draft_id = `+holder+`
				FROM drafts d WHERE d.loop_application_id = $1 AND d.state = 'open' AND f.path = $2`, f.app, stray)

			if due := query[int](t, f, "SELECT count(*) FROM loop_targets WHERE due_at IS NOT NULL"); due != 0 {
				t.Fatalf("%d targets are due", due)
			}

			updated := query[time.Time](t, f, "SELECT updated_at FROM drafts WHERE id = $1", draft)

			controltest.Join(t, f.control, pollLoop)
			f.restart(t)
			f.attached(t, change.ID, draft)

			if after := query[time.Time](t, f, "SELECT updated_at FROM drafts WHERE id = $1", draft); !after.Equal(updated) {
				t.Error("the draft under review was written again")
			}

			if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 || f.revisions(t) != 0 {
				t.Errorf("%d proposals, %d revisions", count, f.revisions(t))
			}
		})
	}
}

// A person's decision that a server did not finish is completed by another one, although nothing made the target due.
func TestInterruptedDecisionCompletes(t *testing.T) {
	for _, state := range []generated.LoopState{generated.LoopProposed, generated.LoopPublished} {
		t.Run(string(state), func(t *testing.T) {
			f := newFixture(t)

			f.policy(t, generated.LoopObserve)

			change := f.edit(t, 0, "notes.txt", edited)

			f.settled(t)

			action := "propose"

			if state == generated.LoopPublished {
				action = "publish"

				// A change that somebody keeps can be published later all the same.
				f.decide(t, f.root, "keep", change.ID)
				f.settled(t)
			}

			f.refuseUpdates(t, "loop_changes", "NEW.state = '"+string(state)+"'")

			response := f.root.Send(t, post, f.prefix+"/loop/decisions",
				object{"action": action, "changeIds": []uuid.UUID{change.ID}, "reason": "Because"})

			if response.Status != 500 {
				t.Fatalf("status %d: %s", response.Status, response.Body)
			}

			f.halt(t, "loop_changes")
			f.execute(t, `UPDATE loop_targets SET due_at = NULL,
				revision = (SELECT revision FROM workspaces WHERE id = workspace_id)`)
			f.restart(t)

			if found := f.reach(t, change.ID, state, ""); found.DraftID == nil {
				t.Errorf("change %+v", found)
			}

			f.settled(t)
		})
	}
}

// When one change keeps a publication from succeeding, the others are published one after another. None counts as
// published with the draft of another, whether the fault is found while the draft is written or only when it is published.
func TestSeparatePublicationsRecordTheirOwn(t *testing.T) {
	for name, late := range map[string]bool{"fault in the draft": false, "fault at publication": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)

			f.publish(t, f.root, file(f.base, "zeta.txt", "one\ntwo\nthree\n"))
			f.build(t)
			f.policy(t, generated.LoopObserve)
			f.report(t, f.observation(t, f.instances[0], map[string]string{
				"config.yml": replace(inherited, "motd: hi", "motd: live"), "notes.txt": edited, "zeta.txt": "one\nlive\nthree\n",
			}))
			f.pass(t)
			f.settled(t)
			f.detection(t, f.app, false, object{
				"pattern": "config.yml", "key": []string{"motd"}, "treatment": "secret", "reason": "A code",
			})

			if late {
				f.execute(t, "UPDATE policies SET deleted_at = now() WHERE kind = 'detection'")
				f.execute(t, `CREATE FUNCTION forbid() RETURNS trigger LANGUAGE plpgsql AS
					$$ BEGIN UPDATE policies SET deleted_at = NULL WHERE kind = 'detection'; RETURN NULL; END $$`)
				f.execute(t, `CREATE TRIGGER forbid AFTER UPDATE ON loop_changes FOR EACH ROW
					WHEN (NEW.draft_id IS NOT NULL AND OLD.draft_id IS NULL) EXECUTE FUNCTION forbid()`)
			}

			f.policy(t, generated.LoopDirect)
			f.reach(t, f.latest(t, 0, "config.yml").ID, generated.LoopHeld, "credentials_detected")
			f.reach(t, f.latest(t, 0, "notes.txt").ID, generated.LoopPublished, "")
			f.reach(t, f.latest(t, 0, "zeta.txt").ID, generated.LoopPublished, "")

			if files := f.build(t); files["notes.txt"] != edited || files["zeta.txt"] != "one\nlive\nthree\n" {
				t.Errorf("published %q and %q", files["notes.txt"], files["zeta.txt"])
			}
		})
	}
}

// A proposal may stay open for longer than the history of replaced content counts.
func TestOldProposalIsRecorded(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal)

	change := f.reach(t, f.edit(t, 0, "notes.txt", edited).ID, generated.LoopProposed, "")

	f.execute(t, "UPDATE loop_changes SET updated_at = now() - interval '31 days'")
	expect[any](t, f.root, 200, post, f.proposal(change)+"/publish", nil)
	f.reach(t, change.ID, generated.LoopPublished, "")
	f.settled(t)
}

// Replaced content does not count as published when the proposal that held it was written again without it.
func TestReplacedContentLeavesTheProposal(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal)

	first := f.reach(t, f.edit(t, 0, "notes.txt", edited).ID, generated.LoopProposed, "")
	second := f.reach(t, f.edit(t, 0, "notes.txt", edited+"six\n").ID, generated.LoopProposed, "")

	f.settled(t)
	expect[any](t, f.root, 200, post, f.proposal(second)+"/publish", nil)
	f.reach(t, second.ID, generated.LoopPublished, "")
	f.settled(t)

	if found := f.change(t, first.ID); found.State != generated.LoopSuperseded {
		t.Errorf("the replaced change is %s", found.State)
	}
}
