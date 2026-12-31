package fleet_test

import (
	"net/http"
	"testing"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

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
