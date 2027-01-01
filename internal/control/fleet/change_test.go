package fleet_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func (stage *stage) released(t *testing.T) generated.Release {
	t.Helper()

	return call[generated.Release](t, stage.tenant, 201, http.MethodPost, "/releases",
		object{"applicationId": stage.application, "environmentId": stage.env})
}

func TestLiveDeploymentIsRequestedWithAModeForChangeHooks(t *testing.T) {
	stage := newStage(t, 1, false)
	stage.publish(t, stage.file("live/config.yml", "level: 2\n"))
	request := object{"releaseId": stage.released(t).ID, "live": true, "changeHooks": "deferred"}
	made := call[generated.Deployment](t, stage.tenant, 201, http.MethodPost, "/deployments", request)

	if !made.Live || made.ChangeHooks == nil || *made.ChangeHooks != generated.ModeDeferred {
		t.Fatalf("unexpected deployment %+v", made)
	}

	operation := stage.live(t)

	if operation.ChangeHooks != "deferred" {
		t.Fatalf("the agent was told %q", operation.ChangeHooks)
	}

	stage.publish(t, object{"scopeId": stage.application, "kind": "workload", "path": "workload",
		"workload": object{"image": "app:2"}})
	request = object{"releaseId": stage.released(t).ID, "live": true}
	stage.refuse(t, "restart_required", http.MethodPost, "/deployments", request)
}

func TestRunningHooksNeedsControlAndACapableAgent(t *testing.T) {
	stage := newStage(t, 1, false)
	instance := stage.instances(t)[0].ID.String()
	path := "/instances/" + instance + "/commands"
	command := object{"action": "run-hooks", "hooks": object{"select": "named", "names": []string{"tide"}}}
	stage.refuse(t, "hooks_unsupported", http.MethodPost, path, command)

	stage.agent.capabilities = append(stage.agent.capabilities, protocol.CapabilityChangeHooks)
	stage.agent.report(t)
	stage.refuse(t, "invalid_request", http.MethodPost, path, object{"action": "run-hooks"})
	stage.refuse(t, "invalid_request", http.MethodPost, path,
		object{"action": "restart", "hooks": object{"select": "pending"}})

	stage.world.exec(t, "UPDATE grants SET role = 'viewer' WHERE workspace_id = $1", stage.id)
	stage.refuse(t, "forbidden", http.MethodPost, path, command)
	stage.world.exec(t, "UPDATE grants SET role = 'operator' WHERE workspace_id = $1", stage.id)

	queued := call[generated.Operation](t, stage.tenant, 202, http.MethodPost, path, command)
	operation := stage.agent.must(t)

	if operation.Kind != protocol.KindRunHooks || operation.Selection == nil ||
		operation.Selection.Select != protocol.SelectNamed || len(operation.Selection.Names) != 1 {
		t.Fatalf("unexpected operation %+v", operation)
	}

	// An agent is not trusted to keep within bounds, so only what is known and well formed is stored.
	reported := []protocol.HookOutcome{
		{Name: "tide", State: protocol.OutcomeSucceeded, Files: -5},
		{Name: "tide", State: protocol.OutcomeFailed},
		{Name: "Not A Name", State: protocol.OutcomeSucceeded},
		{Name: "unknown", State: "exploded"},
		{Name: strings.Repeat("a", 5000), State: protocol.OutcomeSucceeded},
	}

	for index := range 500 {
		name := fmt.Sprintf("rule-%d", index)
		reported = append(reported, protocol.HookOutcome{Name: name, State: protocol.OutcomeDeferred})
	}

	seen := stage.agent.instances[operation.InstanceID]
	seen.PendingHooks = []protocol.PendingHook{
		{Name: "tide", Reason: protocol.PendingFailed},
		{Name: "../x", Reason: protocol.PendingFailed},
		{Name: "other", Reason: "bored"},
	}
	stage.agent.instances[operation.InstanceID] = seen
	status, content := stage.agent.result(t, operation, protocol.Result{
		Status: protocol.StatusSucceeded, Instance: &seen, Hooks: reported,
	})

	if status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}

	stage.agent.report(t)

	found := call[generated.Operation](t, stage.tenant, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)

	if found.ChangeHooks == nil {
		t.Fatal("no outcome was stored")
	}

	outcomes := *found.ChangeHooks

	if len(outcomes) >= protocol.HookLimit || outcomes[0].Name != "tide" || outcomes[0].Files != 0 {
		t.Fatalf("stored %d outcomes, first %+v", len(outcomes), outcomes[0])
	}

	pending := stage.instances(t)[0].Observed.PendingHooks

	if pending == nil || len(*pending) != 1 || (*pending)[0].Name != "tide" {
		t.Fatalf("stored pending hooks %+v", pending)
	}
}

func TestAHeldInstanceRunsNoChangeHooks(t *testing.T) {
	stage := newStage(t, 1, false)
	instance := stage.instances(t)[0].ID
	path := "/instances/" + instance.String() + "/commands"
	command := object{"action": "run-hooks", "hooks": object{"select": "pending"}}
	stage.agent.capabilities = append(stage.agent.capabilities, protocol.CapabilityChangeHooks)
	stage.agent.report(t)
	queued := call[generated.Operation](t, stage.tenant, 202, http.MethodPost, path, command)
	stage.createHold(t, object{"instanceId": instance, "reason": "investigation"})

	cancelled := call[generated.Operation](t, stage.tenant, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)

	if cancelled.State != generated.OperationStateCancelled || text(cancelled.Code) != "instance_held" {
		t.Fatalf("the queued command is %+v", cancelled)
	}

	stage.refuse(t, "instance_held", http.MethodPost, path, command)
}
