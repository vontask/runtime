package fleet_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const mebibyte = 1 << 20

// serving starts a target whose replicas all run one release.
func (tenant *tenant) serving(t *testing.T, replicas, allowance int, machines ...*machine) uuid.UUID {
	t.Helper()
	first := tenant.release(t, tenant.application, "first", mebibyte)
	tenant.scale(t, replicas, allowance)
	deployment := tenant.deploy(t, first)
	drain(t, machines...)
	tenant.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	return first
}

func TestRolloutKeepsWithinItsAllowance(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 3, 1, agent)
	if status := main.scale(t, 3, 1); *status.ActiveReleaseID != first || status.Status.Ready != 3 {
		t.Fatalf("unexpected target %+v", status)
	}
	second := main.release(t, main.application, "second", mebibyte)
	deployment := main.deploy(t, second)
	for step := range 3 {
		operation := agent.must(t)
		if operation.Release.Secrets["PASSWORD"] != secretValue {
			t.Fatal("the agent did not receive its secret")
		}
		if agent.claim(t) != nil {
			t.Fatalf("step %d started a second instance", step)
		}
		if active := main.scale(t, 3, 1).ActiveReleaseID; *active != first {
			t.Fatal("the active release changed before the rollout ended")
		}
		agent.succeed(t, operation)
	}
	found := main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	if found.Progress.Succeeded != 3 || *found.PreviousReleaseID != first {
		t.Fatalf("unexpected deployment %+v", found)
	}
	if active := main.scale(t, 3, 1).ActiveReleaseID; *active != second {
		t.Fatal("the active release did not change")
	}
}

func TestRolloutCountsInstancesThatAreAlreadyDown(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 3, 1, agent)
	var broken string
	for id, seen := range agent.instances {
		broken = id
		seen.State, seen.Ready = protocol.StateFailed, false
		agent.instances[id] = seen
		break
	}
	agent.report(t)
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	operation := agent.must(t)
	if operation.InstanceID != broken {
		t.Fatal("the broken instance was not updated first")
	}
	if agent.claim(t) != nil {
		t.Fatal("a serving instance was taken down while another was down")
	}
}

func TestRolloutStopsWhenTheSecondBatchFails(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 3, 1, agent)
	second := main.release(t, main.application, "second", mebibyte)
	deployment := main.deploy(t, second)
	agent.succeed(t, agent.must(t))
	agent.fail(t, agent.must(t), "start_failed", "it exited")
	if drain(t, agent) != 0 {
		t.Fatal("the rollout continued after a failure")
	}
	found := main.expect(t, deployment.ID, generated.DeploymentStateFailed)
	if found.Progress.Succeeded != 1 || found.Progress.Failed != 1 || !strings.Contains(text(found.Message), "it exited") {
		t.Fatalf("unexpected deployment %+v", found)
	}
	if *main.scale(t, 4, 1).ActiveReleaseID != first {
		t.Fatal("a failed release became active")
	}
	if operation := agent.must(t); operation.Release.ID != first.String() {
		t.Fatal("a new replica did not get the active release")
	}
	world.reconcile(t)
	if agent.claim(t) != nil {
		t.Fatal("the reconciler retried the failed release")
	}
}

func TestCancelStopsPendingWorkAndAsksAgentsToStop(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 2, 1, agent)
	deployment := main.deploy(t, main.release(t, main.application, "second", mebibyte))
	operation := agent.must(t)
	path := "/deployments/" + deployment.ID.String() + "/cancel"
	if found := call[generated.Deployment](t, main, 202, http.MethodPost, path, nil); !found.Cancelling {
		t.Fatal("the deployment is not cancelling")
	}
	status, content := agent.send(t, http.MethodPost, protocol.PathOperations+"/"+operation.ID+"/renewals",
		protocol.Renewal{Attempt: operation.Attempt, Placement: 1})
	if status != 200 || !strings.Contains(string(content), `"cancel":true`) {
		t.Fatalf("renewal: %d %s", status, content)
	}
	if status, content := agent.result(t, operation, protocol.Result{Status: protocol.StatusCancelled}); status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
	main.expect(t, deployment.ID, generated.DeploymentStateCancelled)
	main.refuse(t, "deployment_finished", http.MethodPost, path, nil)
	for _, instance := range main.instances(t) {
		if *instance.Desired.ReleaseID != first {
			t.Fatal("an instance still wants the cancelled release")
		}
	}
}

func TestNewDeploymentReplacesAnUnfinishedOne(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 2, 1, agent)
	second := main.deploy(t, main.release(t, main.application, "second", mebibyte))
	held := agent.must(t)
	release := main.release(t, main.application, "third", mebibyte)
	third := main.deploy(t, release)
	main.expect(t, second.ID, generated.DeploymentStateCancelled)
	operation := agent.claim(t)
	if operation != nil && operation.InstanceID == held.InstanceID {
		t.Fatal("two operations hold one instance")
	}
	agent.succeed(t, held)
	if operation != nil {
		agent.succeed(t, operation)
	}
	drain(t, agent)
	main.expect(t, third.ID, generated.DeploymentStateSucceeded)
	for id, instance := range agent.instances {
		if instance.ReleaseID != release.String() {
			t.Fatalf("%s runs %s", id, instance.ReleaseID)
		}
	}
}

func TestScalingDuringARollout(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 2, 1, agent)
	second := main.release(t, main.application, "second", mebibyte)
	deployment := main.deploy(t, second)
	first := agent.must(t)
	main.scale(t, 4, 1)
	agent.succeed(t, first)
	for operation := agent.claim(t); operation != nil; operation = agent.claim(t) {
		if operation.Kind == protocol.KindDeploy && operation.Release.ID != second.String() {
			t.Fatal("a replica added during the rollout got another release")
		}
		if len(main.instances(t)) == 4 {
			main.scale(t, 1, 1)
		}
		agent.succeed(t, operation)
	}
	found := main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	if instances := main.instances(t); len(instances) != 1 || found.Progress.Total != 1 {
		t.Fatalf("%d instances and %d steps remain", len(instances), found.Progress.Total)
	}
	if kept := query[int](t, world, "SELECT count(*) FROM instances WHERE removed_at IS NOT NULL"); kept != 3 {
		t.Fatalf("%d removed instances kept their history", kept)
	}
}

func TestNoCapacityUntilAnAgentArrives(t *testing.T) {
	world := newWorld(t)
	main := world.main
	small := main.enrol(t, "small", 10*mebibyte)
	release := main.release(t, main.application, "big", 50*mebibyte)
	main.scale(t, 2, 2)
	deployment := main.deploy(t, release)
	if small.claim(t) != nil {
		t.Fatal("an instance was placed where it does not fit")
	}
	capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil)
	if len(capacity.Unsatisfied) != 1 || capacity.Unsatisfied[0].Instances != 2 ||
		capacity.Unsatisfied[0].Reasons[0].Code != generated.CapacityReasonCodeInsufficientMemory {
		t.Fatalf("unexpected capacity %+v", capacity)
	}
	if found := main.expect(t, deployment.ID, generated.DeploymentStatePending); !strings.Contains(text(found.Message), "2 without an agent") {
		t.Fatalf("the deployment does not explain itself: %q", text(found.Message))
	}
	large := main.enrol(t, "large", 100*mebibyte)
	world.reconcile(t)
	if drain(t, large) != 2 {
		t.Fatal("the new agent did not receive both instances")
	}
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	if capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil); len(capacity.Unsatisfied) != 0 {
		t.Fatal("capacity still reports a shortage")
	}
}

func TestInstanceLimitStopsPlacement(t *testing.T) {
	world := newWorld(t)
	main := world.main
	small := main.enrol(t, "small", 100*mebibyte)
	limit := 2
	small.providers[0].Limit = &limit
	small.report(t)
	release := main.release(t, main.application, "small", mebibyte)
	main.scale(t, 3, 3)
	deployment := main.deploy(t, release)
	if count := drain(t, small); count != 2 {
		t.Fatalf("placed %d instances on an agent that holds two", count)
	}
	small.report(t)
	capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil)
	if len(capacity.Unsatisfied) != 1 || capacity.Unsatisfied[0].Instances != 1 ||
		capacity.Unsatisfied[0].Reasons[0].Code != generated.CapacityReasonCodeInstanceLimit {
		t.Fatalf("unexpected capacity %+v", capacity)
	}
	if free := capacity.Agents[0].FreeInstances; free == nil || *free != 0 {
		t.Fatalf("free instances = %v", free)
	}
	limit = 3
	small.report(t)
	world.reconcile(t)
	if drain(t, small) != 1 {
		t.Fatal("the freed address range was not used")
	}
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	limit = -1
	small.sequence++
	if status, _ := small.send(t, http.MethodPost, protocol.PathReports, protocol.Report{Sequence: small.sequence, Providers: small.providers}); status != 400 && status != 422 {
		t.Fatalf("a negative limit was answered with %d", status)
	}
}

func TestPlacementSpreadsAndRespectsLabelsAndCordons(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one, two := main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 100*mebibyte)
	other, cordoned := main.enrol(t, "other", 100*mebibyte), main.enrol(t, "cordoned", 100*mebibyte)
	for _, agent := range []*machine{one, two, cordoned} {
		agent.labels = map[string]string{"zone": "a"}
		agent.report(t)
	}
	call[generated.Agent](t, main, 200, http.MethodPatch, "/agents/"+cordoned.id.String(), object{"cordoned": true})
	main.target(t, main.application, object{"replicas": 4, "maxUnavailable": 4, "labels": object{"zone": "a"}})
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	if a, b := drain(t, one), drain(t, two); a != 2 || b != 2 {
		t.Fatalf("placed %d and %d", a, b)
	}
	if drain(t, other, cordoned) != 0 {
		t.Fatal("an ineligible agent received work")
	}
}

func TestStaleAgentIsUnknownAndNotReplaced(t *testing.T) {
	world := newWorld(t)
	main := world.main
	lost := main.enrol(t, "lost", 100*mebibyte)
	main.serving(t, 1, 1, lost)
	world.clock.advance(time.Minute)
	spare := main.enrol(t, "spare", 100*mebibyte)
	world.reconcile(t)
	if spare.claim(t) != nil {
		t.Fatal("a stale agent's instance was replaced")
	}
	instances := main.instances(t)
	if len(instances) != 1 || instances[0].Observed.State != generated.InstanceStateUnknown || instances[0].Observed.Ready {
		t.Fatalf("unexpected instances %+v", instances)
	}
	lost.report(t)
	if state := main.instances(t)[0].Observed.State; state != generated.InstanceStateRunning {
		t.Fatalf("the instance is %s after its agent returned", state)
	}
	lost.providers[0].Available = false
	kept := lost.instances
	lost.instances = nil
	lost.report(t)
	if instances := main.instances(t); len(instances) != 1 || instances[0].Observed.State != generated.InstanceStateUnknown {
		t.Fatal("an unavailable provider made an instance look removed or stopped")
	}
	lost.instances = kept
}

func TestLifecycleCommands(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	path := "/instances/" + main.instances(t)[0].ID.String() + "/commands"
	stop := call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "stop"})
	start := call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "start"})
	call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "stop"})
	for _, id := range []uuid.UUID{stop.ID, start.ID} {
		found := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+id.String(), nil)
		if found.State != generated.OperationStateCancelled || text(found.Code) != "superseded" {
			t.Fatalf("operation %s: %s", found.State, text(found.Code))
		}
	}
	if drain(t, agent) != 1 {
		t.Fatal("more than the last command ran")
	}
	if instance := main.instances(t)[0]; instance.Desired.Running || instance.Observed.State != generated.InstanceStateStopped {
		t.Fatalf("unexpected instance %+v", instance)
	}
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	if operation := agent.must(t); operation.Running {
		t.Fatal("a deployment started an instance the user stopped")
	}
}

func TestProviderWithoutLifecycleRefusesCommands(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 0)
	agent.providers = []protocol.Provider{{Name: "files", Available: true, Capabilities: []protocol.Capability{protocol.CapabilityFiles}}}
	agent.report(t)
	main.target(t, main.application, object{"replicas": 1, "provider": "files"})
	main.deploy(t, main.release(t, main.application, "first", 50*mebibyte))
	drain(t, agent)
	path := "/instances/" + main.instances(t)[0].ID.String() + "/commands"
	main.refuse(t, "provider_unsupported", http.MethodPost, path, object{"action": "restart"})
}

func TestRevokedAgentReleasesItsInstances(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	operation := agent.must(t)
	call[any](t, main, 204, http.MethodDelete, "/agents/"+agent.id.String(), nil)
	world.reconcile(t)
	found := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+operation.ID, nil)
	if text(found.Code) != "agent_revoked" {
		t.Fatalf("the operation ended with %q", text(found.Code))
	}
	spare := main.enrol(t, "spare", 100*mebibyte)
	main.scale(t, 0, 1)
	if len(main.instances(t)) != 0 {
		t.Fatal("scaling down waited for a revoked agent")
	}
	main.scale(t, 1, 1)
	if drain(t, spare) != 1 {
		t.Fatal("scaling up did not use the other agent")
	}
}
