package governance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestAdministrativeChangesNeedApproval(t *testing.T) {
	f := newFixture(t)
	publication := f.policy(t, "publication", f.base, asks(1))
	administration := f.policy(t, "administration", f.base, asks(1))

	dan := expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": "dan@example.com", "name": "Dan", "password": "correct horse battery"})
	grant := grantBody(dan.UserID, "developer", f.app, nil)
	policies, scopes := f.prefix+"/policies/", f.prefix+"/scopes/"

	// Every direct endpoint that could weaken a requirement or create a reviewer is closed.
	refuse(t, f.root, "approval_required", put, policies+publication.ID.String(), object{"version": 1, "settings": asks(0)})
	refuse(t, f.root, "approval_required", remove, policies+publication.ID.String(), nil)
	refuse(t, f.root, "approval_required", remove, policies+administration.ID.String(), nil)
	refuse(t, f.root, "approval_required", post, f.prefix+"/policies", policyBody("publication", f.app, asks(0)))
	refuse(t, f.root, "approval_required", post, f.prefix+"/grants", grant)
	refuse(t, f.root, "approval_required", remove, f.prefix+"/grants/"+f.ben.grant.String(), nil)
	refuse(t, f.root, "approval_required", remove, f.prefix+"/members/"+f.ben.id.String(), nil)
	refuse(t, f.root, "approval_required", patch, scopes+f.app.String(), object{"parentId": f.right})
	refuse(t, f.root, "approval_required", put, f.prefix+"/audit/retention", object{"days": 30})

	// Renaming neither moves nor weakens anything.
	expect[any](t, f.root, 200, patch, scopes+f.app.String(), object{"name": "App"})

	changes := []object{
		{"action": "policy.update", "resourceId": publication.ID, "update": object{"version": 1, "settings": asks(2)}},
		{"action": "policy.create", "policy": policyBody("deployment", f.app, asks(1))},
		{"action": "policy.delete", "resourceId": publication.ID},
		{"action": "grant.create", "grant": grant},
		{"action": "grant.delete", "resourceId": f.cat.grant},
		{"action": "scope.move", "resourceId": f.app, "parentId": f.right},
		{"action": "retention.update", "retention": object{"days": 90}},
		{"action": "member.delete", "resourceId": f.cat.id},
	}

	for _, change := range changes {
		proposal := f.request(t, f.root, change)

		refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
		refuse(t, f.root, "approval_not_counted", post, proposal+"/approve", digests(read(t, f.root, proposal).Readiness))
		approve(t, f.ben, proposal)

		// A reviewer cannot make the change without the permission it needs.
		if response := f.ben.Send(t, post, proposal+"/publish", nil); response.Status != 403 && response.Status != 404 {
			t.Fatalf("%s: a developer got %d: %s", change["action"], response.Status, response.Body)
		}

		expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	}

	if f.count(t, "SELECT count(*) FROM scopes WHERE id = $1 AND parent_id = $2", f.app, f.right) != 1 {
		t.Fatal("the scope did not move")
	}

	if f.count(t, "SELECT count(*) FROM members WHERE user_id = $1", f.cat.id) != 0 {
		t.Fatal("the member was not removed")
	}
}

func TestAdministrativeProposalIsBoundToItsTarget(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "publication", f.base, asks(1))
	f.policy(t, "administration", f.right, asks(1))
	settings := object{"version": 1, "settings": asks(0)}
	proposal := f.request(t, f.root, object{"action": "policy.update", "resourceId": policy.ID, "update": settings})

	approve(t, f.ben, proposal)

	// The policy moves on underneath, so the approved request no longer applies to anything.
	other := f.request(t, f.root, object{"action": "policy.update", "resourceId": policy.ID,
		"update": object{"version": 1, "settings": asks(3)}})
	approve(t, f.ben, other)
	expect[any](t, f.root, 200, post, other+"/publish", nil)

	found := read(t, f.root, proposal)

	if found.Readiness.Ready || len(found.Readiness.Blockers) != 1 || found.Readiness.Blockers[0].Code != "policy_changed" {
		t.Fatalf("unexpected readiness: %+v", found.Readiness)
	}

	refuse(t, f.root, "policy_changed", post, proposal+"/publish", nil)
}

func TestProposalNeedsPermissionForItsChange(t *testing.T) {
	f := newFixture(t)
	body := func(change object) object { return object{"reason": "Because", "change": change} }

	refuse(t, f.ada, "forbidden", post, f.prefix+"/proposals",
		body(object{"action": "policy.create", "policy": policyBody("publication", f.base, asks(1))}))
	refuse(t, f.ada, "forbidden", post, f.prefix+"/proposals",
		body(object{"action": "grant.create", "grant": grantBody(f.ada.id, "admin", f.base, nil)}))
	refuse(t, f.root, "invalid_request", post, f.prefix+"/proposals", body(object{"action": "grant.create"}))
	refuse(t, f.root, "invalid_request", post, f.prefix+"/proposals", object{"reason": "Nothing"})
	refuse(t, f.root, "nothing_to_change", post, f.prefix+"/proposals",
		body(object{"action": "scope.move", "resourceId": f.app, "parentId": f.left}))

	if f.count(t, "SELECT (SELECT count(*) FROM proposals) + (SELECT count(*) FROM policies)") != 0 {
		t.Fatal("a refused proposal left something behind")
	}
}

// A move must not take an application away from its publication policy, even where nothing governs administration.
func TestScopeMoveCannotEscapePolicies(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.left, asks(1))
	path := f.prefix + "/scopes/"

	refuse(t, f.root, "approval_required", patch, path+f.app.String(), object{"parentId": f.right})
	refuse(t, f.root, "approval_required", patch, path+f.far.String(), object{"parentId": f.left})
	refuse(t, f.root, "approval_required", patch, path+f.left.String(), object{"parentId": f.right})

	proposal := f.request(t, f.root, object{"action": "scope.move", "resourceId": f.app, "parentId": f.right})
	approve(t, f.ben, proposal)
	expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	f.publish(t, f.ada, file(f.app, "a.txt", "a"))
}

// A stricter policy beneath the changed place counts too, because a grant above it creates reviewers there.
func TestAdministrationCoversDescendants(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "administration", f.app, asks(1), only(f.production))

	refuse(t, f.root, "approval_required", post, f.prefix+"/grants", grantBody(f.ada.id, "operator", f.base, nil))
	refuse(t, f.root, "approval_required", post, f.prefix+"/policies", policyBody("publication", f.left, asks(0)))
	expect[any](t, f.root, 201, post, f.prefix+"/grants", grantBody(f.ada.id, "operator", f.base, &f.preview))
	expect[any](t, f.root, 201, post, f.prefix+"/grants", grantBody(f.ada.id, "operator", f.right, nil))
}

func TestSoleAdministratorCanRecover(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "administration", f.base, asks(2))
	change := object{"action": "policy.delete", "resourceId": policy.ID}
	named := []object{{"policyId": policy.ID, "version": 1}}
	body := object{"reason": "Everyone else left", "requirements": named}

	// Three developers can review, so nobody may skip them.
	proposal := f.request(t, f.root, change)
	refuse(t, f.root, "approval_possible", post, proposal+"/override", body)
	refuse(t, f.ada, "forbidden", post, proposal+"/override", body)

	// Two of them leave with approval. The last one alone can never satisfy the policy.
	for _, leaver := range []uuid.UUID{f.ben.id, f.cat.id} {
		f.execute(t, "DELETE FROM members WHERE user_id = $1", leaver)
	}

	refuse(t, f.root, "approval_required", remove, f.prefix+"/policies/"+policy.ID.String(), nil)
	refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
	expect[any](t, f.root, 200, post, proposal+"/override", body)
	expect[any](t, f.root, 201, post, f.prefix+"/grants", grantBody(f.ada.id, "viewer", f.base, nil))

	const audited = "SELECT count(*) FROM audits WHERE action = 'governance.overridden' AND outcome = 'succeeded'"

	if f.count(t, audited) != 1 || f.count(t, "SELECT count(*) FROM events WHERE type = 'attention.raised'") != 1 {
		t.Fatal("the recovery was not audited and announced")
	}
}
