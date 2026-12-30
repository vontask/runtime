package fleet_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func (tenant *tenant) start(t *testing.T, id uuid.UUID) error {
	t.Helper()
	ctx := access.Attach(t.Context(), access.Principal{Kind: access.KindUser, ID: tenant.user, Name: "Approver"})
	err := database.Transact(ctx, tenant.world.pool, func(tx pgx.Tx) error {
		return tenant.world.handler.StartDeployment(ctx, tx, tenant.id, id)
	})
	if err == nil {
		tenant.world.reconcile(t)
	}
	return err
}

func TestHeldDeploymentTouchesNothing(t *testing.T) {
	world := newGoverned(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	first := main.serving(t, 1, 1, agent)
	second := main.release(t, main.application, "second", mebibyte)
	running := main.deploy(t, second)
	held := agent.must(t)
	world.gate.set(fleet.DecisionHold, nil)
	third := main.release(t, main.application, "third", mebibyte)
	waiting := main.deploy(t, third)
	if waiting.State != generated.DeploymentStateAwaitingApproval || text(waiting.Message) != "Ask first." {
		t.Fatalf("unexpected deployment %+v", waiting)
	}
	main.expect(t, running.ID, generated.DeploymentStateRunning)
	agent.succeed(t, held)
	main.expect(t, running.ID, generated.DeploymentStateSucceeded)

	// Replicas added while it waits run the active release, without asking the gate.
	asked := len(world.gate.seen)
	if target := main.scale(t, 3, 1); *target.ActiveReleaseID != second {
		t.Fatalf("the active release is %s, not %s after %s", target.ActiveReleaseID, second, first)
	}
	for range 2 {
		operation := agent.must(t)
		if operation.Release.ID != second.String() {
			t.Fatal("a new replica got a release that was not approved")
		}
		agent.succeed(t, operation)
	}
	if len(world.gate.seen) != asked {
		t.Fatal("scaling asked the gate")
	}
	if count := query[int](t, world, "SELECT count(*) FROM operations WHERE deployment_id = $1", waiting.ID); count != 0 {
		t.Fatalf("the held deployment has %d operations", count)
	}

	world.gate.set(fleet.DecisionAllow, nil)
	if err := main.start(t, waiting.ID); err != nil {
		t.Fatal(err)
	}
	drain(t, agent)
	if found := main.expect(t, waiting.ID, generated.DeploymentStateSucceeded); found.Progress.Total != 3 || *found.PreviousReleaseID != second {
		t.Fatalf("unexpected deployment %+v", found)
	}
	if err := main.start(t, waiting.ID); err == nil {
		t.Fatal("a finished deployment started again")
	}
	if last := world.gate.seen[len(world.gate.seen)-1]; last.Release != third || last.Digest == "" || last.Author.ID != main.user {
		t.Fatalf("the gate saw %+v", last)
	}
}

func TestHeldDeploymentCanBeCancelledOrOutdated(t *testing.T) {
	world := newGoverned(t)
	main := world.main
	main.scale(t, 1, 1)
	release := main.release(t, main.application, "first", mebibyte)
	world.gate.set(fleet.DecisionHold, nil)
	one, two := main.deploy(t, release), main.deploy(t, release)
	call[generated.Deployment](t, main, 202, http.MethodPost, "/deployments/"+one.ID.String()+"/cancel", nil)
	main.expect(t, one.ID, generated.DeploymentStateCancelled)
	main.expect(t, two.ID, generated.DeploymentStateAwaitingApproval)
	world.gate.set(fleet.DecisionAllow, nil)
	if err := main.start(t, one.ID); err == nil {
		t.Fatal("a cancelled deployment started")
	}
	main.scale(t, 1, 2)
	if err := main.start(t, two.ID); err == nil {
		t.Fatal("a deployment started with settings nobody requested")
	}
	main.scale(t, 5, 1)
	if err := main.start(t, two.ID); err != nil {
		t.Fatalf("scaling invalidated the deployment: %v", err)
	}
}

func TestRefusedAndUnreadablePolicyCreateNothing(t *testing.T) { // RC-GOV-04
	world := newGoverned(t)
	main := world.main
	main.scale(t, 1, 1)
	body := object{"releaseId": main.release(t, main.application, "first", mebibyte)}
	world.gate.set(fleet.DecisionRefuse, nil)
	main.refuse(t, "deployment_refused", http.MethodPost, "/deployments", body)
	world.gate.set(fleet.DecisionAllow, errors.New("policy table is on fire"))
	main.refuse(t, "policy_unavailable", http.MethodPost, "/deployments", body)
	world.gate.set("", nil)
	main.refuse(t, "policy_unavailable", http.MethodPost, "/deployments", body)
	if count := query[int](t, world, "SELECT count(*) FROM deployments"); count != 0 {
		t.Fatalf("%d deployments were created", count)
	}
}

func TestClaimAsksTheGateAgain(t *testing.T) { // RC-GOV-04, RC-GOV-08
	for _, decision := range []fleet.Decision{fleet.DecisionHold, fleet.DecisionRefuse} {
		t.Run(string(decision), func(t *testing.T) {
			world := newGoverned(t)
			main := world.main
			agent := main.enrol(t, "one", 100*mebibyte)
			first := main.serving(t, 3, 1, agent)
			second := main.release(t, main.application, "second", mebibyte)
			deployment := main.deploy(t, second)
			agent.succeed(t, agent.must(t))

			world.gate.set(fleet.DecisionAllow, errors.New("unreadable"))
			status, content := agent.send(t, http.MethodPost, protocol.PathClaims, protocol.Claim{})
			if status != 503 || codeOf(t, content) != "policy_unavailable" {
				t.Fatalf("claim: %d %s", status, content)
			}
			main.expect(t, deployment.ID, generated.DeploymentStateRunning)

			world.gate.set(decision, nil)
			if agent.claim(t) != nil {
				t.Fatal("the operation was issued")
			}
			held := main.expect(t, deployment.ID, generated.DeploymentStateAwaitingApproval)
			if held.Progress.Succeeded != 1 || held.Progress.Failed != 0 {
				t.Fatalf("unexpected progress %+v", held.Progress)
			}
			world.reconcile(t)
			if agent.claim(t) != nil {
				t.Fatal("a held deployment still has work")
			}
			if *main.scale(t, 3, 1).ActiveReleaseID != first {
				t.Fatal("a held release became active")
			}

			world.gate.set(fleet.DecisionAllow, nil)
			if err := main.start(t, deployment.ID); err != nil {
				t.Fatal(err)
			}
			if count := drain(t, agent); count != 2 {
				t.Fatalf("%d operations finished the deployment", count)
			}
			main.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
		})
	}
}

func TestUnreadablePolicyDoesNotBlockOtherWork(t *testing.T) { // RC-GOV-04
	world := newGoverned(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 2, 1, agent)
	main.deploy(t, main.release(t, main.application, "second", mebibyte))
	world.gate.set(fleet.DecisionAllow, errors.New("unreadable"))
	for _, instance := range main.instances(t) {
		if instance.OperationID == nil {
			path := "/instances/" + instance.ID.String() + "/commands"
			call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "stop"})
		}
	}
	if operation := agent.must(t); operation.Kind != protocol.KindStop {
		t.Fatalf("claimed %s", operation.Kind)
	}
}
