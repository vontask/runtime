package governance_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const revisions = "SELECT count(*) FROM revisions"

func TestPublicationWithoutPoliciesIsDirectAndAudited(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.ada, file(f.base, "a.txt", "a"))

	if f.count(t, "SELECT count(*) FROM audits WHERE action = 'revision.published' AND policies = '[]'") != 1 {
		t.Fatal("the publication was not audited")
	}
}

func TestNoOriginPublishesPastPolicy(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.app, asks(1))
	id := f.draft(t, f.ada, file(f.app, "a.txt", "a"))

	refuse(t, f.ada, "approval_required", post, f.draftPath(id)+"/publish", object{})
	refuse(t, f.root, "approval_required", post, f.draftPath(id)+"/publish", object{})

	handler := configuration.NewHandler(f.control.Pool, governance.Gate{}, nil, nil)
	ctx := access.Attach(t.Context(), f.ada.principal())

	for _, origin := range []configuration.Origin{
		configuration.OriginUser, configuration.OriginLoop, configuration.OriginGit, configuration.OriginSystem,
	} {
		_, err := handler.Publish(ctx, configuration.Request{Workspace: f.workspace.ID, Draft: id, Origin: origin})
		requireCode(t, err, "approval_required")
	}

	proposal := f.propose(t, f.ada, object{"draftId": id, "reason": "Because"})
	refuse(t, f.ada, "draft_closed", post, f.draftPath(id)+"/publish", object{})

	// Naming the proposal without going through it is no way in either.
	_, err := handler.Publish(ctx, configuration.Request{
		Workspace: f.workspace.ID, Draft: id, Proposal: uuid.MustParse(proposal[strings.LastIndex(proposal, "/")+1:]),
	})
	requireCode(t, err, "forbidden")
	refuse(t, f.ada, "approval_required", post, proposal+"/publish", nil)

	if f.count(t, revisions) != 0 {
		t.Fatal("something was published")
	}

	if f.count(t, "SELECT count(*) FROM audits WHERE code = 'approval_required' AND outcome = 'denied'") == 0 {
		t.Fatal("the refusal was not audited")
	}
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()

	var refused *fault.Error

	if !errors.As(err, &refused) || refused.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func TestProposalLifecycle(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "publication", f.base, asks(1))
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	found := read(t, f.ben, proposal)

	if found.Readiness.Ready || len(references(found.Readiness.Requirements)) != 1 || found.Tickets[0] != "OPS-1" {
		t.Fatalf("unexpected proposal: %+v", found)
	}

	// Reviewers see the preview and the diff of a submitted draft, which nobody can edit.
	draft := f.draftPath(*found.DraftID)
	expect[any](t, f.ben, 200, get, draft+"/preview", nil)
	diff := expect[generated.Diff](t, f.ben, 200, get, draft+"/diff?applicationId="+f.app.String()+"&environmentId="+f.preview.String(), nil)

	if len(diff.Files) != 1 {
		t.Fatalf("unexpected diff: %+v", diff)
	}

	refuse(t, f.ada, "draft_closed", put, draft+"/changes", file(f.app, "b.txt", "b"))
	expect[any](t, f.ben, 201, post, proposal+"/comments", object{"comment": "Looks right"})

	if !approve(t, f.ben, proposal).Readiness.Ready {
		t.Fatal("the approval did not count")
	}

	published := expect[generated.Proposal](t, f.ada, 200, post, proposal+"/publish", nil)

	if published.State != generated.ProposalPublished || published.Revision == nil || *published.Revision != 1 {
		t.Fatalf("unexpected proposal: %+v", published)
	}

	// Repeating a publication whose response was lost changes nothing.
	expect[any](t, f.ada, 200, post, proposal+"/publish", nil)
	refuse(t, f.ben, "proposal_closed", post, proposal+"/approve", digests(found.Readiness))
	same(t, f.history(t, proposal), "submitted", "commented", "approved", "published")

	for _, action := range []string{"revision.published", "proposal.published"} {
		const query = "SELECT count(*) FROM audits WHERE action = $1 AND policies->0->>'policyId' = $2 AND policies->0->>'version' = '1'"

		if f.count(t, query, action, policy.ID.String()) != 1 {
			t.Fatalf("%s does not name the policy version", action)
		}
	}
}

func TestRejectedAndCancelledDraftsReturnToTheirAuthor(t *testing.T) {
	f := newFixture(t)
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	draft := *read(t, f.ada, proposal).DraftID

	refuse(t, f.ben, "forbidden", post, proposal+"/cancel", nil)
	expect[any](t, f.ben, 200, post, proposal+"/reject", object{"comment": "Not yet"})
	refuse(t, f.ada, "proposal_closed", post, proposal+"/publish", nil)
	expect[any](t, f.ada, 200, put, f.draftPath(draft)+"/changes", file(f.app, "a.txt", "b"))

	again := f.propose(t, f.ada, object{"draftId": draft, "reason": "Fixed"})
	expect[any](t, f.ada, 200, post, again+"/cancel", nil)
	same(t, f.history(t, proposal), "submitted", "rejected")
	same(t, f.history(t, again), "submitted", "cancelled")

	if f.count(t, "SELECT count(*) FROM drafts WHERE state = 'open'") != 1 {
		t.Fatal("the draft was not returned")
	}
}

func TestAncestorChangeTakesDescendantRequirements(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.app, asks(1), only(f.production))

	refused := f.draft(t, f.ada, file(f.base, "a.txt", "a"))
	refuse(t, f.ada, "approval_required", post, f.draftPath(refused)+"/publish", object{})
	refuse(t, f.ada, "approval_required", post, f.draftPath(f.draft(t, f.ada, file(f.left, "a.txt", "a", only(f.production))))+"/publish", object{})
	refuse(t, f.ada, "approval_required", post, f.draftPath(f.draft(t, f.ada, file(f.app, "a.txt", "a")))+"/publish", object{})

	f.publish(t, f.ada, file(f.app, "b.txt", "b", only(f.preview)))
	f.publish(t, f.ada, file(f.right, "a.txt", "a"))
}

func TestArchivedEnvironmentKeepsItsRequirements(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.app, asks(1), only(f.production))
	expect[any](t, f.root, 200, patch, f.prefix+"/environments/"+f.production.String(), object{"archived": true})

	draft := f.draft(t, f.ada, file(f.base, "a.txt", "a"))
	refuse(t, f.ada, "approval_required", post, f.draftPath(draft)+"/publish", object{})
}

func TestPathPolicies(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1), object{"path": "plugins/**/*.yml"})

	f.publish(t, f.ada, file(f.app, "server.yml", "a"))

	for _, path := range []string{"plugins/a.yml", "plugins/a/b/c.yml"} {
		draft := f.draft(t, f.ada, file(f.app, path, "a"))
		refuse(t, f.ada, "approval_required", post, f.draftPath(draft)+"/publish", object{})
	}

	// The combined change needs approval even though one of its paths would not.
	draft := f.draft(t, f.ada, file(f.app, "free.txt", "a"), file(f.app, "plugins/a.yml", "a"))
	refuse(t, f.ada, "approval_required", post, f.draftPath(draft)+"/publish", object{})
	refuse(t, f.root, "invalid_request", post, f.prefix+"/policies", policyBody("publication", f.app, asks(1), object{"path": "["}))
	refuse(t, f.root, "invalid_request", post, f.prefix+"/policies", policyBody("deployment", f.app, asks(1), object{"path": "a"}))
}

func TestSeparationOfDuties(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(2))
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	readiness := read(t, f.ada, proposal).Readiness

	refuse(t, f.ada, "approval_not_counted", post, proposal+"/approve", digests(readiness))
	refuse(t, f.token(t, f.ada, "developer"), "approval_not_counted", post, proposal+"/approve", digests(readiness))

	// One person approves once, however many tokens they own.
	approve(t, f.ben, proposal)

	if received := approve(t, f.token(t, f.ben, "developer"), proposal).Readiness.Requirements[0].Received; received != 1 {
		t.Fatalf("a person counted %d times", received)
	}

	// Cat's change was replaced later, but Cat still wrote part of the draft.
	approve(t, f.cat, proposal)
	f.execute(t, `INSERT INTO draft_contributors (workspace_id, draft_id, kind, principal_id, name)
		SELECT workspace_id, draft_id, 'user', $1, 'cat' FROM proposals`, f.cat.id)

	if read(t, f.ada, proposal).Readiness.Ready {
		t.Fatal("a contributor's approval counted")
	}

	refuse(t, f.ada, "approval_required", post, proposal+"/publish", nil)
	approve(t, f.root, proposal)
	expect[any](t, f.ada, 200, post, proposal+"/publish", nil)
}

func TestSubmitterIsAnAuthor(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	draft := f.draft(t, f.ada, file(f.app, "a.txt", "a"))
	proposal := f.propose(t, f.ben, object{"draftId": draft, "reason": "For Ada"})
	digest := digests(read(t, f.ben, proposal).Readiness)

	refuse(t, f.ben, "approval_not_counted", post, proposal+"/approve", digest)
	refuse(t, f.ada, "approval_not_counted", post, proposal+"/approve", digest)
	approve(t, f.cat, proposal)
	expect[any](t, f.ben, 200, post, proposal+"/publish", nil)
}

func TestNamedReviewersAndSeparatePublisher(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1, object{"reviewers": []uuid.UUID{f.cat.id}, "separatePublisher": true}))
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))

	refuse(t, f.ben, "approval_not_counted", post, proposal+"/approve", digests(read(t, f.ben, proposal).Readiness))
	approve(t, f.cat, proposal)
	refuse(t, f.cat, "approval_required", post, proposal+"/publish", nil)
	refuse(t, f.token(t, f.cat, "developer"), "approval_required", post, proposal+"/publish", nil)
	expect[any](t, f.ben, 200, post, proposal+"/publish", nil)
}

func TestEnvironmentLimitedReviewer(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	limited := f.member(t, "dan", "developer", f.base, &f.preview)
	everywhere := f.submit(t, f.ada, file(f.app, "a.txt", "a"))

	// The grant does not cover a change to every environment, so it does not show the draft either.
	refuse(t, limited, "not_found", get, everywhere, nil)
	proposal := f.submit(t, f.ada, file(f.app, "b.txt", "b", only(f.preview)))
	approve(t, limited, proposal)

	// Permission to review does not extend to publishing elsewhere, and a viewer can do neither.
	viewer := f.member(t, "eve", "viewer", f.base, nil)
	refuse(t, viewer, "forbidden", post, proposal+"/publish", nil)
	refuse(t, viewer, "forbidden", post, proposal+"/approve", digests(read(t, viewer, proposal).Readiness))
	refuse(t, viewer, "forbidden", post, proposal+"/reject", object{"comment": "No"})
	refuse(t, viewer, "forbidden", post, proposal+"/comments", object{"comment": "Hello"})
	expect[any](t, f.ada, 200, post, proposal+"/publish", nil)
}

func TestApprovalsExpireWithWhatTheyCovered(t *testing.T) {
	cases := map[string]struct {
		change func(t *testing.T, f *fixture)
		valid  bool
	}{
		"edit": {change: func(t *testing.T, f *fixture) {
			f.execute(t, "UPDATE draft_changes SET mandatory = true WHERE draft_id = (SELECT draft_id FROM proposals)")
		}},
		"ancestor publication": {change: func(t *testing.T, f *fixture) {
			f.publish(t, f.cat, object{"scopeId": f.base, "kind": "variable", "path": "motd", "variable": object{"literal": "new"}})
		}},
		"policy tightening": {change: func(t *testing.T, f *fixture) {
			page := expect[generated.PolicyPage](t, f.root, 200, get, f.prefix+"/policies", nil)
			expect[any](t, f.root, 200, put, f.prefix+"/policies/"+page.Items[0].ID.String(), object{"version": 1, "settings": asks(2)})
		}},
		"new policy": {change: func(t *testing.T, f *fixture) {
			f.policy(t, "publication", f.app, asks(2))
		}},
		"reviewer permission": {change: func(t *testing.T, f *fixture) {
			expect[any](t, f.root, 204, remove, f.prefix+"/grants/"+f.ben.grant.String(), nil)
		}},
		"reviewer membership": {change: func(t *testing.T, f *fixture) {
			expect[any](t, f.root, 204, remove, f.prefix+"/members/"+f.ben.id.String(), nil)
		}},
		"unrelated publication": {valid: true, change: func(t *testing.T, f *fixture) {
			f.publish(t, f.cat, file(f.far, "other.txt", "x"))
		}},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(t, f.root, object{"scopeId": f.base, "kind": "variable", "path": "motd", "variable": object{"literal": "old"}})
			f.policy(t, "publication", f.left, asks(1), only(f.production), object{"path": "a.txt"})

			change := object{"scopeId": f.app, "kind": "file", "path": "a.txt", "file": object{"text": "${motd}", "template": true}}
			proposal := f.submit(t, f.ada, change)
			approve(t, f.ben, proposal)

			// The published template is what an ancestor's variable would alter, so nothing else needs approval.
			test.change(t, f)

			if ready := read(t, f.root, proposal).Readiness.Ready; ready != test.valid {
				t.Fatalf("ready is %t", ready)
			}

			if test.valid {
				expect[any](t, f.ada, 200, post, proposal+"/publish", nil)
			} else {
				refuse(t, f.ada, "approval_required", post, proposal+"/publish", nil)
			}

			same(t, f.history(t, proposal)[:2], "submitted", "approved")
		})
	}
}

func TestRevokedTokenApprovalExpires(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	token := f.token(t, f.ben, "developer")
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))

	approve(t, token, proposal)
	expect[any](t, f.root, 204, remove, f.prefix+"/tokens/"+token.id.String(), nil)
	refuse(t, f.ada, "approval_required", post, proposal+"/publish", nil)
}

func TestReviewerMustApproveWhatTheyRead(t *testing.T) {
	f := newFixture(t)
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	readiness := digests(read(t, f.ben, proposal).Readiness)

	f.publish(t, f.root, object{"scopeId": f.left, "kind": "file", "path": "a.txt", "file": object{"text": "b"}})
	refuse(t, f.ben, "proposal_changed", post, proposal+"/approve", merge(readiness, object{"content": "sha256:other"}))
}

// Two templates and two variables are each harmless, but whichever is published second meets an outcome nobody saw.
func TestUnreviewedCombinationIsRefused(t *testing.T) {
	f := newFixture(t)
	variable := func(text string) object {
		return object{"scopeId": f.base, "kind": "variable", "path": "motd", "variable": object{"literal": text}}
	}
	f.publish(t, f.root, variable("old"), object{
		"scopeId": f.app, "kind": "file", "path": "a.txt", "file": object{"text": "${motd}", "template": true},
	})
	f.policy(t, "publication", f.base, asks(1))

	first := f.submit(t, f.ada, variable("new"))
	second := f.submit(t, f.ada, object{
		"scopeId": f.app, "kind": "file", "path": "a.txt", "file": object{"text": "say ${motd}", "template": true},
	})
	approve(t, f.ben, first)
	approve(t, f.ben, second)

	results := make([]int, 2)

	var wait sync.WaitGroup

	for index, proposal := range []string{first, second} {
		wait.Go(func() {
			results[index] = f.ada.Send(t, post, proposal+"/publish", nil).Status
		})
	}

	wait.Wait()

	if results[0]+results[1] != 200+403 {
		t.Fatalf("publishing both returned %v", results)
	}

	if f.count(t, revisions) != 2 {
		t.Fatal("the unreviewed combination was published")
	}
}

func TestPublicationOverride(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	f.policy(t, "publication", f.app, asks(2, object{"mandatory": true}))
	proposal := f.submit(t, f.root, file(f.app, "a.txt", "a"))
	named := references(read(t, f.root, proposal).Readiness.Requirements)
	body := object{"reason": "The site is down", "requirements": named}

	refuse(t, f.ada, "forbidden", post, proposal+"/override", body)
	refuse(t, f.root, "requirements_changed", post, proposal+"/override", object{
		"reason": "Hurry", "requirements": []object{{"policyId": uuid.New(), "version": 1}},
	})
	refuse(t, f.root, "invalid_request", post, proposal+"/override", object{"reason": "", "requirements": named})
	expect[any](t, f.root, 200, post, proposal+"/override", body)
	refuse(t, f.root, "proposal_closed", post, proposal+"/override", body)
	same(t, f.history(t, proposal), "submitted", "overridden")

	const audited = `SELECT count(*) FROM audits WHERE action = 'governance.overridden' AND outcome = 'succeeded'
		AND details->>'reason' = 'The site is down' AND jsonb_array_length(details->'unmetRequirements') = $1`

	if f.count(t, audited, len(named)) != 1 || f.count(t, "SELECT count(*) FROM events WHERE type = 'attention.raised'") != 1 {
		t.Fatal("the override was not audited and announced")
	}

	// The next change needs approval again, and an override does not skip conflicts.
	stale := f.submit(t, f.root, file(f.app, "b.txt", "b"))
	other := f.submit(t, f.root, file(f.app, "b.txt", "c"))
	approve(t, f.ada, other)
	approve(t, f.ben, other)
	expect[any](t, f.root, 200, post, other+"/publish", nil)
	refuse(t, f.root, "conflict", post, stale+"/override", object{"reason": "Hurry", "requirements": named})
}

func TestUnreadablePolicyRefuses(t *testing.T) {
	f := newFixture(t)
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	draft := f.draft(t, f.ada, file(f.app, "b.txt", "b"))

	f.execute(t, "ALTER TABLE policy_versions RENAME TO lost")

	refuse(t, f.ada, "policy_unavailable", post, f.draftPath(draft)+"/publish", object{})
	refuse(t, f.ada, "policy_unavailable", post, proposal+"/publish", nil)
	refuse(t, f.root, "policy_unavailable", post, f.prefix+"/grants", grantBody(f.ben.id, "viewer", f.base, nil))

	f.execute(t, "ALTER TABLE lost RENAME TO policy_versions")
	f.policy(t, "publication", f.base, asks(1))
	approve(t, f.ben, proposal)
	f.execute(t, "ALTER TABLE decisions RENAME TO lost")
	refuse(t, f.ada, "policy_unavailable", post, proposal+"/publish", nil)

	if f.count(t, revisions) != 0 {
		t.Fatal("something was published")
	}
}

func TestProposalsKeepSecretsOut(t *testing.T) {
	const canary = "hunter2-canary-value"

	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": "password", "value": canary})
	proposal := f.submit(t, f.ada, object{
		"scopeId": f.app, "kind": "variable", "path": "password", "variable": object{"secret": object{"id": secret.ID}},
	})

	approve(t, f.ben, proposal)
	expect[any](t, f.ada, 200, post, proposal+"/publish", nil)

	for _, table := range []string{"proposals", "decisions", "audits", "events", "policy_versions"} {
		if f.count(t, "SELECT count(*) FROM "+table+" x WHERE x::text LIKE '%' || $1 || '%'", canary) != 0 {
			t.Errorf("%s holds the secret", table)
		}
	}

	body := string(f.ben.Send(t, get, proposal, nil).Body) + string(f.ben.Send(t, get, proposal+"/decisions", nil).Body)

	if strings.Contains(body, canary) || strings.Contains(f.control.Logs.String(), canary) {
		t.Fatal("the secret was returned or logged")
	}
}

func TestWorkspacesAreIsolated(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "publication", f.base, asks(1))
	proposal := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	_, other := controltest.Tenant(t, f.root.Caller, "other")
	stranger := &person{Caller: controltestMember(t, f, other)}

	moved := other + strings.TrimPrefix(proposal, f.prefix)
	digest := object{"content": "x", "impact": "x"}

	for _, path := range []string{proposal, moved} {
		refuse(t, stranger, "not_found", get, path, nil)
		refuse(t, stranger, "not_found", post, path+"/approve", digest)
		refuse(t, stranger, "not_found", post, path+"/publish", nil)
		refuse(t, stranger, "not_found", post, path+"/reject", object{"comment": "x"})
	}

	for _, prefix := range []string{f.prefix, other} {
		refuse(t, stranger, "not_found", get, prefix+"/policies/"+policy.ID.String(), nil)
		refuse(t, stranger, "not_found", remove, prefix+"/policies/"+policy.ID.String(), nil)
		refuse(t, stranger, "not_found", get, prefix+"/policies/"+policy.ID.String()+"/versions", nil)
	}

	refuse(t, stranger, "not_found", post, other+"/policies", policyBody("publication", f.base, asks(1)))

	if len(expect[generated.ProposalPage](t, stranger, 200, get, other+"/proposals", nil).Items) != 0 {
		t.Fatal("another workspace's proposal was listed")
	}
}

// controltestMember creates an administrator of the other workspace alone.
func controltestMember(t *testing.T, f *fixture, prefix string) *controltest.Caller {
	t.Helper()

	created := expect[generated.Member](t, f.root, 201, post, prefix+"/members",
		object{"email": "zed@example.com", "name": "Zed", "password": controltest.Password})
	workspace := expect[generated.Workspace](t, f.root, 200, get, prefix, nil)
	expect[any](t, f.root, 201, post, prefix+"/grants", grantBody(created.UserID, "admin", workspace.RootScopeID, nil))

	return f.control.Enter(t, "zed@example.com")
}

func TestHistoryCannotBeRewritten(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	f.submit(t, f.ada, file(f.app, "a.txt", "a"))

	for _, statement := range []string{
		"UPDATE decisions SET action = 'approved'", "DELETE FROM decisions", "TRUNCATE decisions",
		"UPDATE policy_versions SET approvals = 0", "DELETE FROM policy_versions",
	} {
		if _, err := f.control.Pool.Exec(context.Background(), statement); err == nil {
			t.Errorf("%s succeeded", statement)
		}
	}
}

func TestEffectivePolicyNamesItsSources(t *testing.T) {
	f := newFixture(t)
	floor := f.policy(t, "publication", f.base, asks(1, object{"mandatory": true}))
	replaced := f.policy(t, "publication", f.left, asks(2))
	chosen := f.policy(t, "publication", f.app, asks(3), only(f.production))

	query := f.prefix + "/effective-policy?kind=publication&scopeId=" + f.app.String() + "&environmentId=" + f.production.String()
	found := expect[generated.EffectivePolicy](t, f.ada, 200, get, query, nil)
	reasons := map[uuid.UUID]generated.PolicyReason{}

	for _, source := range found.Sources {
		reasons[source.Policy.ID] = source.Reason

		if source.Applies != (source.Reason != generated.ReasonReplaced) {
			t.Errorf("unexpected source: %+v", source)
		}
	}

	if len(reasons) != 3 || reasons[floor.ID] != generated.ReasonMandatory ||
		reasons[replaced.ID] != generated.ReasonReplaced || reasons[chosen.ID] != generated.ReasonMostSpecific {
		encoded, _ := json.Marshal(found)
		t.Fatalf("unexpected sources: %s", encoded)
	}
}

func TestMandatoryPoliciesOnlyTighten(t *testing.T) {
	f := newFixture(t)
	floor := f.policy(t, "publication", f.base, asks(1, object{"mandatory": true}))

	for _, weaker := range []object{asks(0), asks(1, object{"separateAuthors": false})} {
		refuse(t, f.root, "mandatory_policy", post, f.prefix+"/policies", policyBody("publication", f.app, weaker))
	}

	stricter := f.policy(t, "publication", f.app, asks(2))
	path := f.prefix + "/policies/" + stricter.ID.String()
	refuse(t, f.root, "mandatory_policy", put, path, object{"version": 1, "settings": asks(0)})
	refuse(t, f.root, "policy_changed", put, path, object{"version": 7, "settings": asks(3)})
	refuse(t, f.root, "policy_exists", post, f.prefix+"/policies", policyBody("publication", f.app, asks(3)))
	refuse(t, f.ada, "forbidden", put, path, object{"version": 1, "settings": asks(3)})
	expect[any](t, f.root, 200, put, path, object{"version": 1, "settings": asks(3)})
	expect[any](t, f.root, 204, remove, path, nil)

	versions := expect[generated.PolicyVersionPage](t, f.root, 200, get, path+"/versions", nil).Items

	if len(versions) != 3 || !versions[0].Deleted || versions[2].Settings.Approvals != 2 {
		t.Fatalf("unexpected versions: %+v", versions)
	}

	// The floor applies to a descendant even when a weaker policy was there first.
	expect[any](t, f.root, 204, remove, f.prefix+"/policies/"+floor.ID.String(), nil)
	f.policy(t, "publication", f.app, asks(0))
	f.publish(t, f.ada, file(f.app, "a.txt", "a"))
	f.policy(t, "publication", f.base, asks(1, object{"mandatory": true}))
	draft := f.draft(t, f.ada, file(f.app, "b.txt", "b"))
	refuse(t, f.ada, "approval_required", post, f.draftPath(draft)+"/publish", object{})
}

func TestReadinessIsKnownBeforePublishing(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.ada)
	path := f.draftPath(draft) + "/readiness"

	if found := expect[generated.ApprovalReadiness](t, f.ada, 200, get, path, nil); found.Ready || found.Blockers[0].Code != "empty_draft" {
		t.Fatalf("an empty draft is %+v", found)
	}

	expect[any](t, f.ada, 200, put, f.draftPath(draft)+"/changes", file(f.app, "a.txt", "a"))

	if found := expect[generated.ApprovalReadiness](t, f.ada, 200, get, path, nil); !found.Ready || len(found.Requirements) != 0 {
		t.Fatalf("a draft without policies is %+v", found)
	}

	f.policy(t, "publication", f.app, asks(1))

	found := expect[generated.ApprovalReadiness](t, f.ada, 200, get, path, nil)

	if found.Ready || len(references(found.Requirements)) != 1 || !slices.Equal(found.Authors, []uuid.UUID{f.ada.id}) {
		t.Fatalf("a governed draft is %+v", found)
	}

	refuse(t, f.member(t, "dan", "developer", f.far, nil), "not_found", get, path, nil)
}

func TestListingShowsTitleAndReadiness(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.base, asks(1))
	approved := f.submit(t, f.ada, file(f.app, "a.txt", "a"))
	f.submit(t, f.token(t, f.ada, "developer"), file(f.app, "b.txt", "b"))
	approve(t, f.ben, approved)
	expect[any](t, f.cat, 200, post, f.submit(t, f.cat, file(f.app, "c.txt", "c"))+"/cancel", nil)

	if plain := expect[generated.ProposalPage](t, f.ben, 200, get, f.prefix+"/proposals", nil).Items; plain[0].Readiness != nil {
		t.Fatal("a plain listing calculates readiness")
	}

	items := expect[generated.ProposalPage](t, f.ben, 200, get, f.prefix+"/proposals?readiness=true", nil).Items

	if items[0].Readiness != nil || items[1].Readiness.Ready || !items[2].Readiness.Ready || *items[0].Title != "Draft" {
		t.Fatalf("unexpected listing: %+v", items)
	}

	// A token's change belongs to the person who created the token.
	for _, item := range items[1:] {
		if !slices.Equal(item.Readiness.Authors, []uuid.UUID{f.ada.id}) {
			t.Fatalf("the authors are %v", item.Readiness.Authors)
		}
	}
}
