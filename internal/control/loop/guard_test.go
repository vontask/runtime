package loop_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/protocol"

	"github.com/jackc/pgx/v5"
)

func (f *fixture) health(t *testing.T, instance, gone int, unmarked bool) {
	t.Helper()

	observed := f.observation(t, f.instances[instance], nil)
	observed.Missing = gone
	observed.Unmarked = unmarked

	f.report(t, observed)
}

func (f *fixture) target(t *testing.T) generated.LoopTarget {
	t.Helper()

	page := expect[generated.LoopTargetPage](t, f.root, 200, get, f.prefix+"/loop/targets?scopeId="+f.app.String(), nil)

	for _, target := range page.Items {
		if target.EnvironmentID == f.preview {
			return target
		}
	}

	t.Fatalf("targets %+v", page.Items)

	return generated.LoopTarget{}
}

func (f *fixture) resume(t *testing.T, once bool) generated.LoopReleaseVerdict {
	t.Helper()

	return expect[generated.LoopReleaseResult](t, f.root, 200, post, f.prefix+"/loop/releases", object{
		"targets": []object{{"applicationId": f.app, "environmentId": f.preview}}, "once": once, "reason": "Checked",
	}).Items[0]
}

// Losses in small steps add up to the last healthy state, and pending changes freeze with the target.
func TestLossesSuspendPublication(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopProposal)

	change := f.reach(t, f.edit(t, 0, "notes.txt", edited).ID, generated.LoopProposed, "")

	for gone := range 5 {
		f.health(t, 1, gone, false)
	}

	if f.target(t).Suspension != nil {
		t.Fatal("suspended by a routine loss")
	}

	f.health(t, 1, 5, false)

	suspension := f.target(t).Suspension

	if suspension == nil || suspension.Code != generated.LoopLost || suspension.Missing != 5 || suspension.Managed != 10 {
		t.Fatalf("suspension %+v", suspension)
	}

	f.reach(t, change.ID, generated.LoopHeld, "suspended")

	if state := query[string](t, f, "SELECT state FROM proposals WHERE id = $1", *change.ProposalID); state != "cancelled" {
		t.Errorf("proposal %s", state)
	}

	if verdict := f.decide(t, f.root, "publish", change.ID)[0]; verdict.Accepted || *verdict.Code != "loop_suspended" {
		t.Errorf("verdict %+v", verdict)
	}

	handler := loop.NewHandler(f.control.Pool, loop.Options{})
	decisions, err := handler.ListDecisions(t.Context(), f.control.Pool, f.agent.id)

	if lost := decisions[f.instances[1]]; lost.Missing != 5 || lost.Managed != 10 {
		t.Errorf("the agent is told of %d of %d files", lost.Missing, lost.Managed)
	}

	if err != nil || !decisions[f.instances[0]].Suspended {
		t.Errorf("decisions %+v, %v", decisions, err)
	}

	// Once keeps the damage on record, so the same report suspends again.
	if verdict := f.resume(t, true); !verdict.Accepted {
		t.Fatalf("release %+v", verdict)
	}

	f.reach(t, change.ID, generated.LoopProposed, "")
	f.health(t, 1, 5, false)

	if f.target(t).Suspension == nil {
		t.Error("the damage was forgotten")
	}

	if verdict := f.resume(t, false); !verdict.Accepted {
		t.Fatalf("release %+v", verdict)
	}

	f.health(t, 1, 5, false)

	if found := f.target(t).Suspension; found != nil {
		t.Errorf("suspended again: %+v", found)
	}

	if verdict := f.resume(t, false); verdict.Accepted || *verdict.Code != "not_suspended" {
		t.Errorf("verdict %+v", verdict)
	}
}

func TestVerifiedDeploymentEndsSuspension(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)
	f.health(t, 0, 0, true)

	if found := f.target(t).Suspension; found == nil || found.Code != generated.LoopUnmarked {
		t.Fatalf("suspension %+v", found)
	}

	deployment := expect[generated.Deployment](t, f.root, 201, post, f.prefix+"/deployments",
		object{"releaseId": f.release})

	f.execute(t, "UPDATE deployments SET state = 'succeeded', finished_at = now() WHERE id = $1", deployment.ID)
	f.touch(t)
	f.settled(t)

	if found := f.target(t).Suspension; found != nil {
		t.Errorf("still suspended: %+v", found)
	}
}

// churn reports a new value of one key and returns the state that it reached without waiting for the quiet time.
func (f *fixture) churn(t *testing.T, value string, session string) generated.LoopChange {
	t.Helper()

	observed := f.observation(t, f.instances[0], map[string]string{
		"config.yml": replace(inherited, "motd: hi", "motd: "+value),
	})

	if session != "" {
		observed.Changes[0].Origin = protocol.Origin{Kind: "session", SessionID: session}
	}

	f.report(t, observed)
	f.pass(t)
	f.settled(t)

	return f.latest(t, 0, "config.yml")
}

// A path that changes often slows down to its latest content and names its keys. Editing by a person never counts.
func TestFrequentChangesSlowDown(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, func(changed *policy) {
		changed.settings.Churn = &generated.LoopChurn{Changes: 3, WindowMinutes: 60, QuietMinutes: 30}
	})

	editor := f.session(t, f.root, 0)

	for index := range 5 {
		if found := f.churn(t, fmt.Sprintf("person%d", index), editor); found.State != generated.LoopPublished {
			t.Fatalf("edit of a person %+v", found)
		}
	}

	for index := range 3 {
		if found := f.churn(t, fmt.Sprintf("program%d", index), ""); found.State != generated.LoopPublished {
			t.Fatalf("change %d: %+v", index, found)
		}
	}

	f.churn(t, "skipped", "")

	slowed := f.churn(t, "latest", "")

	if slowed.State != generated.LoopPending || *slowed.Reason != "slowed" {
		t.Fatalf("change %+v", slowed)
	}

	if !slices.ContainsFunc(f.target(t).Diagnostics, func(found generated.LoopDiagnostic) bool {
		return strings.Contains(found.Message, "motd")
	}) {
		t.Errorf("diagnostics %+v", f.target(t).Diagnostics)
	}

	// The quiet time passes without another report.
	f.execute(t, "UPDATE loop_events SET created_at = created_at - interval '31 minutes'")
	f.touch(t)
	f.reach(t, slowed.ID, generated.LoopPublished, "")

	if f.revisions(t) != 9 {
		t.Errorf("%d revisions", f.revisions(t))
	}
}

// Editing a file again before a deployment is no conflict with what the first edit published. That includes taking back a
// part of it.
func TestLaterEditContinuesAnEarlierOne(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	for _, content := range []string{
		replace(replace(inherited, "motd: hi", "motd: live"), "cpu: 1", "cpu: 5"),
		replace(inherited, "cpu: 1", "cpu: 5"),
	} {
		f.reach(t, f.edit(t, 0, "config.yml", content).ID, generated.LoopPublished, "")

		if found := f.build(t)["config.yml"]; found != content {
			t.Errorf("published %s", found)
		}

		// The instance still runs its first release.
		f.release = query[uuid.UUID](t, f, "SELECT id FROM releases ORDER BY id LIMIT 1")
	}

	// A change of the source by somebody else still counts.
	f.publish(t, f.root, file(f.base, "config.yml", replace(inherited, "motd: hi", "motd: other")))

	found := f.edit(t, 0, "config.yml", replace(inherited, "motd: hi", "motd: mine"))

	f.reach(t, found.ID, generated.LoopConflict, "source_changed")
}

func TestOscillationIsSuppressed(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, func(changed *policy) {
		changed.settings.Churn = &generated.LoopChurn{Changes: 50, WindowMinutes: 60, QuietMinutes: 30}
	})

	var found generated.LoopChange

	for index := range 6 {
		if found = f.churn(t, fmt.Sprintf("side%d", index%2), ""); found.State == generated.LoopSuppressed {
			break
		}
	}

	if found.State != generated.LoopSuppressed || *found.Reason != "oscillation" {
		t.Fatalf("change %+v", found)
	}

	next := f.churn(t, "side9", "")

	if next.State != generated.LoopSuppressed {
		t.Errorf("newer content %+v", next)
	}

	f.execute(t, "UPDATE loop_changes SET received_at = received_at - interval '31 minutes'")
	f.touch(t)
	f.reach(t, next.ID, generated.LoopPublished, "")
}

// Attention is raised once for a condition that lasts, and its end is recorded.
func TestLastingConditionsRaiseAttention(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	change := f.reach(t, f.edit(t, 0, "config.yml", "motd: hi\n").ID, generated.LoopHeld, "destructive")
	handler := loop.NewHandler(f.control.Pool, loop.Options{})

	review := func(state string, want int) {
		t.Helper()

		if err := handler.ReviewConditions(t.Context()); err != nil {
			t.Fatal(err)
		}

		if found := query[int](t, f, "SELECT count(*) FROM loop_events WHERE state = $1", state); found != want {
			t.Errorf("%d events %s, want %d", found, state, want)
		}
	}

	review("alarmed", 0)
	f.execute(t, "UPDATE loop_conditions SET since = since - interval '5 minutes'")
	review("alarmed", 1)
	review("alarmed", 1)

	const notices = "SELECT count(*) FROM events WHERE type = 'attention.raised' AND resource_id = $1"

	if found := query[int](t, f, notices, change.ID); found != 1 {
		t.Errorf("%d notices", found)
	}

	f.decide(t, f.root, "keep", change.ID)
	review("recovered", 1)
	review("recovered", 1)
}

// Content goes some time after a decision, and never before one.
func TestContentExpiresAfterADecision(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	open, kept := f.edit(t, 0, "notes.txt", "open\n"), f.edit(t, 1, "notes.txt", "kept\n")

	f.decide(t, f.root, "keep", kept.ID)
	f.settled(t)
	f.execute(t, "UPDATE loop_changes SET updated_at = now() - interval '31 days'")

	if err := loop.NewHandler(f.control.Pool, loop.Options{}).PruneChanges(t.Context()); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[uuid.UUID]bool{open.ID: true, kept.ID: false} {
		if found := query[bool](t, f, "SELECT content IS NOT NULL FROM loop_changes WHERE id = $1", id); found != want {
			t.Errorf("%s has content: %t", id, found)
		}
	}
}

// A changed binary keeps its digest and waits until its bytes are in asset storage.
func TestBinaryWaitsForItsUpload(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect, binaries)
	f.manage(t, "mods/tool.jar", "released")

	observed := f.observation(t, f.instances[0], nil)
	digest := strings.Repeat("ab", 32)

	observed.Changes = []protocol.Change{{
		Path: "mods/tool.jar", Form: protocol.FormAsset, Digest: digest, Size: 1 << 20, Count: 1,
		Origin: protocol.Origin{Kind: "unknown"},
	}}

	if receipt := f.report(t, observed); len(receipt.Accepted) != 1 {
		t.Fatalf("receipt %+v", receipt)
	}

	f.pass(t)

	change := f.reach(t, f.latest(t, 0, "mods/tool.jar").ID, generated.LoopHeld, "upload_pending")

	if change.Form != generated.LoopFormAsset || *change.Digest != digest || *change.Size != 1<<20 {
		t.Errorf("change %+v", change)
	}

	f.settled(t)

	touched := query[int64](t, f, "SELECT max(touched) FROM loop_targets")

	err := database.Transact(t.Context(), f.control.Pool, func(tx pgx.Tx) error {
		return loop.NewHandler(f.control.Pool, loop.Options{}).ResumeAssets(t.Context(), tx, f.space, digest)
	})

	if err != nil || query[int64](t, f, "SELECT max(touched) FROM loop_targets") != touched+1 {
		t.Errorf("the upload did not make the target due: %v", err)
	}

	// Another version in the source cannot be merged with this one.
	f.manage(t, "mods/tool.jar", "newer")
	f.reach(t, change.ID, generated.LoopConflict, "source_changed")
}
