package governance_test

import (
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Archiving, restoring, and deleting could each leave a policy behind, so they take every policy that covers the scope.
func TestArchivingNeedsApproval(t *testing.T) {
	f := newFixture(t)
	f.policy(t, "publication", f.left, asks(1))

	path := f.prefix + "/scopes/" + f.app.String()
	archive := object{"action": "scope.archive", "resourceId": f.app, "archival": object{}}
	restore := object{"action": "scope.restore", "resourceId": f.app, "restoration": object{}}
	deletion := object{"action": "scope.delete", "resourceId": f.app, "confirmation": "left/app"}

	carry := func(change object) {
		t.Helper()

		proposal := f.request(t, f.root, change)

		refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
		approve(t, f.ben, proposal)
		expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	}

	refuse(t, f.root, "approval_required", post, path+"/archive", object{})
	carry(archive)
	refuse(t, f.root, "approval_required", post, path+"/restore", object{})
	carry(restore)
	carry(archive)
	refuse(t, f.root, "approval_required", remove, path+"?confirm=left/app", nil)
	refuse(t, f.root, "confirmation_mismatch", post, f.prefix+"/proposals", object{
		"reason": "Because", "change": object{"action": "scope.delete", "resourceId": f.app, "confirmation": "app"},
	})
	carry(deletion)

	if scope := expect[generated.Scope](t, f.root, 200, get, path, nil); scope.DeletedAt == nil {
		t.Fatalf("the scope is %+v", scope)
	}

	// A scope that no policy covers needs nobody's approval.
	expect[any](t, f.root, 200, post, f.prefix+"/scopes/"+f.far.String()+"/archive", object{})
}

// An approval of a restoration covers what the applications would receive.
func TestRestorationApprovalIsBoundToItsOutcome(t *testing.T) {
	f := newFixture(t)
	f.publish(t, f.root, file(f.left, "a.txt", "one"))
	expect[any](t, f.root, 200, post, f.prefix+"/scopes/"+f.app.String()+"/archive", object{})
	f.policy(t, "administration", f.base, asks(1))

	proposal := f.request(t, f.root, object{
		"action": "scope.restore", "resourceId": f.app, "restoration": object{},
	})

	approve(t, f.ben, proposal)
	f.publish(t, f.root, file(f.left, "a.txt", "two"))
	refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
	approve(t, f.ben, proposal)
	f.publish(t, f.root, file(f.far, "b.txt", "unrelated"))
	expect[any](t, f.root, 200, post, proposal+"/publish", nil)
}
