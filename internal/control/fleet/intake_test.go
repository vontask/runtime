package fleet_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func (machine *machine) imported(t *testing.T, operation *protocol.Operation, imported protocol.Imported) {
	t.Helper()
	status, content := machine.result(t, operation, protocol.Result{Status: protocol.StatusSucceeded, Imported: &imported})
	if status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
}

// prepareIntake returns an agent that allows imports and a held instance that has run before.
func prepareIntake(t *testing.T) (*world, *machine, uuid.UUID, generated.Hold) {
	t.Helper()
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	agent.native(protocol.CapabilityVolumes)
	agent.report(t)
	stored := main.shape(t, main.application, "stored", func(workload *release.Workload) {
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/world"}}
	})
	main.scale(t, 1, 1)
	main.deploy(t, stored)
	drain(t, agent)
	instance := main.instances(t)[0].ID
	body := object{"instanceId": instance, "path": "/srv/panel/server"}
	main.refuse(t, "import_disabled", http.MethodPost, "/data-imports", body)
	agent.capabilities = append(agent.capabilities, protocol.CapabilityImport)
	agent.report(t)
	main.refuse(t, "instance_running", http.MethodPost, "/data-imports", body)
	call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+instance.String()+"/commands", object{"action": "stop"})
	drain(t, agent)
	main.refuse(t, "instance_started", http.MethodPost, "/data-imports", body)
	hold := call[generated.Hold](t, main, 201, http.MethodPost, "/holds", object{"instanceId": instance, "reason": "Migration"})
	drain(t, agent)

	return world, agent, instance, hold
}

func TestImportBlocksStartUntilItIsFinished(t *testing.T) {
	world, agent, instance, hold := prepareIntake(t)
	main := world.main
	path := "/srv/panel/server"
	for code, body := range map[string]object{
		"volume_undeclared": {"instanceId": instance, "path": path, "volume": "other"},
		"invalid_request":   {"instanceId": instance, "path": path, "owner": "steve"},
		"not_found":         {"instanceId": uuid.New(), "path": path},
	} {
		main.refuse(t, code, http.MethodPost, "/data-imports", body)
	}
	created := call[generated.DataImport](t, main, 202, http.MethodPost, "/data-imports", object{
		"instanceId": instance, "path": path, "exclude": []string{"logs/**"}, "owner": "1000:1000", "replace": true,
	})
	at := "/data-imports/" + created.ID.String()
	start := func(code string) {
		t.Helper()
		main.refuse(t, code, http.MethodPost, "/instances/"+instance.String()+"/commands", object{"action": "start"})
	}
	main.refuse(t, "instance_importing", http.MethodPost, "/data-imports", object{"instanceId": instance, "path": path})

	// A pass may run on a held instance, and the reconciler leaves it alone.
	world.reconcile(t)
	first := agent.must(t)
	if first.Kind != protocol.KindImport || first.Import == nil || first.Import.Pass != protocol.PassCopy || first.Running ||
		first.Import.Path != path || first.Import.Owner != "1000:1000" || !first.Import.Replace || len(first.Import.Exclude) != 1 {
		t.Fatalf("first pass = %+v, %+v", first, first.Import)
	}
	main.refuse(t, "import_state", http.MethodPost, at+"/finish", object{"sourceStopped": true})
	agent.imported(t, first, protocol.Imported{Entries: 3, Bytes: 100, Copied: 100, Unsettled: 1})
	if found := call[generated.DataImport](t, main, 200, http.MethodGet, at, nil); found.State != "waiting" || *found.Unsettled != 1 || *found.Bytes != 100 {
		t.Fatalf("after the first pass = %+v", found)
	}

	// The instance stays blocked without its hold, for commands and for the reconciler.
	call[generated.Hold](t, main, 200, http.MethodPost, "/holds/"+hold.ID.String()+"/release", object{})
	start("instance_importing")
	world.reconcile(t)
	if taken := agent.claim(t); taken != nil {
		t.Fatalf("something else began: %+v", taken)
	}

	main.refuse(t, "source_unconfirmed", http.MethodPost, at+"/finish", object{"sourceStopped": false})
	call[generated.DataImport](t, main, 202, http.MethodPost, at+"/finish", object{"sourceStopped": true})
	agent.fail(t, agent.must(t), "source_changed", "The source is still in use.")
	if found := call[generated.DataImport](t, main, 200, http.MethodGet, at, nil); found.State != "waiting" || text(found.Code) != "source_changed" {
		t.Fatalf("after a failure = %+v", found)
	}
	start("instance_importing")
	call[generated.DataImport](t, main, 202, http.MethodPost, at+"/copy", nil)
	agent.imported(t, agent.must(t), protocol.Imported{Entries: 3, Bytes: 100})
	again := call[generated.DataImport](t, main, 202, http.MethodPost, at+"/finish", object{"sourceStopped": true})
	// Repeating the request does not queue a second pass.
	if repeated := call[generated.DataImport](t, main, 202, http.MethodPost, at+"/finish", object{"sourceStopped": true}); *repeated.OperationID != *again.OperationID {
		t.Error("a repeated request queued another pass")
	}
	final := agent.must(t)
	if final.Import.Pass != protocol.PassFinal {
		t.Fatalf("final pass = %+v", final.Import)
	}
	digest := strings.Repeat("ab", 32)
	agent.imported(t, final, protocol.Imported{Entries: 2, Bytes: 90, Copied: 5, ListDigest: digest})
	done := call[generated.DataImport](t, main, 200, http.MethodGet, at, nil)
	if done.State != "completed" || text(done.ListDigest) != digest || done.FinishedAt == nil || done.Passes != 4 {
		t.Fatalf("finished = %+v", done)
	}
	main.refuse(t, "import_state", http.MethodPost, at+"/cancel", nil)
	call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+instance.String()+"/commands", object{"action": "start"})
	agent.succeed(t, agent.must(t))

	listed := call[generated.DataImportPage](t, main, 200, http.MethodGet, "/data-imports?state=completed&instanceId="+instance.String(), nil)
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID {
		t.Errorf("listed = %+v", listed)
	}
	for _, action := range []string{"import_requested", "import_continued", "import_finish_requested", "import_completed"} {
		if count := query[int](t, world, "SELECT count(*) FROM audits WHERE action = $1", "instance."+action); count == 0 {
			t.Errorf("no audit record of %s", action)
		}
	}
}

func TestCancelledImportFreesInstance(t *testing.T) {
	world, agent, instance, hold := prepareIntake(t)
	main := world.main
	body := object{"instanceId": instance, "path": "/srv/panel/server", "volume": "world"}

	// The path belongs to the machine, so control of the instance is not enough.
	world.exec(t, "UPDATE grants SET role = 'operator'")
	main.refuse(t, "forbidden", http.MethodPost, "/data-imports", body)
	world.exec(t, "UPDATE grants SET role = 'admin'")

	created := call[generated.DataImport](t, main, 202, http.MethodPost, "/data-imports", body)
	at := "/data-imports/" + created.ID.String()
	running := agent.must(t)
	if found := call[generated.DataImport](t, main, 202, http.MethodPost, at+"/cancel", nil); found.State != "cancelling" {
		t.Fatalf("cancelling = %+v", found)
	}
	// The agent still works on the copy, so nothing deletes it yet.
	if taken := agent.claim(t); taken != nil {
		t.Fatalf("something overtook the pass: %+v", taken)
	}
	if status, content := agent.result(t, running, protocol.Result{Status: protocol.StatusCancelled, Code: "cancelled"}); status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
	discard := agent.must(t)
	if discard.Import.Pass != protocol.PassDiscard || discard.Import.Volume != "world" {
		t.Fatalf("discard = %+v", discard.Import)
	}
	agent.fail(t, discard, "internal", "The disk is busy.")
	call[generated.Hold](t, main, 200, http.MethodPost, "/holds/"+hold.ID.String()+"/release", object{})
	start := "/instances/" + instance.String() + "/commands"
	main.refuse(t, "instance_importing", http.MethodPost, start, object{"action": "start"})
	// The deletion must work even if the administrator has withdrawn the roots.
	agent.capabilities = nil
	agent.report(t)
	call[generated.DataImport](t, main, 202, http.MethodPost, at+"/cancel", nil)
	agent.succeed(t, agent.must(t))
	if found := call[generated.DataImport](t, main, 200, http.MethodGet, at, nil); found.State != "cancelled" || found.Passes != 1 {
		t.Fatalf("cancelled = %+v", found)
	}
	call[generated.Operation](t, main, 202, http.MethodPost, start, object{"action": "start"})
	agent.succeed(t, agent.must(t))
}

// A cancellation that arrives after the exchange cannot undo it, so the import counts as finished.
func TestLateCancellationCompletesImport(t *testing.T) {
	world, agent, instance, _ := prepareIntake(t)
	main := world.main
	created := call[generated.DataImport](t, main, 202, http.MethodPost, "/data-imports", object{"instanceId": instance, "path": "/srv/a"})
	at := "/data-imports/" + created.ID.String()
	agent.imported(t, agent.must(t), protocol.Imported{})
	call[generated.DataImport](t, main, 202, http.MethodPost, at+"/finish", object{"sourceStopped": true})
	agent.fail(t, agent.must(t), "internal", "The power failed.")
	call[generated.DataImport](t, main, 202, http.MethodPost, at+"/cancel", nil)
	agent.fail(t, agent.must(t), "import_completed", "The verified copy was already in place.")
	if found := call[generated.DataImport](t, main, 200, http.MethodGet, at, nil); found.State != "completed" {
		t.Fatalf("state = %+v", found)
	}
}
