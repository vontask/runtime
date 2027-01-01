package loop_test

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// review makes publications of the application need an approval from somebody other than an author.
func (f *fixture) review(t *testing.T) {
	t.Helper()

	expect[any](t, f.root, 201, post, f.prefix+"/policies", object{"kind": "publication", "scopeId": f.app, "settings": object{
		"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false,
	}})
}

func (f *fixture) proposal(change generated.LoopChange) string {
	return f.prefix + "/proposals/" + change.ProposalID.String()
}

// fail waits until a reconciliation did not succeed.
func (f *fixture) fail(t *testing.T) {
	t.Helper()

	for range 200 {
		if query[int](t, f, "SELECT coalesce(max(attempts), 0) FROM loop_targets") > 0 {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatal("no reconciliation failed")
}

// The same edit on several instances is one change. Different edits are for a person to choose from.
func TestInstancesAgreeOrDiverge(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	first, second := f.edit(t, 0, "notes.txt", "same\n"), f.edit(t, 1, "notes.txt", "same\n")

	f.decide(t, f.root, "retry", first.ID, second.ID)
	f.policy(t, generated.LoopDirect)

	// Both lose most of the file, which is not what this test is about.
	for _, verdict := range f.decide(t, f.root, "publish", first.ID, second.ID) {
		if !verdict.Accepted {
			t.Fatalf("verdict %+v", *verdict.Message)
		}
	}

	found := f.reach(t, second.ID, generated.LoopPublished, "")

	if f.revisions(t) != 1 || found.Instances == nil || !slices.Contains(*found.Instances, f.instances[0]) {
		t.Errorf("%d revisions, change %+v", f.revisions(t), found)
	}

	f.build(t)
	f.policy(t, generated.LoopObserve)

	first, second = f.edit(t, 0, "notes.txt", "left\n"), f.edit(t, 1, "notes.txt", "right\n")

	f.policy(t, generated.LoopDirect)
	f.reach(t, first.ID, generated.LoopConflict, "instances_diverge")
	f.reach(t, second.ID, generated.LoopConflict, "instances_diverge")

	for _, verdict := range f.decide(t, f.root, "publish", first.ID, second.ID) {
		if verdict.Accepted || *verdict.Code != "instances_diverge" {
			t.Errorf("verdict %+v", verdict)
		}
	}

	if verdict := f.decide(t, f.root, "publish", second.ID)[0]; !verdict.Accepted || verdict.Revision == nil {
		t.Fatalf("verdict %+v", verdict)
	}

	if files := f.build(t); files["notes.txt"] != "right\n" {
		t.Errorf("published %q", files["notes.txt"])
	}
}

const edited = "one\ntwo\nlive\nfour\nfive\n"

// What an approval policy asks for holds for Loop as well, and the person behind an edit counts as its author.
func TestApprovalPolicyTurnsPublicationIntoProposal(t *testing.T) {
	f := newFixture(t)

	ada, ben := f.member(t, "ada", "admin", f.base, nil), f.member(t, "ben", "admin", f.base, nil)

	f.review(t)
	f.policy(t, generated.LoopDirect)

	observed := f.observation(t, f.instances[0], map[string]string{"notes.txt": edited})
	observed.Changes[0].Origin = protocol.Origin{Kind: "session", SessionID: f.session(t, ada, 0)}

	f.report(t, observed)
	f.pass(t)

	change := f.reach(t, f.latest(t, 0, "notes.txt").ID, generated.LoopProposed, "")

	if change.Origin.Kind != generated.LoopOriginSession || *change.Origin.Actor.ID != ada.id {
		t.Errorf("origin %+v", change.Origin)
	}

	proposal := f.proposal(change)

	// More changes join the open proposal.
	other := f.edit(t, 0, "config.yml", replace(inherited, "motd: hi", "motd: live"))
	other = f.reach(t, other.ID, generated.LoopProposed, "")

	if *other.ProposalID != *change.ProposalID || query[int](t, f, "SELECT count(*) FROM proposals") != 1 {
		t.Errorf("proposals %s and %s", other.ProposalID, change.ProposalID)
	}

	// Looking at the target again changes nothing, although the policy first tries to publish without approval.
	f.touch(t)
	f.settled(t)

	draft := query[uuid.UUID](t, f, "SELECT draft_id FROM proposals WHERE id = $1", *change.ProposalID)

	for _, id := range []uuid.UUID{change.ID, other.ID} {
		if found := f.change(t, id); found.State != generated.LoopProposed || found.DraftID == nil || *found.DraftID != draft {
			t.Fatalf("change %s is %s in draft %v, want proposed in %s", found.Path, found.State, found.DraftID, draft)
		}
	}

	readiness := expect[generated.Proposal](t, ada, 200, get, proposal, nil).Readiness
	digests := object{"content": *readiness.Content, "impact": *readiness.Impact}

	refuse(t, ada, "approval_not_counted", post, proposal+"/approve", digests)
	expect[any](t, ben, 200, post, proposal+"/approve", digests)
	expect[any](t, ben, 200, post, proposal+"/publish", nil)

	published := f.reach(t, change.ID, generated.LoopPublished, "")

	f.reach(t, other.ID, generated.LoopPublished, "")

	if files := f.build(t); files["notes.txt"] != edited {
		t.Errorf("published %q", files["notes.txt"])
	}

	if published.DraftID == nil {
		t.Fatalf("the published change names no draft: %+v", published)
	}

	provenance := query[string](t, f, "SELECT provenance::text FROM drafts WHERE id = $1", *published.DraftID)

	for _, part := range []string{f.instances[0].String(), "notes.txt", "config.yml"} {
		if !strings.Contains(provenance, part) {
			t.Errorf("provenance %s lacks %s", provenance, part)
		}
	}
}

// A rejected change is not proposed again until its content or something it depends on changes.
func TestRejectionEndsAProposal(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal)

	change := f.reach(t, f.edit(t, 0, "notes.txt", edited).ID, generated.LoopProposed, "")

	expect[any](t, f.root, 200, post, f.proposal(change)+"/reject", object{"comment": "Not like this"})
	f.reach(t, change.ID, generated.LoopRejected, "proposal_rejected")
	f.touch(t)
	f.settled(t)

	if found := f.change(t, change.ID); found.State != generated.LoopRejected {
		t.Errorf("change %+v", found)
	}

	next := f.reach(t, f.edit(t, 0, "notes.txt", edited+"six\n").ID, generated.LoopProposed, "")

	if *next.ProposalID == *change.ProposalID {
		t.Error("the closed proposal was used again")
	}

	// The live file went back to its release, so nothing is left to review.
	settled := f.observation(t, f.instances[0], nil)
	settled.Settled = []string{"notes.txt"}

	f.report(t, settled)
	f.settled(t)

	if state := query[string](t, f, "SELECT state FROM proposals WHERE id = $1", *next.ProposalID); state != "cancelled" {
		t.Errorf("proposal %s", state)
	}
}

// An invalid change waits with its reason while the others go on, and is looked at again once the source allows it.
func TestInvalidChangeWaitsAlone(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, object{
		"scopeId": f.app, "kind": "file", "path": "template.txt", "file": object{"text": "plain\n", "template": true},
	})
	f.build(t)
	f.policy(t, generated.LoopDirect)

	invalid := f.edit(t, 0, "template.txt", "${greeting}\n")
	valid := f.edit(t, 0, "notes.txt", edited)

	f.reach(t, invalid.ID, generated.LoopHeld, "validation_failed")
	f.reach(t, valid.ID, generated.LoopPublished, "")
	f.settled(t)

	records := query[int](t, f, "SELECT count(*) FROM loop_events WHERE change_id = $1", invalid.ID)

	f.touch(t)
	f.settled(t)

	if again := query[int](t, f, "SELECT count(*) FROM loop_events WHERE change_id = $1", invalid.ID); again != records {
		t.Errorf("%d events, then %d", records, again)
	}

	f.publish(t, f.root, object{"scopeId": f.app, "kind": "variable", "path": "greeting", "variable": object{"literal": "hi"}})
	f.reach(t, invalid.ID, generated.LoopPublished, "")
}

// A deleted file removes the application's own override first, and hides an inherited one for this application only.
// Neither happens without a person.
func TestDeletionIsProposedForTheApplication(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "file", "path": "notes.txt", "file": object{"text": "own\n"},
	})
	f.build(t)
	f.policy(t, generated.LoopDirect)

	remove := func() {
		f.report(t, f.absent(t, 0, "notes.txt"))
		f.pass(t)

		change := f.reach(t, f.latest(t, 0, "notes.txt").ID, generated.LoopProposed, "")

		expect[any](t, f.root, 200, post, f.proposal(change)+"/publish", nil)
		f.reach(t, change.ID, generated.LoopPublished, "")
	}

	remove()

	if files := f.build(t); !strings.HasPrefix(files["notes.txt"], "one\n") {
		t.Fatalf("resolved %q", files["notes.txt"])
	}

	// The agent reports it again against the new release, or first that it is back.
	settled := f.observation(t, f.instances[0], nil)
	settled.Settled = []string{"notes.txt"}

	f.report(t, settled)
	remove()

	if _, exists := f.build(t)["notes.txt"]; exists {
		t.Error("the file is still there")
	}

	if own := f.entry(t, "notes.txt", &f.preview); own != "exclusion" {
		t.Errorf("entry %s", own)
	}
}

// Losing most of a file is not an edit that Loop repeats by itself.
func TestDestructiveEditNeedsAPerson(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	change := f.reach(t, f.edit(t, 0, "config.yml", "motd: hi\n").ID, generated.LoopHeld, "destructive")

	if verdict := f.decide(t, f.root, "publish", change.ID)[0]; !verdict.Accepted {
		t.Fatalf("verdict %+v", *verdict.Message)
	}

	if files := f.build(t); strings.Contains(files["config.yml"], "limits") {
		t.Errorf("resolved %s", files["config.yml"])
	}
}

// A server that stops at any point leaves something that another one completes, once.
func TestInterruptedPublicationCompletes(t *testing.T) {
	f := newFixture(t)

	f.execute(t, `CREATE FUNCTION interrupt() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'interrupted'; END $$`)
	f.execute(t, "CREATE TRIGGER interrupt BEFORE INSERT ON revisions FOR EACH ROW EXECUTE FUNCTION interrupt()")
	f.policy(t, generated.LoopDirect)

	change := f.edit(t, 0, "notes.txt", edited)

	f.fail(t)

	const count = "SELECT count(*) FROM drafts WHERE loop_application_id = $1"

	if drafts := query[int](t, f, count+" AND state = 'open'", f.app); drafts != 1 {
		t.Fatalf("%d drafts after the interruption", drafts)
	}

	// A claim of a server that is gone ends by itself.
	f.execute(t, "DROP TRIGGER interrupt ON revisions")
	f.execute(t, "UPDATE loop_targets SET claim_id = gen_random_uuid(), claimed_until = now() - interval '1 second'")
	f.touch(t)

	published := f.reach(t, change.ID, generated.LoopPublished, "")

	f.settled(t)

	// The server may also have stopped before it noted that it had published.
	f.execute(t, `UPDATE loop_changes SET state = 'pending', revision = NULL, ruling = NULL, published_at = NULL
		WHERE id = $1`, change.ID)
	f.touch(t)

	if again := f.reach(t, change.ID, generated.LoopPublished, ""); *again.Revision != *published.Revision {
		t.Errorf("revision %d, then %d", *published.Revision, *again.Revision)
	}

	if drafts := query[int](t, f, count, f.app); drafts != 1 || f.revisions(t) != 1 {
		t.Errorf("%d drafts, %d revisions", drafts, f.revisions(t))
	}
}

// Policy that changes between preparing a revision and publishing it stops the publication.
func TestPolicyIsCheckedWhilePublishing(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)
	f.execute(t, `CREATE FUNCTION withdraw() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN UPDATE policies SET deleted_at = now() WHERE kind = 'loop'; RETURN NULL; END $$`)
	f.execute(t, `CREATE TRIGGER withdraw AFTER UPDATE ON loop_changes FOR EACH ROW
		WHEN (NEW.draft_id IS NOT NULL AND OLD.draft_id IS NULL) EXECUTE FUNCTION withdraw()`)

	change := f.edit(t, 0, "notes.txt", edited)

	f.fail(t)
	f.touch(t)
	f.reach(t, change.ID, generated.LoopObserved, "")

	if f.revisions(t) != 0 {
		t.Errorf("%d revisions", f.revisions(t))
	}
}

// Two servers and a person who publish at once neither lose a change nor publish one twice.
func TestServersAndPeoplePublishTogether(t *testing.T) {
	f := newFixture(t)

	controltest.Join(t, f.control, pollLoop)
	f.policy(t, generated.LoopDirect)

	paths := []string{"a.txt", "b.txt", "c.txt"}

	for _, path := range paths {
		f.publish(t, f.root, file(f.base, path, "source\n"))
	}

	f.build(t)

	drafts := []string{}

	for index := range 4 {
		drafts = append(drafts, f.draft(t, f.root, file(f.app, "mine.txt", strconv.Itoa(index))))
	}

	var work sync.WaitGroup

	work.Go(func() {
		for _, draft := range drafts {
			f.root.Send(t, post, draft+"/publish", object{})
		}
	})

	changes := []uuid.UUID{}

	for _, path := range paths {
		changes = append(changes, f.edit(t, 0, path, "live\n").ID)
	}

	work.Wait()

	for _, change := range changes {
		f.reach(t, change, generated.LoopPublished, "")
	}

	files := f.build(t)

	for _, path := range paths {
		if files[path] != "live\n" {
			t.Errorf("%s is %q", path, files[path])
		}
	}

	if files["mine.txt"] == "" {
		t.Error("the person's publication is gone")
	}

	if found := query[int](t, f, `SELECT count(*) FROM (SELECT change_id FROM loop_events WHERE state = 'published'
		GROUP BY change_id HAVING count(*) > 1) repeated`); found > 0 {
		t.Errorf("%d changes were published twice", found)
	}
}

// A source that already holds the change gets no revision.
func TestEqualSourceConverges(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	change := f.edit(t, 0, "notes.txt", edited)

	f.publish(t, f.root, file(f.app, "notes.txt", edited))
	f.policy(t, generated.LoopDirect)

	if found := f.reach(t, change.ID, generated.LoopPublished, ""); found.Revision == nil || f.revisions(t) != 0 {
		t.Errorf("change %+v, %d revisions", found, f.revisions(t))
	}
}

// Rules for one instance or some paths apply to nothing else, and a policy of the environment limits what Loop writes
// for all of them.
func TestPolicyDecidesByPlace(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)
	f.except(t, generated.LoopDirect, func(added *policy) { added.pattern = "*.txt" })

	outside := f.edit(t, 0, "config.yml", replace(inherited, "motd: hi", "motd: live"))
	inside := f.edit(t, 0, "notes.txt", edited)

	f.reach(t, inside.ID, generated.LoopPublished, "")
	f.settled(t)

	if found := f.change(t, outside.ID); found.State != generated.LoopObserved {
		t.Errorf("change %+v", found)
	}

	f.build(t)
	f.policy(t, generated.LoopObserve)
	f.except(t, generated.LoopDirect, func(added *policy) { added.instance = f.instances[1] })

	mine := f.edit(t, 1, "notes.txt", edited+"six\n")

	f.reach(t, mine.ID, generated.LoopPublished, "")
}
