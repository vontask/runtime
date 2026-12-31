package governance_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// provision returns the only instance of an application.
func (f *fixture) provision(t *testing.T, application uuid.UUID) uuid.UUID {
	t.Helper()

	expect[any](t, f.root, 200, put, f.prefix+"/applications/"+application.String()+"/targets/"+f.preview.String(),
		object{"replicas": 1, "provider": "docker"})

	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		for _, item := range expect[generated.InstancePage](t, f.root, 200, get, f.prefix+"/instances", nil).Items {
			if item.ApplicationID == application {
				return item.ID
			}
		}
	}

	t.Fatal("no instance was created")

	return uuid.Nil
}

// Access through a group or to one instance needs the same approvals as a grant on the application, by every way to it.
func TestInstanceAccessNeedsApproval(t *testing.T) {
	f := newFixture(t)
	near, far := f.provision(t, f.app), f.provision(t, f.far)
	grants, singles := f.prefix+"/grants", f.prefix+"/instance-grants"
	group := expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": f.base, "kind": "group", "slug": "both", "name": "Both"}).ID
	path := f.prefix + "/scopes/" + group.String() + "/contents"
	body := func(more object) object {
		more["subjectId"], more["subjectKind"], more["role"] = f.cat.id, "user", "operator"

		return more
	}

	expect[any](t, f.root, 200, patch, path, object{"version": 1, "includeInstanceIds": []uuid.UUID{far}})

	automatic := expect[generated.Grant](t, f.root, 201, post, grants,
		body(object{"scopeId": group, "included": "automatic"})).ID.String()
	approved := func(grant string) int {
		return f.count(t, "SELECT count(*) FROM instance_access WHERE grant_id = $1 AND state = 'approved'", grant)
	}

	f.policy(t, "administration", f.left, asks(1))

	// What the policy does not cover stays free of extra steps.
	elsewhere := expect[generated.InstanceGrant](t, f.root, 201, post, singles, body(object{"instanceId": far})).ID

	expect[any](t, f.root, 204, remove, singles+"/"+elsewhere.String(), nil)

	settle := func(change object) {
		t.Helper()

		proposal := f.request(t, f.root, change)

		refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
		approve(t, f.ben, proposal)

		if response := f.ben.Send(t, post, proposal+"/publish", nil); response.Status != 403 && response.Status != 404 {
			t.Fatalf("%s: a developer got %d: %s", change["action"], response.Status, response.Body)
		}

		expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	}

	refuse(t, f.root, "approval_required", post, singles, body(object{"instanceId": near}))
	settle(object{"action": "instance_grant.create", "instanceGrant": body(object{"instanceId": near})})

	// The edit is saved. The instance waits although the grant is automatic and the editor could give the access.
	expect[any](t, f.root, 200, patch, path, object{"version": 2, "includeInstanceIds": []uuid.UUID{near}})

	if approved(automatic) != 1 {
		t.Fatal("an edit gave access that the policy governs")
	}

	waiting := expect[generated.InstanceAccessRequestPage](t, f.root, 200, get, f.prefix+"/instance-access-requests", nil)

	if len(waiting.Items) != 1 || waiting.Items[0].Count != 1 {
		t.Fatalf("the requests are %+v", waiting.Items)
	}

	approval := object{"items": []object{{"requestId": waiting.Items[0].ID, "instanceIds": []uuid.UUID{near}}}}

	refuse(t, f.root, "approval_required", post, f.prefix+"/instance-access-requests/approve", approval)
	settle(object{"action": "instance_access.approve", "approval": approval})

	if approved(automatic) != 2 {
		t.Fatal("the approved proposal gave no access")
	}

	// Including the application would give the access at once, so the edit itself needs the approval.
	edit := object{"version": 3, "includeScopes": []object{{"scopeId": f.app}}, "removeInstanceIds": []uuid.UUID{near}}

	refuse(t, f.root, "approval_required", patch, path, edit)

	// Its publisher must hold the right to grant as well, not only its author.
	settle(object{"action": "group.update", "resourceId": group, "group": edit})

	if approved(automatic) != 2 || f.count(t, "SELECT count(*) FROM scope_inclusions WHERE group_id = $1", group) != 1 {
		t.Fatal("the approved proposal did not include the application")
	}

	location := grants + "/" + automatic

	refuse(t, f.root, "approval_required", patch, location, object{"included": "none"})
	settle(object{"action": "grant.update", "resourceId": automatic, "grantUpdate": object{"included": "approval"}})
	refuse(t, f.root, "approval_required", remove, location, nil)
	settle(object{"action": "grant.delete", "resourceId": automatic})

	if approved(automatic) != 0 {
		t.Fatal("the deleted grant left access behind")
	}
}
