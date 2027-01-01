package fleet_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func (tenant *tenant) identify(t *testing.T, instance uuid.UUID, server any) generated.InstanceServerUUID {
	t.Helper()

	body := object{}

	if server != nil {
		body["serverUuid"] = server
	}

	path := "/instances/" + instance.String() + "/server-uuid"

	return call[generated.Instance](t, tenant, 200, http.MethodPut, path, body).ServerUUID
}

func (tenant *tenant) identity(t *testing.T, instance uuid.UUID) generated.InstanceServerUUID {
	t.Helper()

	return call[generated.Instance](t, tenant, 200, http.MethodGet, "/instances/"+instance.String(), nil).ServerUUID
}

func TestServerUUIDIsDeliveredAndNeverShared(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 2, 2, agent)
	instances := main.instances(t)
	one, two := instances[0], instances[1]
	path := "/instances/" + one.ID.String() + "/server-uuid"

	if one.ServerUUID.Value != one.ID || one.ServerUUID.Chosen || one.ServerUUID.Pending || two.ServerUUID.Value != two.ID {
		t.Fatalf("at first: %+v, %+v", one.ServerUUID, two.ServerUUID)
	}

	original := uuid.New()

	for _, role := range []string{"viewer"} {
		world.exec(t, "UPDATE grants SET role = $1", role)
		main.refuse(t, "forbidden", http.MethodPut, path, object{"serverUuid": original})
	}

	world.exec(t, "UPDATE grants SET role = 'admin'")
	main.refuse(t, "invalid_request", http.MethodPut, path, object{"serverUuid": uuid.Nil})

	world.clock.advance(time.Second)

	if found := main.identify(t, one.ID, original); found.Value != original || !found.Chosen || !found.Pending {
		t.Fatalf("chosen: %+v", found)
	}

	// Neither the same UUID nor another instance's own may be claimed.
	for _, taken := range []uuid.UUID{original, one.ID} {
		main.refuse(t, "server_uuid_taken", http.MethodPut, "/instances/"+two.ID.String()+"/server-uuid", object{"serverUuid": taken})
	}

	world.clock.advance(time.Second)
	main.deploy(t, first)

	// A change while the operation runs is still pending afterwards.
	later := uuid.New()

	for operation := agent.claim(t); operation != nil; operation = agent.claim(t) {
		if operation.InstanceID == one.ID.String() {
			if operation.ServerUUID != original.String() {
				t.Fatalf("operation: %+v", operation)
			}

			world.clock.advance(time.Second)
			main.identify(t, one.ID, later)
		} else if operation.ServerUUID != "" {
			t.Fatalf("the other instance received %s", operation.ServerUUID)
		}

		agent.succeed(t, operation)
	}

	if found := main.identity(t, one.ID); found.Value != later || !found.Pending {
		t.Fatalf("after a deployment that began earlier: %+v", found)
	}

	world.clock.advance(time.Second)
	main.deploy(t, first)
	drain(t, agent)

	if found := main.identity(t, one.ID); found.Value != later || found.Pending {
		t.Fatalf("after the next deployment: %+v", found)
	}

	// Repeating a value changes and records nothing.
	before := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'instance.server_uuid_changed'")

	if found := main.identify(t, one.ID, later); found.Pending || before != 2 ||
		query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'instance.server_uuid_changed'") != before {
		t.Fatalf("repeated: %+v after %d changes", found, before)
	}

	if found := main.identify(t, one.ID, nil); found.Value != one.ID || found.Chosen || !found.Pending {
		t.Fatalf("reset: %+v", found)
	}

	// A removed instance gives its UUID up.
	main.identify(t, two.ID, original)
	world.exec(t, "UPDATE instances SET removed_at = now() WHERE id = $1", two.ID)
	main.identify(t, one.ID, original)

	other := world.tenant(t, "other")
	other.refuse(t, "not_found", http.MethodPut, path, object{"serverUuid": uuid.New()})
}

func TestReplicaGetsItsOwnServerUUID(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)

	main.serving(t, 1, 1, agent)

	source := main.instances(t)[0].ID
	original := uuid.New()

	main.identify(t, source, original)
	main.scale(t, 2, 1)
	drain(t, agent)

	for _, instance := range main.instances(t) {
		if want := instance.ID; instance.ID != source && (instance.ServerUUID.Value != want || instance.ServerUUID.Chosen) {
			t.Errorf("replica: %+v", instance.ServerUUID)
		}
	}
}

func TestRelocationKeepsServerUUID(t *testing.T) {
	move := newMove(t)
	original := uuid.New()

	move.main.identify(t, move.source, original)
	move.settle(t)
	move.copied(t)

	operation := move.two.must(t)

	if operation.InstanceID != move.source.String() || operation.ServerUUID != original.String() {
		t.Fatalf("at the destination: %+v", operation)
	}
}

func TestCloneGetsItsOwnServerUUID(t *testing.T) {
	move := newMove(t)
	original := uuid.New()

	move.main.identify(t, move.source, original)

	clone := move.main.migrate(t, 201, object{"kind": "clone", "instanceId": move.source, "targetAgentId": move.two.id})

	move.copied(t)

	if operation := move.two.must(t); operation.Kind != protocol.KindDeploy || operation.ServerUUID != "" {
		t.Fatalf("clone: %+v", operation)
	}

	if found := move.main.identity(t, clone.TargetInstanceID); found.Value != clone.TargetInstanceID || found.Chosen {
		t.Errorf("clone: %+v", found)
	}

	if found := move.main.identity(t, move.source); found.Value != original {
		t.Errorf("source: %+v", found)
	}
}
