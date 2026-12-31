package server_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestBulkHoldAndReleaseReportEachInstance(t *testing.T) {
	yard := newYard(t)
	far := yard.scale(yard.far, 2)
	selection := object{"scopeIds": []uuid.UUID{yard.far}}
	confirmed := yard.confirm(yard.root, selection)
	path := yard.prefix + "/bulk-operations"

	refuse(t, yard.root, "invalid_request", post, path,
		object{"action": "hold", "selection": selection, "digest": confirmed.Digest})

	held := create[generated.BulkOperation](t, yard.root, path, object{
		"action": "hold", "selection": selection, "digest": confirmed.Digest, "reason": "maintenance",
		"parallel": 2,
	})

	finished := yard.awaits(held.ID, "every hold applied", func(found generated.BulkOperation) bool {
		return found.State == generated.BulkFinished
	})

	if finished.Counts.Total != 2 || finished.Counts.Succeeded != 2 || finished.Counts.Failed != 0 {
		t.Fatalf("bulk hold = %+v", finished)
	}

	for _, result := range yard.results(yard.root, held.ID) {
		if result.State != generated.ResultSucceeded || result.Error != nil {
			t.Errorf("hold result = %+v", result)
		}
	}

	for _, id := range far {
		listed := read[generated.HoldPage](t, yard.root, yard.prefix+"/holds?instanceId="+id.String())
		if len(listed.Items) != 1 || listed.Items[0].State != generated.HoldActive ||
			listed.Items[0].InstanceID == nil || *listed.Items[0].InstanceID != id {
			t.Fatalf("holds of %s = %+v", id, listed.Items)
		}

		instance := read[generated.Instance](t, yard.root, yard.prefix+"/instances/"+id.String())
		if instance.Desired.Running || instance.Holds == nil || len(*instance.Holds) != 1 {
			t.Fatalf("held instance = %+v", instance)
		}
	}

	if count := count(t, yard.control, "SELECT count(*) FROM instances WHERE application_id = $1 AND desired_running", yard.far); count != 0 {
		t.Fatalf("%d held instances still want to run", count)
	}

	again := create[generated.BulkOperation](t, yard.root, path, object{
		"action": "hold", "selection": selection, "digest": confirmed.Digest, "reason": "again", "parallel": 2,
	})

	yard.awaits(again.ID, "already held results", func(found generated.BulkOperation) bool {
		return found.State == generated.BulkFinished && found.Counts.Skipped == 2
	})

	for _, result := range yard.results(yard.root, again.ID) {
		if result.State != generated.ResultSkipped || result.Error == nil || result.Error.Code != "hold_active" {
			t.Errorf("repeated hold result = %+v", result)
		}
	}

	released := create[generated.BulkOperation](t, yard.root, path, object{
		"action": "release", "selection": selection, "digest": confirmed.Digest, "reason": "done", "parallel": 2,
	})

	yard.awaits(released.ID, "every hold released", func(found generated.BulkOperation) bool {
		return found.State == generated.BulkFinished
	})

	for _, id := range far {
		listed := read[generated.HoldPage](t, yard.root,
			yard.prefix+"/holds?instanceId="+id.String()+"&active=true")
		if len(listed.Items) != 0 {
			t.Fatalf("released instance still has active holds %+v", listed.Items)
		}
	}

}

func TestHoldRefusesSessionsAndWorkflowSteps(t *testing.T) {
	yard := newYard(t)
	instances := yard.scale(yard.near, 1)
	yard.deploy(yard.near)
	instance := instances[0]

	hold := create[generated.Hold](t, yard.root, yard.prefix+"/holds",
		object{"instanceId": instance, "reason": "maintenance"})

	if hold.State != generated.HoldActive {
		t.Fatalf("hold = %+v", hold)
	}

	refuse(t, yard.root, "instance_held", get, yard.prefix+"/instances/"+instance.String()+"/files", nil)
	refuse(t, yard.root, "instance_held", post, yard.prefix+"/instances/"+instance.String()+"/console/commands",
		object{"command": "say hello"})
	refuse(t, yard.root, "instance_held", get, yard.prefix+"/instances/"+instance.String()+"/console/stream", nil)
	refuse(t, yard.root, "instance_held", get, yard.prefix+"/instances/"+instance.String()+"/files/text?path=a.txt", nil)

	workflow := create[generated.Workflow](t, yard.root, yard.prefix+"/workflows", object{
		"scopeId": yard.near, "name": "start held",
		"steps":   []object{{"kind": "power", "action": "start"}},
		"targets": []object{{"kind": "scope", "id": yard.near}},
	})

	run := controltest.Expect[generated.WorkflowRun](t, yard.root, 202, post,
		yard.prefix+"/workflows/"+workflow.ID.String()+"/runs", object{})

	eventually(t, "workflow run to end", func() bool {
		var state string
		if err := yard.control.Pool.QueryRow(t.Context(),
			"SELECT state FROM workflow_runs WHERE id = $1", run.ID).Scan(&state); err != nil {
			t.Fatal(err)
		}

		return state == "failed" || state == "succeeded" || state == "cancelled"
	})

	var state, code string
	if err := yard.control.Pool.QueryRow(t.Context(),
		"SELECT state, coalesce(code, '') FROM workflow_instance_results WHERE run_id = $1 AND instance_id = $2",
		run.ID, instance).Scan(&state, &code); err != nil {
		t.Fatal(err)
	}

	if code != "instance_held" || (state != "failed" && state != "refused") {
		t.Fatalf("workflow instance result is %s %s", state, code)
	}
}
