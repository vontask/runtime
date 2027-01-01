package fleet_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func outcome(operation *protocol.Operation, status protocol.Status, code string) protocol.Record {
	record := protocol.Record{
		Action: protocol.ActionOperation + string(operation.Kind), Phase: protocol.PhaseEnded, Outcome: status, Code: code,
		InstanceID: operation.InstanceID, OperationID: operation.ID, Attempt: operation.Attempt,
	}
	if operation.Release != nil {
		record.ReleaseID = operation.Release.ID
	}
	return record
}

func (tenant *tenant) operation(t *testing.T, id string) generated.Operation {
	t.Helper()
	return call[generated.Operation](t, tenant, 200, http.MethodGet, "/operations/"+id, nil)
}

// sever makes the lease of everything claimed run out.
func (world *world) sever(t *testing.T) {
	t.Helper()
	world.clock.advance(protocol.LeaseDuration + time.Second)
	world.expire(t)
}

// A batch that names one attempt twice updates its row twice, and the second update also locks the operation. A result
// that holds the operation and waits for the attempt must therefore not meet a batch that began with the attempt.
func TestEvidenceWaitsForAResultOfTheSameAttempt(t *testing.T) {
	const waiting = `
		SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`

	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	first := agent.must(t)
	diary := newDiary(world)
	announced := outcome(first, "", "")
	announced.Phase = protocol.PhaseAnnounced

	result, err := world.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = result.Rollback(context.Background()) }()
	if _, err := result.Exec(t.Context(), "SELECT 1 FROM operations WHERE id = $1 FOR UPDATE", first.ID); err != nil {
		t.Fatal(err)
	}

	batch := protocol.Batch{Journal: diary.id, Records: []protocol.Record{
		diary.add(t, announced), diary.add(t, outcome(first, protocol.StatusSucceeded, "")),
	}}
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		agent.deliver(t, batch)
	}()
	for query[int](t, world, waiting) == 0 {
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := result.Exec(t.Context(), "UPDATE operation_attempts SET message = 'x' WHERE operation_id = $1", first.ID); err != nil {
		t.Fatalf("the result could not reach the attempt: %v", err)
	}
	if err := result.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	<-delivered
	const status = "SELECT coalesce(evidence_status, '') FROM operation_attempts WHERE operation_id = $1"
	if found := query[string](t, world, status, first.ID); found != "succeeded" {
		t.Fatalf("unexpected evidence %q", found)
	}
}

func TestExpiredAttemptShowsWhatItsAgentDid(t *testing.T) { // RC-GOV-02
	world := newWorld(t)
	main := world.main
	agent, other := main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 0)
	world.expire(t)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	first := agent.must(t)
	world.sever(t)
	if attempts := *main.operation(t, first.ID).Attempts; attempts[0].Evidence != nil {
		t.Fatalf("evidence appeared from nowhere: %+v", attempts[0].Evidence)
	}

	forged, diary := newDiary(world), newDiary(world)
	other.deliver(t, protocol.Batch{Journal: forged.id, Records: []protocol.Record{
		forged.add(t, outcome(first, protocol.StatusSucceeded, "")),
	}})
	if attempts := *main.operation(t, first.ID).Attempts; attempts[0].Evidence != nil {
		t.Fatal("another agent's word was believed")
	}

	announced := outcome(first, "", "")
	announced.Phase = protocol.PhaseAnnounced
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.add(t, announced)}})
	if evidence := (*main.operation(t, first.ID).Attempts)[0].Evidence; evidence == nil || evidence.Phase != "announced" || evidence.Status != nil {
		t.Fatalf("unexpected evidence %+v", evidence)
	}

	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{
		diary.add(t, outcome(first, protocol.StatusFailed, "promotion_failed")),
		diary.add(t, outcome(first, protocol.StatusSucceeded, "")),
	}})
	evidence := (*main.operation(t, first.ID).Attempts)[0].Evidence
	if evidence == nil || *evidence.Status != "failed" || text(evidence.Code) != "promotion_failed" {
		t.Fatalf("unexpected evidence %+v", evidence)
	}
	if world.audits(t, "operation.contradicted") != 0 {
		t.Fatal("an operation that can still succeed was contradicted")
	}
}

// The operation is cancelled while its agent is away, which finishes it nonetheless.
func TestWorkFinishedOfflineAfterCancellation(t *testing.T) { // RC-GOV-02
	for _, early := range []bool{false, true} {
		name := "evidence last"
		if early {
			name = "evidence first"
		}
		t.Run(name, func(t *testing.T) {
			world := newWorld(t)
			main := world.main
			agent := main.enrol(t, "one", 100*mebibyte)
			world.expire(t)
			first := main.serving(t, 1, 1, agent)
			second := main.release(t, main.application, "second", mebibyte)
			deployment := main.deploy(t, second)
			operation := agent.must(t)
			world.sever(t)

			diary := newDiary(world)
			deliver := func() {
				agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{
					diary.add(t, outcome(operation, protocol.StatusSucceeded, "")),
				}})
			}
			if early {
				deliver()
			}
			call[generated.Deployment](t, main, 202, http.MethodPost, "/deployments/"+deployment.ID.String()+"/cancel", nil)
			if !early {
				deliver()
			}

			seen := agent.instances[operation.InstanceID]
			seen.ReleaseID = second.String()
			agent.instances[operation.InstanceID] = seen
			agent.report(t)

			found := main.instances(t)[0]
			if found.Desired.ReleaseID == nil || *found.Desired.ReleaseID != first || found.Deviation == nil {
				t.Fatalf("unexpected instance %+v", found)
			}
			if deviation := found.Deviation; deviation.ReleaseID != second || deviation.OperationID.String() != operation.ID ||
				deviation.State != "cancelled" || *deviation.DeploymentID != deployment.ID {
				t.Fatalf("unexpected deviation %+v", deviation)
			}
			if single := call[generated.Instance](t, main, 200, http.MethodGet, "/instances/"+found.ID.String(), nil); single.Deviation == nil {
				t.Fatal("the instance alone does not explain itself")
			}
			record := query[string](t, world, `SELECT concat_ws(' ', actor_kind, outcome, reporter_id::text = $1,
				details ->> 'status', details ->> 'reported') FROM audits WHERE action = 'operation.contradicted'`, agent.id)
			if record != "system failed t cancelled succeeded" {
				t.Fatalf("recorded %s", record)
			}
			if raised := query[int](t, world, "SELECT count(*) FROM events WHERE type = 'attention.raised' AND resource_id = $1", operation.ID); raised != 1 {
				t.Fatalf("attention was raised %d times", raised)
			}

			// Deploying the wanted release again repairs it.
			repaired := main.deploy(t, first)
			drain(t, agent)
			agent.report(t)
			main.expect(t, repaired.ID, generated.DeploymentStateSucceeded)
			if found := main.instances(t)[0]; found.Deviation != nil {
				t.Fatalf("a repaired instance still deviates: %+v", found.Deviation)
			}
		})
	}
}

func TestHeldRolloutSaysThatItHadStarted(t *testing.T) { // RC-GOV-08
	world := newGoverned(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.serving(t, 1, 1, agent)
	deployment := main.deploy(t, main.release(t, main.application, "second", mebibyte))
	operation := agent.must(t)
	world.sever(t)
	world.gate.set(fleet.DecisionHold, nil)
	agent.report(t)
	if agent.claim(t) != nil {
		t.Fatal("an expired operation was issued again without approval")
	}
	held := main.expect(t, deployment.ID, generated.DeploymentStateAwaitingApproval)
	if message := text(held.Message); !strings.Contains(message, "had started") || !strings.Contains(message, "Ask first.") {
		t.Fatalf("the reason is %q", message)
	}
	record := query[string](t, world, `SELECT concat_ws(' ', details ->> 'agentId' = $1, details ->> 'operationId' = $2)
		FROM audits WHERE action = 'deployment.held' ORDER BY id DESC LIMIT 1`, agent.id.String(), operation.ID)
	if record != "t t" {
		t.Fatalf("recorded %q", record)
	}
	if found := main.operation(t, operation.ID); found.State != "cancelled" || text(found.Code) != "approval_required" {
		t.Fatalf("unexpected operation %+v", found)
	}
}

func quarantine() fleet.Obligation {
	return fleet.Obligation{Action: generated.NoncomplianceQuarantine, Needs: []protocol.Capability{
		protocol.CapabilityLifecycle, protocol.CapabilityPorts,
	}}
}

func portless() []protocol.Provider {
	offered := docker()
	offered[0].Capabilities = offered[0].Capabilities[:4]
	return offered
}

func TestInstanceAvoidsProviderThatCannotEnforce(t *testing.T) {
	world := newWorld(t)
	main := world.main
	world.owed = map[uuid.UUID]fleet.Obligation{main.application: quarantine()}
	agent := main.enrol(t, "one", 100*mebibyte)
	agent.providers = portless()
	agent.report(t)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	if agent.claim(t) != nil {
		t.Fatal("an instance was placed where its policy cannot be enforced")
	}
	capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil)
	if len(capacity.Unsatisfied) != 1 {
		t.Fatalf("unexpected capacity %+v", capacity)
	}
	found := false
	for _, reason := range capacity.Unsatisfied[0].Reasons {
		found = found || reason.Code == "noncompliance_unsupported" && strings.Contains(reason.Message, "quarantine")
	}
	if !found {
		t.Fatalf("unexpected reasons %+v", capacity.Unsatisfied[0].Reasons)
	}

	able := main.enrol(t, "two", 100*mebibyte)
	world.reconcile(t)
	if able.claim(t) == nil {
		t.Fatal("the able machine got nothing")
	}
	if placed := main.instances(t)[0]; placed.AgentID == nil || *placed.AgentID != able.id || placed.Unenforced != nil {
		t.Fatalf("unexpected instance %+v", placed)
	}
}

func TestInstanceIsFlaggedWhenItsProviderLosesTheAbility(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	agent.providers = portless()
	agent.report(t)
	if found := main.instances(t)[0]; found.Unenforced != nil {
		t.Fatal("an instance without a policy was flagged")
	}
	world.owed = map[uuid.UUID]fleet.Obligation{main.application: quarantine()}
	found := main.instances(t)[0].Unenforced
	if found == nil || found.Action != "quarantine" || found.Provider != "docker" || len(found.Missing) != 1 || found.Missing[0] != "ports" {
		t.Fatalf("unexpected flag %+v", found)
	}
}
