package server_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Change hooks over several instances are counted like every bulk operation, and a repetition runs the same hooks.
func TestBulkOperationsRunChangeHooks(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 4)

	yard.deploy(yard.near)
	execute(t, yard.control, "UPDATE agents SET capabilities = '{change_hooks}' WHERE workspace_id = $1", yard.space.ID)
	succeed(t, yard.root, 201, post, yard.prefix+"/holds", object{"instanceId": near[0], "reason": "investigation"})

	named := object{"select": "named", "names": []string{"tide"}}
	selection := object{"instanceIds": near}
	begun := yard.begin(yard.root, selection,
		object{"action": "run-hooks", "hooks": named, "parallel": 3, "failureLimit": 3})

	yard.awaits(begun.ID, "the start", func(found generated.BulkOperation) bool {
		return found.Counts.Running == 3 && found.Counts.Skipped == 1
	})

	if result := yard.results(yard.root, begun.ID)[near[0]]; result.Error == nil || result.Error.Code != "instance_held" {
		t.Errorf("the held instance has %+v", result)
	}

	yard.end("failed", near[1])
	yard.end("succeeded")

	finished := yard.awaits(begun.ID, "the end", func(found generated.BulkOperation) bool { return found.FinishedAt != nil })

	if finished.Counts.Succeeded != 2 || finished.Counts.Failed != 1 || finished.Counts.Skipped != 1 {
		t.Fatalf("the operation is %+v", finished)
	}

	again := create[generated.BulkOperation](t, yard.root, yard.bulk(begun.ID, "/retry"), nil)

	yard.awaits(again.ID, "the repetition", func(found generated.BulkOperation) bool { return found.Counts.Running == 1 })

	repeated := yard.results(yard.root, again.ID)

	if len(repeated) == 0 || repeated[near[1]].OperationID == nil {
		t.Fatalf("the repetition has %+v", repeated)
	}

	chosen := count(t, yard.control, `SELECT count(*) FROM operations WHERE id = $1 AND kind = 'run-hooks'
		AND hook_selection->>'select' = 'named' AND hook_selection->'names' = '["tide"]'`,
		*repeated[near[1]].OperationID)

	if chosen != 1 {
		t.Error("the repetition runs other hooks")
	}

	// Without room for a failure, the operation stops before the next instance.
	yard.end("succeeded")
	succeed(t, yard.root, 201, post, yard.prefix+"/holds", object{"instanceId": near[3], "reason": "investigation"})

	limited := yard.begin(yard.root, object{"instanceIds": []uuid.UUID{near[1], near[2]}},
		object{"action": "run-hooks", "hooks": named, "parallel": 1, "batchSize": 1, "failureLimit": 0})

	yard.awaits(limited.ID, "the start", func(found generated.BulkOperation) bool { return found.Counts.Running == 1 })
	yard.end("failed")

	paused := yard.awaits(limited.ID, "the limit of failures", func(found generated.BulkOperation) bool {
		return found.State == "paused"
	})

	if paused.Code == nil || *paused.Code != "failure_limit" || paused.Counts.Pending != 1 {
		t.Fatalf("the operation is %+v", paused)
	}
}
