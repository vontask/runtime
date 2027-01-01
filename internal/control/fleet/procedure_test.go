package fleet_test

import (
	"net/http"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func TestProcedureEventsAreMarkedAndBounded(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	operation := agent.must(t)
	at := world.clock.now
	events := []protocol.Event{
		{Sequence: 1, Stage: "install", Message: "Running the installation in a container of its own.", At: at,
			Procedure: &protocol.ProcedurePassage{Name: "install", Phase: "started"}},
		{Sequence: 2, Stage: "install", Message: "downloaded server.jar\n100%", At: at,
			Procedure: &protocol.ProcedurePassage{Name: "install", Phase: "output"}},
		{Sequence: 3, Stage: "install", Message: "unknown procedure", At: at,
			Procedure: &protocol.ProcedurePassage{Name: "other", Phase: "output"}},
		{Sequence: 4, Stage: "install", Message: "unknown phase", At: at,
			Procedure: &protocol.ProcedurePassage{Name: "install", Phase: "mystery"}},
		{Sequence: 5, Stage: "install", Message: "The installation procedure failed.", At: at,
			Procedure: &protocol.ProcedurePassage{Name: "install", Phase: "failed", Code: "install_failed"}},
		{Sequence: 6, Stage: "prepare", Message: "Preparing the release.", At: at},
	}
	path := protocol.PathOperations + "/" + operation.ID + "/renewals"
	if status, content := agent.send(t, http.MethodPost, path, protocol.Renewal{
		Attempt: 1, Placement: 1, Events: events,
	}); status != 200 {
		t.Fatalf("renewal: %d %s", status, content)
	}
	found := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+operation.ID, nil)
	if found.TakenVolumes != nil {
		t.Fatalf("a deployment has taken volumes: %+v", found.TakenVolumes)
	}
	if found.Events == nil || len(*found.Events) != len(events) {
		t.Fatalf("events = %+v", found.Events)
	}
	stored := *found.Events
	if stored[0].Procedure == nil || stored[0].Procedure.Name != generated.Install ||
		stored[0].Procedure.Phase != generated.ProcedurePassagePhaseStarted {
		t.Fatalf("started event = %+v", stored[0].Procedure)
	}
	if stored[1].Procedure == nil || stored[1].Procedure.Phase != generated.ProcedurePassagePhaseOutput ||
		stored[1].Procedure.Code != nil || stored[1].Message != "downloaded server.jar\n100%" {
		t.Fatalf("output event = %+v", stored[1])
	}
	if stored[2].Procedure != nil || stored[3].Procedure != nil || stored[5].Procedure != nil {
		t.Fatalf("invalid procedure metadata was stored: %+v", stored)
	}
	if stored[4].Procedure == nil || stored[4].Procedure.Phase != generated.ProcedurePassagePhaseFailed ||
		stored[4].Procedure.Code == nil || *stored[4].Procedure.Code != "install_failed" {
		t.Fatalf("failed event = %+v", stored[4].Procedure)
	}
}

func TestProceduresArePlacedAndCarryTheirAccess(t *testing.T) {
	world := newWorld(t)
	main := world.main
	weak := main.enrol(t, "weak", 100*mebibyte)
	installed := main.shape(t, main.application, "installed", func(workload *release.Workload) {
		workload.Install = &release.Procedure{Image: "private.example.com/installer:1", Script: "make", Mount: "/data"}
	})
	main.scale(t, 1, 1)
	main.deploy(t, installed)
	if weak.claim(t) != nil {
		t.Fatal("an agent that cannot install was given the instance")
	}
	agent := main.enrol(t, "strong", 100*mebibyte)
	agent.native(protocol.CapabilityProcedures)
	agent.report(t)
	world.reconcile(t)
	operation := agent.must(t)
	if operation.Registry != nil || len(operation.Registries) != 1 || operation.Registries[0].Password != secretValue {
		t.Fatalf("the installer's registry is missing from %d", len(operation.Registries))
	}
	agent.succeed(t, operation)

	path := "/instances/" + operation.InstanceID + "/commands"
	call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "stop"})
	agent.succeed(t, agent.must(t))
	// Installing again neither starts the application nor replaces a command, and only the newest request runs.
	first := call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "reinstall"})
	second := call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "reinstall"})
	start := call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": "start"})
	if found := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+first.ID.String(), nil); found.State != generated.OperationStateCancelled {
		t.Errorf("the earlier installation is %s", found.State)
	}
	operation = agent.must(t)
	if operation.ID != second.ID.String() || operation.Kind != protocol.KindReinstall || !operation.Running ||
		len(operation.Registries) != 1 {
		t.Fatalf("unexpected operation %+v", operation)
	}
	agent.fail(t, operation, "install_failed", "The procedure ended with exit code 1.")
	if operation = agent.must(t); operation.ID != start.ID.String() {
		t.Fatalf("unexpected operation %+v", operation)
	}
	agent.succeed(t, operation)

	main.deploy(t, main.release(t, main.application, "plain", mebibyte))
	agent.succeed(t, agent.must(t))
	main.refuse(t, "nothing_to_install", http.MethodPost, path, object{"action": "reinstall"})
	if count := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'operation.finished' AND code = 'install_failed'"); count != 1 {
		t.Errorf("%d failures were recorded", count)
	}
}
