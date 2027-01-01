package governance_test

import (
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const auditedQuotas = "SELECT count(*) FROM audits WHERE action = $1 AND outcome = 'succeeded'"

func quotaBody(scope uuid.UUID, limit int) object {
	return object{"scopeId": scope, "resource": "groups", "limit": limit}
}

func (f *fixture) quota(t *testing.T, scope uuid.UUID, limit int) generated.Quota {
	t.Helper()

	return expect[generated.Quota](t, f.root, 201, post, f.prefix+"/quotas", quotaBody(scope, limit))
}

func TestQuotaChangesWithoutPolicy(t *testing.T) {
	f := newFixture(t)

	// A policy beside the quota's scope does not cover it.
	f.policy(t, "administration", f.right, asks(1))

	quota := f.quota(t, f.left, 3)
	path := f.prefix + "/quotas/" + quota.ID.String()

	expect[generated.Quota](t, f.root, 200, put, path, object{"limit": 4})
	expect[any](t, f.root, 204, remove, path, nil)
}

func TestQuotaChangesNeedApproval(t *testing.T) {
	f := newFixture(t)
	quota := f.quota(t, f.app, 3)
	path := f.prefix + "/quotas/" + quota.ID.String()

	// The policy sits on a group above the quota's application.
	f.policy(t, "administration", f.left, asks(1))

	detail := refuse(t, f.root, "approval_required", post, f.prefix+"/quotas", quotaBody(f.left, 1))

	if (*detail.Details)["requirements"] == nil {
		t.Fatalf("no requirements: %+v", detail)
	}

	refuse(t, f.root, "approval_required", put, path, object{"limit": 9})
	refuse(t, f.root, "approval_required", put, path, object{"limit": 1})
	refuse(t, f.root, "approval_required", remove, path, nil)
	refuse(t, f.root, "quota_exists", post, f.prefix+"/proposals", object{
		"reason": "Twice", "change": object{"action": "quota.create", "quota": quotaBody(f.app, 8)},
	})

	create := object{"action": "quota.create", "quota": quotaBody(f.left, 5)}
	proposal := f.request(t, f.root, create)

	refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
	refuse(t, f.root, "approval_not_counted", post, proposal+"/approve", digests(read(t, f.root, proposal).Readiness))
	refuse(t, f.ben, "proposal_changed", post, proposal+"/approve", object{"content": "other", "impact": "other"})

	reviewed := approve(t, f.ben, proposal)
	subject := reviewed.Change.QuotaSubject

	if subject == nil || *subject.ProposedLimit != 5 || *subject.ScopePath == "" || subject.Used != nil {
		t.Fatalf("subject for a reviewer = %+v", subject)
	}

	if used := read(t, f.root, proposal).Change.QuotaSubject.Used; used == nil {
		t.Fatal("a policy manager sees no usage")
	}

	expect[any](t, f.root, 200, post, proposal+"/publish", nil)

	// The approval was spent on that one request.
	further := quotaBody(f.left, 5)
	further["resource"] = "templates"
	refuse(t, f.root, "approval_required", post, f.prefix+"/quotas", further)

	update := f.request(t, f.root, object{
		"action": "quota.update", "resourceId": quota.ID, "quotaUpdate": object{"limit": 7},
	})
	stale := f.request(t, f.root, object{"action": "quota.delete", "resourceId": quota.ID})

	approve(t, f.ben, update)
	approve(t, f.ben, stale)
	expect[any](t, f.root, 200, post, update+"/publish", nil)

	// The quota changed since the deletion was approved.
	refuse(t, f.root, "approval_required", post, stale+"/publish", nil)

	if current := read(t, f.root, stale).Change.QuotaSubject.CurrentLimit; current == nil || *current != 7 {
		t.Fatalf("current limit = %v", current)
	}

	approve(t, f.ben, stale)
	expect[any](t, f.root, 200, post, stale+"/publish", nil)

	// A closed proposal still says what it was about after the quota went.
	if closed := read(t, f.root, stale).Change.QuotaSubject; closed == nil || closed.Resource != "groups" {
		t.Fatalf("closed subject = %+v", closed)
	}

	for _, action := range []string{"quota.updated", "quota.deleted"} {
		if f.count(t, auditedQuotas, action) != 1 {
			t.Fatalf("%s was not audited once", action)
		}
	}
}

func TestQuotaApprovalLapsesWithItsPolicy(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "administration", f.base, asks(1))
	proposal := f.request(t, f.root, object{"action": "quota.create", "quota": quotaBody(f.app, 5)})

	approve(t, f.ben, proposal)

	tightened := f.request(t, f.root, object{
		"action": "policy.update", "resourceId": policy.ID, "update": object{"version": 1, "settings": asks(2)},
	})

	approve(t, f.ben, tightened)
	expect[any](t, f.root, 200, post, tightened+"/publish", nil)
	refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
	approve(t, f.cat, proposal)
	expect[any](t, f.root, 200, post, proposal+"/publish", nil)
}

func TestQuotaOverrideAndHiddenPrincipal(t *testing.T) {
	f := newFixture(t)
	policy := f.policy(t, "administration", f.base, asks(5))
	body := quotaBody(f.app, 2)
	body["principalKind"], body["principalId"] = "user", f.ada.id
	proposal := f.request(t, f.root, object{"action": "quota.create", "quota": body})

	seen := read(t, f.ben, proposal).Change

	if seen.Quota.PrincipalID != nil || seen.QuotaSubject.PrincipalID != nil || seen.QuotaSubject.PrincipalName != nil {
		t.Fatalf("a developer learned the principal: %+v", seen.QuotaSubject)
	}

	if own := read(t, f.ada, proposal).Change; own.QuotaSubject.PrincipalID == nil {
		t.Fatal("the principal cannot see that the quota is theirs")
	}

	expect[any](t, f.root, 200, post, proposal+"/override", object{
		"reason": "Nobody else can approve", "requirements": []object{{"policyId": policy.ID, "version": 1}},
	})

	if f.count(t, "SELECT count(*) FROM quotas WHERE principal_id = $1", f.ada.id) != 1 {
		t.Fatal("the overridden quota was not created")
	}
}

func TestQuotaProposalIsUsedOnce(t *testing.T) {
	f := newFixture(t)
	quota := f.quota(t, f.app, 3)

	f.policy(t, "administration", f.base, asks(1))

	proposal := f.request(t, f.root, object{
		"action": "quota.update", "resourceId": quota.ID, "quotaUpdate": object{"limit": 8},
	})

	approve(t, f.ben, proposal)

	var group sync.WaitGroup

	statuses := make([]int, 2)

	for index := range statuses {
		group.Go(func() {
			statuses[index] = f.root.Send(t, post, proposal+"/publish", nil).Status
		})
	}

	group.Wait()

	for _, status := range statuses {
		if status != 200 && status != 409 {
			t.Fatalf("statuses = %v", statuses)
		}
	}

	if f.count(t, auditedQuotas, "quota.updated") != 1 {
		t.Fatalf("one approval changed the quota more than once: %v", statuses)
	}
}
