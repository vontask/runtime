package governance_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (f *fixture) settle(t *testing.T) {
	t.Helper()

	for deadline := time.Now().Add(20 * time.Second); f.count(t, "SELECT count(*) FROM audit_queue") > 0; {
		if time.Now().After(deadline) {
			t.Fatal("the audit log was not sealed")
		}

		time.Sleep(50 * time.Millisecond)
	}
}

func (f *fixture) verify(t *testing.T) generated.AuditVerification {
	t.Helper()

	return expect[generated.AuditVerification](t, f.root, 200, get, f.prefix+"/audit/verification", nil)
}

func TestRestartingAnAuditLogNeedsApproval(t *testing.T) {
	f := newFixture(t)

	f.policy(t, "administration", f.base, asks(1))
	f.settle(t)

	// Someone with full control of the database changes a sealed record.
	err := database.Transact(t.Context(), f.control.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), "SET LOCAL session_replication_role = replica"); err != nil {
			return err
		}

		_, err := tx.Exec(t.Context(), `
			UPDATE audits SET action = 'scope.renamed' WHERE id = (SELECT id FROM audits WHERE workspace_id = $1 ORDER BY id LIMIT 1)`,
			f.workspace.ID)

		return err
	})

	if err != nil {
		t.Fatal(err)
	}

	found := f.verify(t)

	if found.Valid || found.Problem == nil {
		t.Fatalf("the change was not found: %+v", found)
	}

	restart := object{"reason": "Compared with the backup", "code": found.Problem.Code, "sequence": found.Problem.Sequence}

	refuse(t, f.root, "approval_required", post, f.prefix+"/audit/restart", restart)

	proposal := f.request(t, f.root, object{"action": "audit.restart", "restart": restart})

	refuse(t, f.root, "approval_required", post, proposal+"/publish", nil)
	approve(t, f.ben, proposal)
	expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	f.settle(t)

	after := f.verify(t)

	if !after.Valid || after.Intact || after.Breaks == nil || len(*after.Breaks) != 1 {
		t.Fatalf("got %+v", after)
	}

	if accepted := (*after.Breaks)[0]; accepted.Code != found.Problem.Code || string(accepted.Cause) != "review" {
		t.Errorf("got %+v", accepted)
	}
}

func TestAuditDestinationsNeedApproval(t *testing.T) {
	f := newFixture(t)

	f.policy(t, "administration", f.base, asks(1))

	path := f.prefix + "/audit/destinations"
	body := object{"name": "collector", "url": "https://collector.example.com/"}

	refuse(t, f.root, "approval_required", post, path, body)
	refuse(t, f.ada, "forbidden", post, path, body)

	created := expect[generated.Destination](t, f.root, 201, post, path, merge(body, object{"enabled": false}))
	item := path + "/" + created.ID.String()

	refuse(t, f.root, "approval_required", patch, item, object{"enabled": true})
	refuse(t, f.root, "approval_required", remove, item, nil)

	publish := func(change object) {
		proposal := f.request(t, f.root, change)

		approve(t, f.ben, proposal)
		expect[any](t, f.root, 200, post, proposal+"/publish", nil)
	}

	publish(object{"action": "destination.update", "resourceId": created.ID, "enabled": true})

	if !expect[generated.Destination](t, f.root, 200, get, item, nil).Enabled {
		t.Error("the destination was not enabled")
	}

	publish(object{"action": "destination.delete", "resourceId": created.ID})
	refuse(t, f.root, "not_found", get, item, nil)
	refuse(t, f.root, "not_found", get, path+"/"+uuid.NewString(), nil)
}
