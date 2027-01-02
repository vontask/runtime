package fleet_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

type move struct {
	*world
	main     *tenant
	one, two *machine
	source   uuid.UUID
	active   uuid.UUID
}

func newMove(t *testing.T) *move {
	t.Helper()

	return newMoveIn(t, newWorld(t))
}

func newMoveIn(t *testing.T, world *world) *move {
	t.Helper()
	main := world.main
	found := &move{world: world, main: main}
	found.one = main.enrol(t, "one", 100*mebibyte)
	found.two = main.enrol(t, "two", 100*mebibyte)
	found.active = main.serving(t, 1, 1, found.one, found.two)
	instance := main.instances(t)[0]
	found.source = instance.ID

	if *instance.AgentID != found.one.id {
		found.one, found.two = found.two, found.one
	}

	return found
}

func (move *move) relocate(t *testing.T) generated.InstanceMigration {
	t.Helper()

	return move.main.migrate(t, 201, object{
		"kind": "relocate", "instanceId": move.source, "targetAgentId": move.two.id,
	})
}

// copied ends the transfer that the migration waits for.
func (move *move) copied(t *testing.T) {
	t.Helper()
	id, _ := move.transfers.last()
	move.transfers.complete(id, "succeeded", "")
	move.advance(t)
}

// settle brings a relocation to its final copy.
func (move *move) settle(t *testing.T) generated.InstanceMigration {
	t.Helper()
	created := move.relocate(t)
	move.copied(t)
	move.one.succeed(t, move.one.must(t))
	move.advance(t)
	found := move.main.migration(t, created.ID)

	if found.State != generated.InstanceMigrationStateSettling {
		t.Fatalf("relocation is %+v", found)
	}

	return found
}

func TestDeploymentWaitsForMovingInstance(t *testing.T) {
	move := newMove(t)
	main := move.main
	created := move.settle(t)

	second := main.release(t, main.application, "second", mebibyte)
	deployment := main.deploy(t, second)
	move.reconcile(t)

	if operation := move.one.claim(t); operation != nil {
		t.Fatalf("the moving source was given %+v", operation)
	}

	if found := main.deployment(t, deployment.ID); found.FinishedAt != nil {
		t.Fatalf("deployment during the move: %+v", found)
	}

	move.copied(t)
	move.two.succeed(t, move.two.must(t))
	move.advance(t)

	if found := main.migration(t, created.ID); found.State != generated.InstanceMigrationStateStarted {
		t.Fatalf("relocation is %+v", found)
	}

	move.reconcile(t)
	drain(t, move.two)
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
}

func TestMovingInstanceRefusesRestores(t *testing.T) {
	move := newMove(t)
	move.settle(t)

	err := database.Transact(t.Context(), move.pool, func(tx pgx.Tx) error {
		_, err := move.handler.QueueRestore(
			t.Context(), tx, move.main.id, move.source, protocol.Restore{RestoreID: uuid.NewString()}, true,
		)

		return err
	})

	var refused *fault.Error

	if !errors.As(err, &refused) || refused.Code != "instance_moving" {
		t.Fatalf("restore during the final copy returned %v", err)
	}
}

func TestRelocationWithoutRoomRestoresSource(t *testing.T) {
	move := newMove(t)
	created := move.settle(t)

	// The destination fills up during the final copy.
	move.exec(t, "UPDATE agents SET memory_bytes = 1 WHERE id = $1", move.two.id)
	move.copied(t)

	found := move.main.migration(t, created.ID)

	if found.State != generated.InstanceMigrationStateFailed || text(found.Code) != "insufficient_capacity" ||
		found.SwitchedAt != nil {
		t.Fatalf("relocation is %+v", found)
	}

	if start := move.one.must(t); start.Kind != protocol.KindStart {
		t.Fatalf("the source was given %+v", start)
	}
}

func TestRelocationChecksRoomBeforeStoppingSource(t *testing.T) {
	move := newMove(t)
	created := move.relocate(t)
	move.exec(t, "UPDATE agents SET memory_bytes = 1 WHERE id = $1", move.two.id)
	move.copied(t)

	if found := move.main.migration(t, created.ID); found.State != generated.InstanceMigrationStateFailed ||
		found.StopOperationID != nil {
		t.Fatalf("relocation is %+v", found)
	}

	if operation := move.one.claim(t); operation != nil {
		t.Fatalf("the source was given %+v", operation)
	}
}

func TestRelocationTakesReleaseDeployedDuringFirstCopy(t *testing.T) {
	move := newMove(t)
	main := move.main
	created := move.relocate(t)

	second := main.release(t, main.application, "second", mebibyte)
	deployment := main.deploy(t, second)

	// The stop waits for the deployment that was there first.
	move.copied(t)

	if found := main.migration(t, created.ID); found.State != generated.InstanceMigrationStateCopying {
		t.Fatalf("relocation is %+v", found)
	}

	move.one.succeed(t, move.one.must(t))
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
	move.advance(t)
	move.one.succeed(t, move.one.must(t))
	move.advance(t)
	move.copied(t)

	if deploy := move.two.must(t); deploy.Release == nil || deploy.Release.ID != second.String() {
		t.Fatalf("the destination was given %+v", deploy)
	}
}

func TestHoldsEndRelocations(t *testing.T) {
	move := newMove(t)
	main := move.main
	created := move.settle(t)

	// The hold is released again before the switch, and the instance must nevertheless stay stopped.
	hold := main.createHold(t, object{"instanceId": move.source, "reason": "investigation"})
	main.releaseHold(t, hold.ID, nil)
	move.copied(t)

	found := main.migration(t, created.ID)

	if found.State != generated.InstanceMigrationStateFailed || text(found.Code) != "instance_held" {
		t.Fatalf("relocation is %+v", found)
	}

	stop := move.one.must(t)

	if stop.Kind != protocol.KindStop || stop.Quiesce {
		t.Fatalf("the source was given %+v", stop)
	}

	move.one.succeed(t, stop)

	instance := call[generated.Instance](t, main, 200, http.MethodGet, "/instances/"+move.source.String(), nil)

	if instance.Desired.Running || *instance.AgentID != move.one.id {
		t.Fatalf("instance is %+v", instance)
	}

	main.createHold(t, object{"instanceId": move.source, "reason": "investigation"})

	for _, kind := range []string{"relocate", "clone"} {
		main.refuse(t, "instance_held", http.MethodPost, "/instance-migrations",
			object{"kind": kind, "instanceId": move.source, "targetAgentId": move.two.id})
	}
}

func TestHeldInstanceIsNotStoppedAgainAtOnce(t *testing.T) {
	move := newMove(t)
	move.main.createHold(t, object{"instanceId": move.source, "reason": "investigation"})

	move.one.fail(t, move.one.must(t), "provider_failed", "What the instance runs with did not answer.")
	move.reconcile(t)

	if operation := move.one.claim(t); operation != nil {
		t.Fatalf("a failed stop was repeated at once: %+v", operation)
	}

	move.clock.advance(2 * time.Minute)
	move.one.report(t)
	move.reconcile(t)

	if stop := move.one.must(t); stop.Kind != protocol.KindStop {
		t.Fatalf("held instance was given %+v", stop)
	}
}

func TestMigrationsNeverBringUngatedReleases(t *testing.T) {
	move := newMoveIn(t, newGoverned(t))
	main := move.main
	second := main.release(t, main.application, "second", mebibyte)

	body := func(kind string, release uuid.UUID) object {
		return object{"kind": kind, "instanceId": move.source, "targetAgentId": move.two.id, "releaseId": release}
	}

	main.refuse(t, "invalid_request", http.MethodPost, "/instance-migrations", body("relocate", second))
	main.refuse(t, "release_not_deployed", http.MethodPost, "/instance-migrations", body("clone", second))

	deployment := main.deploy(t, second)
	drain(t, move.one, move.two)
	main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)

	// The source now runs the second release. The gate decides again whether the first one may come back.
	move.gate.set(fleet.DecisionHold, nil)
	main.refuse(t, "approval_required", http.MethodPost, "/instance-migrations", body("clone", move.active))

	move.gate.set(fleet.DecisionAllow, nil)

	if created := main.migrate(t, 201, body("clone", move.active)); created.ReleaseID == nil || *created.ReleaseID != move.active {
		t.Fatalf("clone is %+v", created)
	}
}
