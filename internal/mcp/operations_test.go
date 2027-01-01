package mcp_test

import (
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestOperationsToolsReadAndRun(t *testing.T) {
	h := newHarness(t)
	admin := h.connect(h.token(h.root, "agent", "admin"))

	datastore := create[generated.Datastore](t, h.root, h.prefix+"/datastores", object{
		"scopeId": h.space.RootScopeID, "name": "main-db", "engine": "postgres", "endpoint": object{},
	})

	listed := admin.call("find", object{"kind": "datastore"})["items"].([]any)

	if len(listed) != 1 || field(listed[0].(object), "id") != datastore.ID.String() {
		t.Fatalf("datastores: %v", listed)
	}

	detail := admin.call("inspect", object{"kind": "datastore", "id": datastore.ID.String()})

	if field(detail, "record", "name") != "main-db" || detail["related"].(object)["items"] == nil {
		t.Fatalf("datastore detail: %v", detail)
	}

	workflow := create[generated.Workflow](t, h.root, h.prefix+"/workflows", object{
		"scopeId": h.space.RootScopeID, "name": "quiet-check",
		"steps":   []object{{"kind": "wait", "seconds": 1}},
		"targets": []object{{"kind": "scope", "id": h.space.RootScopeID}},
	})

	listed = admin.call("find", object{"kind": "workflow"})["items"].([]any)

	if len(listed) != 1 || field(listed[0].(object), "id") != workflow.ID.String() {
		t.Fatalf("workflows: %v", listed)
	}

	detail = admin.call("inspect", object{"kind": "workflow", "id": workflow.ID.String()})

	if field(detail, "record", "name") != "quiet-check" || detail["related"].(object)["items"] == nil {
		t.Fatalf("workflow detail: %v", detail)
	}

	started := admin.call("manage_workflow", object{"action": "start", "workflow": workflow.ID.String()})
	runID := field(started, "record", "id")

	ended := admin.call("follow", object{"kind": "workflowRun", "id": runID, "waitSeconds": 10})

	if state := field(ended, "record", "state"); state != "succeeded" {
		t.Fatalf("workflow run ended as %q: %v", state, ended)
	}

	runs := admin.call("find", object{"kind": "workflowRun", "workflow": workflow.ID.String()})["items"].([]any)

	if len(runs) != 1 || field(runs[0].(object), "id") != runID {
		t.Fatalf("workflow runs: %v", runs)
	}

	backups := admin.call("find", object{"kind": "backup"})["items"].([]any)

	if len(backups) != 0 {
		t.Fatalf("backups: %v", backups)
	}

	bulk := admin.call("find", object{"kind": "bulkOperation"})["items"].([]any)

	if len(bulk) != 0 {
		t.Fatalf("bulk operations: %v", bulk)
	}

	preview := admin.call("preview_bulk", object{"scopeIds": []string{h.space.RootScopeID.String()}})

	if field(preview, "record", "digest") == "" {
		t.Fatalf("bulk preview: %v", preview)
	}

	admin.refuse("not_found", "manage_backup", object{
		"action": "delete", "backup": "00000000-0000-4000-8000-000000000001",
	})
	admin.refuse("usage", "manage_backup", object{"action": "protect", "backup": workflow.ID.String()})
	admin.refuse("not_found", "manage_bulk", object{
		"action": "pause", "bulk": "00000000-0000-4000-8000-000000000001",
	})
	admin.refuse("usage", "manage_bulk", object{"action": "start"})
}
