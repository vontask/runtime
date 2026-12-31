package fleet_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func (tenant *tenant) restarts() string {
	return "/applications/" + tenant.application.String() + "/targets/" + tenant.env.String() + "/restarts"
}

func (tenant *tenant) restart(t *testing.T) generated.Deployment {
	t.Helper()
	return call[generated.Deployment](t, tenant, 201, http.MethodPost, tenant.restarts(), nil)
}

// guarded stores a release that stops after the given failures and may return the previous one.
func (tenant *tenant) guarded(t *testing.T, name string, threshold int, rollback bool) uuid.UUID {
	t.Helper()
	return tenant.shape(t, tenant.application, name, func(workload *release.Workload) {
		workload.Resources.MemoryBytes = mebibyte
		workload.Rollout = release.Rollout{FailureThreshold: threshold, Rollback: rollback}
	})
}

func (tenant *tenant) deployments(t *testing.T) []generated.Deployment {
	t.Helper()
	return call[generated.DeploymentPage](t, tenant, 200, http.MethodGet, "/deployments", nil).Items
}

func TestRestartKeepsWithinItsAllowanceAndChangesNoRelease(t *testing.T) {
	world := newGoverned(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.refuse(t, "not_found", http.MethodPost, main.restarts(), nil)
	main.scale(t, 3, 1)
	main.refuse(t, "not_deployed", http.MethodPost, main.restarts(), nil)
	first := main.serving(t, 3, 1, agent)
	asked := len(world.gate.seen)
	deployment := main.restart(t)
	if deployment.Kind != generated.DeploymentKindRestart || deployment.ReleaseID != first || deployment.Progress.Total != 3 {
		t.Fatalf("unexpected restart %+v", deployment)
	}
	main.refuse(t, "deployment_active", http.MethodPost, main.restarts(), nil)
	for step := range 3 {
		operation := agent.must(t)
		if operation.Kind != protocol.KindRestart || operation.Release != nil || !operation.Running {
			t.Fatalf("unexpected operation %+v", operation)
		}
		if agent.claim(t) != nil {
			t.Fatalf("step %d restarted a second instance", step)
		}
		agent.succeed(t, operation)
	}
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	if len(world.gate.seen) != asked {
		t.Fatal("a restart asked the gate")
	}
	if drain(t, agent) != 0 || *main.scale(t, 3, 1).ActiveReleaseID != first {
		t.Fatal("a restart changed the release")
	}
}

func TestRestartLeavesStoppedInstancesAloneAndCanBeCancelled(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 4, 1, agent)
	instances := main.instances(t)
	command := func(instance generated.Instance, action string) {
		call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+instance.ID.String()+"/commands", object{"action": action})
		drain(t, agent)
	}
	command(instances[0], "stop")
	deployment := main.restart(t)
	if deployment.Progress.Total != 3 {
		t.Fatalf("the restart covers %d instances", deployment.Progress.Total)
	}
	held := agent.must(t)
	if held.InstanceID == instances[0].ID.String() {
		t.Fatal("a stopped instance was restarted")
	}
	last := instances[3]
	if last.ID.String() == held.InstanceID {
		last = instances[2]
	}
	call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+last.ID.String()+"/commands", object{"action": "stop"})
	if found := main.deployment(t, deployment.ID); found.Progress.Total != 2 {
		world.reconcile(t)
		if found = main.deployment(t, deployment.ID); found.Progress.Total != 2 {
			t.Fatalf("an instance that was stopped stays in the restart: %+v", found)
		}
	}
	call[generated.Deployment](t, main, 202, http.MethodPost, "/deployments/"+deployment.ID.String()+"/cancel", nil)
	agent.succeed(t, held)
	drain(t, agent)
	main.expect(t, deployment.ID, generated.DeploymentStateCancelled)
	for _, instance := range main.instances(t) {
		if *instance.Desired.ReleaseID != first {
			t.Fatal("cancelling a restart changed a desired release")
		}
	}
}

func TestCommandDoesNotWithdrawAnApplicationRestart(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	deployment := main.restart(t)
	instance := main.instances(t)[0]
	call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+instance.ID.String()+"/commands", object{"action": "restart"})
	if count := drain(t, agent); count != 2 {
		t.Fatalf("%d operations ran", count)
	}
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
}

func TestRestartStopsAfterAFailure(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 3, 1, agent)
	deployment := main.restart(t)
	agent.fail(t, agent.must(t), "drain_failed", "the proxy refused")
	if drain(t, agent) != 0 {
		t.Fatal("the restart continued after a failure")
	}
	found := main.expect(t, deployment.ID, generated.DeploymentStateFailed)
	if !strings.Contains(text(found.Message), "the proxy refused") || len(main.deployments(t)) != 2 {
		t.Fatalf("unexpected restart %+v", found)
	}
	if *main.instances(t)[0].Desired.ReleaseID != first {
		t.Fatal("a failed restart changed a desired release")
	}
	if code := query[string](t, world, "SELECT code FROM audits WHERE action = 'operation.finished' AND outcome = 'failed'"); code != "drain_failed" {
		t.Fatalf("the audit log says %s", code)
	}
}

func TestRestartWaitsForADisconnectedAgent(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 2, 1, agent)
	world.clock.advance(protocol.ReportDeadline + time.Second)
	deployment := main.restart(t)
	world.reconcile(t)
	if found := main.expect(t, deployment.ID, generated.DeploymentStatePending); !strings.Contains(text(found.Message), "2 on an agent that is not reporting") {
		t.Fatalf("unexpected message %s", text(found.Message))
	}
	if count := query[int](t, world, "SELECT count(*) FROM operations WHERE state = 'queued'"); count != 0 {
		t.Fatal("work was queued for an agent that is not there")
	}
	agent.report(t)
	world.reconcile(t)
	if drain(t, agent) != 2 {
		t.Fatal("the restart did not continue")
	}
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
}

func TestThresholdAllowsFailuresButNeverActivates(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 4, 1, agent)
	deployment := main.deploy(t, main.guarded(t, "second", 2, false))
	agent.fail(t, agent.must(t), "start_failed", "one")
	agent.succeed(t, agent.must(t))
	agent.fail(t, agent.must(t), "start_failed", "two")
	if drain(t, agent) != 0 {
		t.Fatal("the rollout went on beyond its threshold")
	}
	found := main.expect(t, deployment.ID, generated.DeploymentStateFailed)
	if found.Progress.Failed != 2 || found.Progress.Succeeded != 1 || found.FailureThreshold != 2 {
		t.Fatalf("unexpected deployment %+v", found)
	}
	third := main.deploy(t, main.guarded(t, "third", 2, false))
	agent.fail(t, agent.must(t), "start_failed", "one")
	if drain(t, agent) != 3 {
		t.Fatal("one failure below the threshold stopped the rollout")
	}
	main.expect(t, third.ID, generated.DeploymentStateFailed)
	if *main.scale(t, 4, 1).ActiveReleaseID != first {
		t.Fatal("a release that failed somewhere became active")
	}
}

func TestThresholdNeverOutweighsTheAllowance(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 3, 1, agent)
	deployment := main.deploy(t, main.guarded(t, "second", 3, false))
	operation := agent.must(t)
	seen := agent.instances[operation.InstanceID]
	seen.State, seen.Ready = protocol.StateFailed, false
	agent.instances[operation.InstanceID] = seen
	status, content := agent.result(t, operation, protocol.Result{
		Status: protocol.StatusFailed, Code: "start_failed", Message: "gone", Instance: &seen,
	})
	if status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
	if agent.claim(t) != nil {
		t.Fatal("a second instance was taken down")
	}
	main.expect(t, deployment.ID, generated.DeploymentStateFailed)
}

func TestFailedDeploymentReturnsThePreviousReleaseOnce(t *testing.T) {
	world := newGoverned(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.guarded(t, "first", 1, true)
	main.scale(t, 3, 1)
	main.deploy(t, first)
	drain(t, agent)
	failed := main.deploy(t, main.guarded(t, "second", 1, true))
	agent.succeed(t, agent.must(t))
	agent.fail(t, agent.must(t), "start_failed", "it exited")
	main.expect(t, failed.ID, generated.DeploymentStateFailed)
	reversal := main.deployments(t)[0]
	if reversal.RollbackOf == nil || *reversal.RollbackOf != failed.ID || reversal.ReleaseID != first || reversal.Author.ID == nil || *reversal.Author.ID != main.user {
		t.Fatalf("unexpected rollback %+v", reversal)
	}
	if last := world.gate.seen[len(world.gate.seen)-1]; last.Release != first {
		t.Fatal("the rollback did not pass the gate")
	}

	// The previous release fails too, and nothing alternates.
	agent.fail(t, agent.must(t), "start_failed", "this one exits as well")
	world.reconcile(t)
	if drain(t, agent) != 0 || len(main.deployments(t)) != 3 {
		t.Fatal("a failed rollback caused more work")
	}
	main.expect(t, reversal.ID, generated.DeploymentStateFailed)
}

func TestRollbackFollowsPolicy(t *testing.T) {
	for _, item := range []struct {
		name     string
		decision fleet.Decision
	}{{"held", fleet.DecisionHold}, {"refused", fleet.DecisionRefuse}} {
		t.Run(item.name, func(t *testing.T) {
			world := newGoverned(t)
			main := world.main
			agent := main.enrol(t, "one", 100*mebibyte)
			first := main.serving(t, 2, 1, agent)
			failed := main.deploy(t, main.guarded(t, "second", 1, true))
			agent.succeed(t, agent.must(t))
			operation := agent.must(t)

			// A policy that cannot be read delays the ending instead of losing the rollback.
			world.gate.set(fleet.DecisionAllow, errors.New("policy table is on fire"))
			agent.fail(t, operation, "start_failed", "it exited")
			main.expect(t, failed.ID, generated.DeploymentStateRunning)

			world.gate.set(item.decision, nil)
			world.reconcile(t)
			found := main.expect(t, failed.ID, generated.DeploymentStateFailed)
			made := main.deployments(t)
			if drain(t, agent) != 0 {
				t.Fatal("the rollback ran without permission")
			}
			if item.decision == fleet.DecisionRefuse {
				if len(made) != 2 || !strings.Contains(text(found.Message), "rollback did not start") || !strings.Contains(text(found.Message), "it exited") {
					t.Fatalf("unexpected ending %s with %d deployments", text(found.Message), len(made))
				}
				if count := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'deployment.created' AND outcome = 'denied'"); count != 1 {
					t.Fatalf("%d refusals were audited", count)
				}
				return
			}
			if made[0].State != generated.DeploymentStateAwaitingApproval || made[0].ReleaseID != first {
				t.Fatalf("unexpected rollback %+v", made[0])
			}
			world.gate.set(fleet.DecisionAllow, nil)
			if err := main.start(t, made[0].ID); err != nil {
				t.Fatal(err)
			}
			drain(t, agent)
			main.expect(t, made[0].ID, generated.DeploymentStateSucceeded)
		})
	}
}

func TestNothingIsRolledBackWithoutReason(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 2, 1, agent)

	// The agent has already returned the only instance that was touched.
	main.deploy(t, main.guarded(t, "second", 1, true))
	agent.fail(t, agent.must(t), "start_failed", "it exited")
	if count := len(main.deployments(t)); count != 2 {
		t.Fatalf("%d deployments exist", count)
	}

	// A person who cancels has decided what happens next.
	cancelled := main.deploy(t, main.guarded(t, "third", 1, true))
	agent.succeed(t, agent.must(t))
	operation := agent.must(t)
	call[generated.Deployment](t, main, 202, http.MethodPost, "/deployments/"+cancelled.ID.String()+"/cancel", nil)
	agent.fail(t, operation, "start_failed", "it exited")
	main.expect(t, cancelled.ID, generated.DeploymentStateFailed)
	if count := len(main.deployments(t)); count != 3 {
		t.Fatalf("%d deployments exist", count)
	}
}

func TestBatchReportsEachInstance(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 2, 1, agent)
	other := world.tenant(t, "other")
	instances := main.instances(t)
	unknown := uuid.New()
	body := object{"action": "stop", "instanceIds": []uuid.UUID{instances[0].ID, unknown, instances[1].ID}}
	result := call[generated.InstanceBatchResult](t, main, 200, http.MethodPost, "/instances/commands", body)
	if len(result.Items) != 3 || result.Items[0].Operation == nil || result.Items[2].Operation == nil {
		t.Fatalf("unexpected result %+v", result)
	}
	if refused := result.Items[1]; refused.InstanceID != unknown || refused.Operation != nil || refused.Error.Code != "not_found" {
		t.Fatalf("unexpected refusal %+v", refused)
	}
	if count := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'instance.commanded' AND outcome = 'denied' AND resource_id = $1", unknown); count != 1 {
		t.Fatalf("%d refusals were audited", count)
	}
	if drain(t, agent) != 2 {
		t.Fatal("the instances were not stopped")
	}
	foreign := call[generated.InstanceBatchResult](t, other, 200, http.MethodPost, "/instances/commands", body)
	for _, item := range foreign.Items {
		if item.Error == nil || item.Error.Code != "not_found" {
			t.Fatalf("another workspace reached %+v", item)
		}
	}
	world.exec(t, "UPDATE grants SET role = 'viewer' WHERE workspace_id = $1", main.id)
	main.refuse(t, "forbidden", http.MethodPost, "/instances/commands", body)
	main.refuse(t, "forbidden", http.MethodPost, main.restarts(), nil)
	main.refuse(t, "invalid_request", http.MethodPost, "/instances/commands", object{"action": "stop", "instanceIds": []uuid.UUID{}})
}

func TestHookEventsKeepOnlyWhatIsRecognised(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	main.restart(t)
	operation := agent.must(t)
	at := time.Now()
	status, content := agent.result(t, operation, protocol.Result{
		Status: protocol.StatusFailed, Code: "drain_failed", Events: []protocol.Event{
			{Sequence: 1, Stage: "drain", Message: "output", At: at, Hook: &protocol.Passage{
				Phase: release.PhaseDrain, Kind: release.HookHTTP, State: protocol.PassageFailed, Code: "hook_timed_out", Try: 2, Milliseconds: 1500,
			}},
			{Sequence: 2, Stage: "drain", Message: "odd", At: at, Hook: &protocol.Passage{Phase: "explode", Kind: "http", State: "failed"}},
			{Sequence: 3, Stage: "stop", Message: "plain", At: at},
		},
	})
	if status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
	events := *call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+operation.ID, nil).Events
	if len(events) != 3 || events[1].Hook != nil || events[1].Message != "odd" || events[2].Hook != nil {
		t.Fatalf("unexpected events %+v", events)
	}
	if hook := events[0].Hook; hook == nil || hook.Phase != "drain" || *hook.Code != "hook_timed_out" || hook.Try != 2 || hook.Milliseconds != 1500 {
		t.Fatalf("unexpected hook %+v", hook)
	}
}

func TestConsoleHookNeedsTheCapability(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	deployment := main.deploy(t, main.shape(t, main.application, "second", func(workload *release.Workload) {
		workload.Hooks.Drain = &release.Hook{Kind: release.HookConsole, Input: "save-all"}
		workload.Hooks.Restore = &release.Hook{Kind: release.HookConsole, Input: "save-on"}
	}))
	if found := main.expect(t, deployment.ID, generated.DeploymentStateFailed); !strings.Contains(text(found.Message), "does not support console") {
		t.Fatalf("unexpected message %s", text(found.Message))
	}
}
