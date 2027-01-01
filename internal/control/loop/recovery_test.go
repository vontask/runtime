package loop_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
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

	f.reach(t, change, generated.LoopProposed, "")
	f.become(t, 0, stray, generated.AdoptionProposed, "")
	f.settled(t)

	if found := f.change(t, change); found.DraftID == nil || *found.DraftID != draft || found.ProposalID == nil {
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

// partial reports an edit of one file with two credentials, both of which stay on the machine, and an ordinary key.
func (f *fixture) partial(t *testing.T) generated.LoopChange {
	t.Helper()

	operations := strings.NewReplacer("ONE", "${config.mail.password}", "TWO", "${config.token}").Replace(
		`{"op":"set","path":["mail"],"value":{"password":"ONE"}},{"op":"set","path":["motd"],"value":"live"},` +
			`{"op":"set","path":["token"],"value":"TWO"}`)

	return f.observe(t, 0, protocol.Change{
		Path: "config.yml", Form: protocol.FormPatch, Template: true,
		Patch: json.RawMessage(`{"operations":[` + operations + `]}`),
		Findings: []protocol.Finding{
			{Kind: "name", Confidence: "likely", Key: []string{"mail", "password"}, Reference: "config.mail.password", Line: 1},
			{Kind: "name", Confidence: "likely", Key: []string{"token"}, Reference: "config.token", Line: 2},
		},
	})
}

// interruptDecision makes a decision whose result no server can record in the changes.
func (f *fixture) interruptDecision(t *testing.T, state generated.LoopState, path string, body object) {
	t.Helper()

	f.settled(t)
	f.refuseUpdates(t, "loop_changes", "NEW.state = '"+string(state)+"'")

	if response := f.root.Send(t, post, f.prefix+path, body); response.Status != 500 {
		t.Fatalf("status %d: %s", response.Status, response.Body)
	}

	f.fail(t)
}

// The credentials that a person has not decided about stay open when the server stops after it published the rest.
func TestInterruptedPublicationKeepsCredentialsOpen(t *testing.T) {
	for _, mapped := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "credential"}[mapped], func(t *testing.T) {
			f := newFixture(t)

			f.policy(t, generated.LoopObserve)

			known := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
				object{"scopeId": f.app, "name": "known", "value": planted})
			change := f.partial(t)
			path, body := "/loop/decisions", object{"action": "publish", "changeIds": []uuid.UUID{change.ID}, "reason": "Because"}
			open := []string{"mail.password", "token"}

			if mapped {
				path, open = "/loop/credentials/decisions", []string{"token"}
				body = object{"action": "publish", "reason": "Because", "items": []object{
					pick(f.credentials(t, f.root, change.ID), 0, "map", object{"secretId": known.ID}),
				}}
			}

			f.interruptDecision(t, generated.LoopPublished, path, body)
			f.halt(t, "loop_changes")
			f.restart(t)

			for range 200 {
				if query[int](t, f, "SELECT count(*) FROM loop_events WHERE change_id = $1 AND state = 'published'", change.ID) > 0 {
					break
				}

				time.Sleep(50 * time.Millisecond)
			}

			f.settled(t)

			if found := f.change(t, change.ID); found.State == generated.LoopPublished {
				t.Fatal("the change is closed although a credential is undecided")
			}

			content := f.build(t)["config.yml"]

			if !strings.Contains(content, "motd: live") || strings.Contains(content, "token") ||
				strings.Contains(content, "password") != mapped {
				t.Errorf("content %s", content)
			}

			if f.stages(t) != 0 || f.revisions(t) != 1 {
				t.Errorf("%d stages, %d revisions", f.stages(t), f.revisions(t))
			}

			// Each of them can still be decided about.
			list := f.credentials(t, f.root, change.ID)
			items := []object{}

			for index, item := range list.Items {
				if slices.Contains(open, strings.Join(item.Key, ".")) {
					items = append(items, pick(list, index, "map", object{"secretId": known.ID}))
				}
			}

			if len(items) != len(open) {
				t.Fatalf("%d credentials can be decided about, want %d", len(items), len(open))
			}

			f.answers(t, f.root, "done", "publish", items...)
			f.reach(t, change.ID, generated.LoopPublished, "")
			f.conceals(t, planted)
		})
	}
}

// A decision about a credential whose proposal was rejected before another server recorded it is not carried out again.
func TestRejectedDecisionIsNotRepeated(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	known := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": "known", "value": planted})
	change := f.credential(t, 0, "config.yml", login, "mail", "password")

	f.interruptDecision(t, generated.LoopProposed, "/loop/credentials/decisions", object{
		"action": "propose", "reason": "Because", "items": []object{
			pick(f.credentials(t, f.root, change.ID), 0, "map", object{"secretId": known.ID}),
		},
	})

	proposal := query[uuid.UUID](t, f, "SELECT id FROM proposals")

	expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposal.String()+"/reject", object{"comment": "No"})
	f.halt(t, "loop_changes")
	f.restart(t)
	f.reach(t, change.ID, generated.LoopRejected, "proposal_rejected")
	f.settled(t)

	if count := query[int](t, f, "SELECT count(*) FROM proposals"); count != 1 {
		t.Errorf("%d proposals", count)
	}

	if outcome := f.concluded(t, change.ID); outcome.State != "done" || outcome.ProposalID == nil || *outcome.ProposalID != proposal {
		t.Errorf("outcome %+v", outcome)
	}

	if found := f.change(t, change.ID); found.State != generated.LoopRejected {
		t.Errorf("change %+v", found)
	}
}

// A draft that was written for a decision and never used ends with the recovery, unless its author has made it their own.
func TestUnusedDraftOfADecisionEnds(t *testing.T) {
	for _, adopted := range []bool{false, true} {
		t.Run(map[bool]string{false: "unused", true: "edited"}[adopted], func(t *testing.T) {
			f := newFixture(t)

			f.policy(t, generated.LoopObserve)

			change := f.edit(t, 0, "notes.txt", edited)

			f.settled(t)
			f.refuseUpdates(t, "drafts", "NEW.state IN ('published', 'discarded')")

			response := f.root.Send(t, post, f.prefix+"/loop/decisions",
				object{"action": "publish", "changeIds": []uuid.UUID{change.ID}, "reason": "Because"})

			if response.Status != 500 {
				t.Fatalf("status %d: %s", response.Status, response.Body)
			}

			draft := query[uuid.UUID](t, f, "SELECT draft_id FROM loop_changes WHERE id = $1", change.ID)
			want := "discarded"

			if adopted {
				want = "open"

				expect[any](t, f.root, 200, put, f.prefix+"/drafts/"+draft.String()+"/changes", file(f.app, "mine.txt", "mine\n"))
			}

			f.halt(t, "drafts")
			f.restart(t)
			f.settled(t)

			if state := query[string](t, f, "SELECT state FROM drafts WHERE id = $1", draft); state != want {
				t.Errorf("the draft is %s, want %s", state, want)
			}

			if found := f.change(t, change.ID); found.State != generated.LoopObserved || found.DraftID != nil {
				t.Errorf("change %+v", found)
			}

			// The change is free for another decision.
			if verdict := f.decide(t, f.root, "publish", change.ID)[0]; !verdict.Accepted {
				t.Errorf("verdict %+v", verdict)
			}
		})
	}
}
