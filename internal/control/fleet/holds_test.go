package fleet_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func (tenant *tenant) createHold(t *testing.T, body object) generated.Hold {
	t.Helper()

	return call[generated.Hold](t, tenant, http.StatusCreated, http.MethodPost, "/holds", body)
}

func (tenant *tenant) holds(t *testing.T, query string) generated.HoldPage {
	t.Helper()

	return call[generated.HoldPage](t, tenant, http.StatusOK, http.MethodGet, "/holds"+query, nil)
}

func (tenant *tenant) releaseHold(t *testing.T, id uuid.UUID, body any) generated.Hold {
	t.Helper()

	return call[generated.Hold](t, tenant, http.StatusOK, http.MethodPost, "/holds/"+id.String()+"/release", body)
}

func instanceHolds(instance generated.Instance) []generated.Hold {
	if instance.Holds == nil {
		return nil
	}

	return *instance.Holds
}

func holdSendAs(t *testing.T, tenant *tenant, user uuid.UUID, method, path string, body any) (int, []byte) {
	t.Helper()

	return transmit(t, method, tenant.world.url+"/api/v1/workspaces/"+tenant.id.String()+path, body, http.Header{
		"Test-User": {user.String()},
	})
}

func TestHoldStopsAndRefusesUntilReleased(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 1, 1, agent)
	instance := main.instances(t)[0]

	restart := call[generated.Operation](t, main, http.StatusAccepted, http.MethodPost,
		"/instances/"+instance.ID.String()+"/commands", object{"action": "restart"})

	hold := main.createHold(t, object{"instanceId": instance.ID, "reason": "investigation"})
	if hold.State != generated.HoldActive || hold.InstanceID == nil || *hold.InstanceID != instance.ID ||
		hold.ScopeID != nil || hold.Reason != "investigation" || hold.Author.Name == "" {
		t.Fatalf("unexpected hold %+v", hold)
	}

	cancelled := call[generated.Operation](t, main, http.StatusOK, http.MethodGet, "/operations/"+restart.ID.String(), nil)
	if cancelled.State != generated.OperationStateCancelled || text(cancelled.Code) != "instance_held" {
		t.Fatalf("the queued restart is %+v", cancelled)
	}

	got := call[generated.Instance](t, main, http.StatusOK, http.MethodGet, "/instances/"+instance.ID.String(), nil)
	if got.Desired.Running || len(instanceHolds(got)) != 1 || instanceHolds(got)[0].ID != hold.ID {
		t.Fatalf("held instance is %+v", got)
	}

	stop := agent.must(t)
	if stop.Kind != protocol.KindStop || stop.Running {
		t.Fatalf("hold queued %+v instead of a stop", stop)
	}

	agent.succeed(t, stop)

	path := "/instances/" + instance.ID.String() + "/commands"

	for _, action := range []string{"start", "restart", "reinstall"} {
		main.refuse(t, "instance_held", http.MethodPost, path, object{"action": action})
	}

	second := main.release(t, main.application, "second", mebibyte)
	main.refuse(t, "instance_held", http.MethodPost, "/deployments", object{"releaseId": second})
	main.refuse(t, "instance_held", http.MethodPost, main.restarts(), nil)

	batch := call[generated.InstanceBatchResult](t, main, http.StatusOK, http.MethodPost, "/instances/commands",
		object{"action": "start", "instanceIds": []uuid.UUID{instance.ID}})
	if len(batch.Items) != 1 || batch.Items[0].Error == nil || batch.Items[0].Error.Code != "instance_held" {
		t.Fatalf("batch outcome is %+v", batch.Items)
	}

	// Stopping remains allowed.
	call[generated.Operation](t, main, http.StatusAccepted, http.MethodPost, path, object{"action": "stop"})
	if op := agent.must(t); op.Kind != protocol.KindStop {
		t.Fatalf("unexpected operation %+v", op)
	} else {
		agent.succeed(t, op)
	}

	viewer := uuid.New()
	world.exec(t, "INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, 'Viewer', '')",
		viewer, viewer.String()+"@example.com")
	world.exec(t, "INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)", main.id, viewer)
	world.exec(t, "INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES (gen_random_uuid(), $1, $2, 'viewer', $3)",
		main.id, viewer, main.application)

	status, content := holdSendAs(t, main, viewer, http.MethodGet, "/holds", nil)
	if status != http.StatusOK || !strings.Contains(string(content), hold.ID.String()) {
		t.Fatalf("viewer list: %d %s", status, content)
	}

	if status, content := holdSendAs(t, main, viewer, http.MethodPost, "/holds",
		object{"instanceId": instance.ID, "reason": "no"}); status != http.StatusForbidden {
		t.Fatalf("viewer apply: %d %s", status, content)
	}

	if status, content := holdSendAs(t, main, viewer, http.MethodPost, "/holds/"+hold.ID.String()+"/release", nil); status != http.StatusForbidden {
		t.Fatalf("viewer release: %d %s", status, content)
	}

	released := main.releaseHold(t, hold.ID, object{"reason": "cleared"})
	if released.State != generated.HoldReleased || released.ReleasedBy == nil || released.ReleasedAt == nil ||
		released.ReleaseReason == nil || *released.ReleaseReason != "cleared" {
		t.Fatalf("released hold is %+v", released)
	}

	main.refuse(t, "hold_inactive", http.MethodPost, "/holds/"+hold.ID.String()+"/release", nil)

	got = call[generated.Instance](t, main, http.StatusOK, http.MethodGet, "/instances/"+instance.ID.String(), nil)
	if len(instanceHolds(got)) != 0 {
		t.Fatalf("released instance still holds %+v", instanceHolds(got))
	}

	call[generated.Operation](t, main, http.StatusAccepted, http.MethodPost, path, object{"action": "start"})
	started := agent.must(t)
	if started.Kind != protocol.KindStart {
		t.Fatalf("after release the agent got %+v", started)
	}

	agent.succeed(t, started)

	got = call[generated.Instance](t, main, http.StatusOK, http.MethodGet, "/instances/"+instance.ID.String(), nil)
	if !got.Desired.Running || got.Observed.State != generated.InstanceStateRunning {
		t.Fatalf("restarted instance is %+v", got)
	}

	count := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'hold.applied'")
	if count != 1 {
		t.Fatalf("hold.applied was recorded %d times", count)
	}

	count = query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'hold.released'")
	if count != 1 {
		t.Fatalf("hold.released was recorded %d times", count)
	}

	_ = first
}

func TestHoldScopesStrictnessExpiryAndNewInstances(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	instance := main.instances(t)[0]

	group := uuid.New()
	world.exec(t, `INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'group', 'held', 'Held', ARRAY[$4::uuid, $1])`,
		group, main.id, main.root, main.root)
	world.exec(t, "INSERT INTO included_instances (workspace_id, group_id, instance_id) VALUES ($1, $2, $3)",
		main.id, group, instance.ID)

	groupHold := main.createHold(t, object{"scopeId": group, "reason": "group"})
	if groupHold.ScopeID == nil || *groupHold.ScopeID != group {
		t.Fatalf("group hold is %+v", groupHold)
	}

	if stop := agent.must(t); stop.Kind != protocol.KindStop {
		t.Fatalf("group hold queued %+v", stop)
	} else {
		agent.succeed(t, stop)
	}

	rootHold := main.createHold(t, object{"scopeId": main.root, "reason": "workspace"})
	got := call[generated.Instance](t, main, http.StatusOK, http.MethodGet, "/instances/"+instance.ID.String(), nil)
	if len(instanceHolds(got)) != 2 {
		t.Fatalf("two holds apply, saw %+v", instanceHolds(got))
	}

	main.releaseHold(t, groupHold.ID, nil)

	got = call[generated.Instance](t, main, http.StatusOK, http.MethodGet, "/instances/"+instance.ID.String(), nil)
	if len(instanceHolds(got)) != 1 || instanceHolds(got)[0].ID != rootHold.ID {
		t.Fatalf("workspace hold no longer applies: %+v", instanceHolds(got))
	}

	main.refuse(t, "instance_held", http.MethodPost, "/instances/"+instance.ID.String()+"/commands",
		object{"action": "start"})

	main.releaseHold(t, rootHold.ID, nil)

	// A hold on an application covers instances scaled in while it is active.
	applicationHold := main.createHold(t, object{"scopeId": main.application, "reason": "app"})
	main.scale(t, 2, 1)
	world.reconcile(t)

	instances := main.instances(t)
	if len(instances) != 2 {
		t.Fatalf("there are %d instances", len(instances))
	}

	for _, item := range instances {
		if item.Desired.Running || len(instanceHolds(item)) == 0 {
			t.Fatalf("instance under application hold is %+v", item)
		}
	}

	if count := query[int](t, world, `SELECT count(*) FROM operations WHERE state IN ('queued', 'leased')
		AND kind IN ('start', 'deploy', 'restart', 'reinstall', 'restore')`); count != 0 {
		t.Fatalf("%d operations can start a held instance", count)
	}

	main.releaseHold(t, applicationHold.ID, nil)

	expiry := world.clock.now.Add(time.Hour)
	temporary := main.createHold(t, object{
		"scopeId": main.application, "reason": "temporary", "expiresAt": expiry,
	})
	if temporary.ExpiresAt == nil || !temporary.ExpiresAt.Equal(expiry) {
		t.Fatalf("expiry is %v, want %v", temporary.ExpiresAt, expiry)
	}

	world.clock.advance(time.Hour + time.Second)

	for _, item := range main.instances(t) {
		if len(instanceHolds(item)) != 0 {
			t.Fatalf("expired hold still applies to %+v", item)
		}
	}

	main.refuse(t, "hold_inactive", http.MethodPost, "/holds/"+temporary.ID.String()+"/release", nil)

	listed := main.holds(t, "?scopeId="+main.application.String())
	if len(listed.Items) == 0 || listed.Items[0].State != generated.HoldExpired {
		t.Fatalf("listed holds are %+v", listed.Items)
	}

	active := main.holds(t, "?scopeId="+main.application.String()+"&active=true")
	if len(active.Items) != 0 {
		t.Fatalf("active filter returned %+v", active.Items)
	}

	replacement := main.createHold(t, object{"scopeId": main.application, "reason": "again"})
	if replacement.State != generated.HoldActive {
		t.Fatalf("replacement is %+v", replacement)
	}

	// A recovered handler reads the same hold and does not start the held instance.
	recovered := newHandler(world, world.pool, nil)
	if err := recovered.ReconcileTargets(t.Context()); err != nil {
		t.Fatal(err)
	}
	if count := query[int](t, world, `SELECT count(*) FROM operations WHERE state IN ('queued', 'leased')
		AND kind IN ('start', 'deploy', 'restart', 'reinstall', 'restore')`); count != 0 {
		t.Fatalf("%d operations were queued after recovery", count)
	}
}

func TestConcurrentHoldAndStartLeaveInstanceHeld(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	instance := main.instances(t)[0]
	path := "/instances/" + instance.ID.String() + "/commands"

	call[generated.Operation](t, main, http.StatusAccepted, http.MethodPost, path, object{"action": "stop"})
	agent.succeed(t, agent.must(t))

	var group sync.WaitGroup
	statuses := make([]int, 2)
	bodies := make([][]byte, 2)

	group.Add(2)

	go func() {
		defer group.Done()
		statuses[0], bodies[0] = main.send(t, http.MethodPost, path, object{"action": "start"})
	}()

	go func() {
		defer group.Done()
		statuses[1], bodies[1] = main.send(t, http.MethodPost, "/holds", object{"instanceId": instance.ID, "reason": "race"})
	}()

	group.Wait()

	if statuses[1] != http.StatusCreated {
		t.Fatalf("hold returned %d %s", statuses[1], bodies[1])
	}

	if statuses[0] != http.StatusAccepted && statuses[0] != http.StatusConflict {
		t.Fatalf("start returned %d %s", statuses[0], bodies[0])
	}

	if statuses[0] == http.StatusConflict {
		var failure generated.ErrorBody
		if err := json.Unmarshal(bodies[0], &failure); err != nil || failure.Error.Code != "instance_held" {
			t.Fatalf("start refusal is %s", bodies[0])
		}
	}

	got := call[generated.Instance](t, main, http.StatusOK, http.MethodGet, "/instances/"+instance.ID.String(), nil)
	if got.Desired.Running || len(instanceHolds(got)) != 1 {
		t.Fatalf("instance after race is %+v", got)
	}

	if count := query[int](t, world, `SELECT count(*) FROM operations WHERE instance_id = $1
		AND state IN ('queued', 'leased') AND kind IN ('start', 'restart', 'deploy', 'reinstall', 'restore')`,
		instance.ID); count != 0 {
		t.Fatalf("%d start-like operations remain after the hold", count)
	}

	for operation := agent.claim(t); operation != nil; operation = agent.claim(t) {
		if operation.Kind != protocol.KindStop {
			t.Fatalf("agent claimed %s for a held instance", operation.Kind)
		}

		agent.succeed(t, operation)
	}
}
