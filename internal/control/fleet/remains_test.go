package fleet_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// shelf holds one registry for every workspace.
type shelf struct{}

func (shelf) Open(
	_ context.Context, _ database.Source, _ uuid.UUID, image string,
) (*protocol.Registry, error) {
	if release.ImageHost(image) != "private.example.com" {
		return nil, nil
	}
	return &protocol.Registry{Host: "private.example.com", Username: "deploy", Password: secretValue}, nil
}

// native lets the agent enforce everything.
func (machine *machine) native(capabilities ...protocol.Capability) {
	offered := &machine.providers[0].Capabilities
	*offered = append(slices.Clone(*offered), capabilities...)
}

func (machine *machine) submit(t *testing.T, report protocol.Report) {
	t.Helper()
	machine.sequence++
	report.Sequence, report.Providers = machine.sequence, machine.providers
	report.Capacity = release.Resources{MemoryBytes: machine.memory, CPUMillis: 100000}
	for _, instance := range machine.instances {
		report.Instances = append(report.Instances, instance)
	}
	if status, content := machine.send(t, http.MethodPost, protocol.PathReports, report); status != 200 {
		t.Fatalf("report: %d %s", status, content)
	}
}

func TestLimitsArePlacedOnlyWhereTheyAreEnforced(t *testing.T) {
	world := newWorld(t)
	main := world.main
	weak := main.enrol(t, "weak", 100*mebibyte)
	limited := main.shape(t, main.application, "limited", func(workload *release.Workload) {
		workload.Limits = release.Limits{MemoryBytes: mebibyte}
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/world"}}
	})
	main.scale(t, 1, 1)
	main.deploy(t, limited)
	if weak.claim(t) != nil {
		t.Fatal("an agent that cannot enforce the limit was given the instance")
	}
	capacity := call[generated.Capacity](t, main, 200, http.MethodGet, "/capacity", nil)
	if len(capacity.Unsatisfied) != 1 || !slices.Contains(capacity.Unsatisfied[0].Capabilities, "limits.memory") ||
		capacity.Unsatisfied[0].Reasons[0].Code != generated.CapacityReasonCodeCapabilityMissing {
		t.Fatalf("the shortage is explained as %+v", capacity.Unsatisfied)
	}
	strong := main.enrol(t, "strong", 100*mebibyte)
	strong.native(protocol.CapabilityMemoryLimit, protocol.CapabilityVolumes)
	strong.report(t)
	world.reconcile(t)
	if operation := strong.must(t); operation.Release.Manifest.Workload.Volumes[0].Name != "world" {
		t.Fatalf("unexpected operation %+v", operation)
	}
}

func TestNewInstancesAvoidAllocatedPorts(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	id := main.instances(t)[0].ID.String()
	seen := agent.instances[id]
	seen.Ports = []release.Port{{Name: "game", Container: 25565, Host: 31000}}
	agent.instances[id] = seen
	agent.report(t)
	second := main.scope(t, "second")
	fixed := main.shape(t, second, "fixed", func(workload *release.Workload) {
		workload.Ports = []release.Port{{Name: "game", Container: 25565, Host: 31000}}
	})
	main.target(t, second, object{"replicas": 1})
	main.deploy(t, fixed)
	if agent.claim(t) != nil {
		t.Fatal("a fixed port was placed where another instance uses it")
	}
	free := main.enrol(t, "two", 100*mebibyte)
	world.reconcile(t)
	if operation := free.must(t); operation.Release.ID != fixed.String() {
		t.Fatalf("unexpected operation %+v", operation)
	}
}

func TestRegistryAccessAccompaniesOnlyWhatMayPull(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	private := main.shape(t, main.application, "private", func(workload *release.Workload) {
		workload.Image = "private.example.com/app:1"
	})
	main.scale(t, 1, 1)
	main.deploy(t, private)
	operation := agent.must(t)
	if operation.Registry == nil || operation.Registry.Password != secretValue {
		t.Fatal("a deployment of a private image has no access")
	}
	agent.succeed(t, operation)
	path := "/instances/" + operation.InstanceID + "/commands"
	for action, wanted := range map[string]bool{"restart": true, "stop": false} {
		call[generated.Operation](t, main, 202, http.MethodPost, path, object{"action": action})
		operation := agent.must(t)
		if (operation.Registry != nil) != wanted {
			t.Errorf("%s: access is %v", action, operation.Registry != nil)
		}
		agent.succeed(t, operation)
	}
	public := main.release(t, main.application, "public", mebibyte)
	main.deploy(t, public)
	if operation := agent.must(t); operation.Registry != nil {
		t.Error("a public image was sent with access to another registry")
	}
	if strings.Contains(world.logs.content.String(), secretValue) {
		t.Error("the password was logged")
	}
}

func TestCrashesAreKeptAndBounded(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	active := main.serving(t, 1, 1, agent)
	id := main.instances(t)[0].ID
	other := main.enrol(t, "two", 100*mebibyte)
	crash := func(number int) protocol.Crash {
		return protocol.Crash{
			ID: "crash-" + strconv.Itoa(number), InstanceID: id.String(), Placement: 1, ReleaseID: active.String(),
			At: world.clock.now.Add(time.Duration(number) * time.Second), ExitCode: 137, MemoryExhausted: true,
			Restarted: number%2 == 0, Output: "line \x00" + strconv.Itoa(number),
		}
	}
	for batch := range 6 {
		var reported []protocol.Crash
		for index := range 10 {
			reported = append(reported, crash(batch*10+index))
		}
		// The second report repeats everything, as an agent does after a lost response.
		agent.submit(t, protocol.Report{Crashes: reported})
		agent.submit(t, protocol.Report{Crashes: reported})
	}
	agent.submit(t, protocol.Report{Crashes: []protocol.Crash{
		{}, {ID: "x", InstanceID: "nonsense"}, {ID: strings.Repeat("x", 100), InstanceID: id.String(), At: world.clock.now},
	}})
	other.submit(t, protocol.Report{Crashes: []protocol.Crash{crash(900)}})
	path := "/instances/" + id.String() + "/crashes"
	found := call[generated.CrashList](t, main, 200, http.MethodGet, path, nil).Items
	if len(found) != 50 || found[0].ID != "crash-59" || found[49].ID != "crash-10" {
		t.Fatalf("%d crashes are kept", len(found))
	}
	if text(found[0].Output) != "line 59" || !found[0].MemoryExhausted || found[0].Restarted || *found[0].ReleaseID != active {
		t.Errorf("unexpected crash %+v", found[0])
	}
	// Whoever may see instances but not their consoles learns of the crash and not of its output.
	world.exec(t, "UPDATE grants SET role = 'viewer'")
	if hidden := call[generated.CrashList](t, main, 200, http.MethodGet, path, nil).Items; hidden[0].Output != nil {
		t.Error("a viewer reads the output")
	}
}

func TestRetainedDataHasPages(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 3, 1, agent)
	var left []protocol.Retained
	for _, instance := range main.instances(t) {
		left = append(left, protocol.Retained{InstanceID: instance.ID.String(), Files: true})
	}
	main.scale(t, 0, 1)
	world.reconcile(t)
	drain(t, agent)
	agent.submit(t, protocol.Report{Retained: left})
	// Instances that were removed at the same moment still have one order.
	world.exec(t, "UPDATE instances SET removed_at = date_trunc('second', removed_at) WHERE removed_at IS NOT NULL")
	seen := map[uuid.UUID]bool{}
	path := "/retained-data?limit=2"
	first := call[generated.RetainedDataPage](t, main, 200, http.MethodGet, path, nil)
	if len(first.Items) != 2 || first.NextCursor == nil {
		t.Fatalf("the first page is %+v", first)
	}
	second := call[generated.RetainedDataPage](t, main, 200, http.MethodGet, path+"&cursor="+*first.NextCursor, nil)
	if len(second.Items) != 1 || second.NextCursor != nil {
		t.Fatalf("the second page is %+v", second)
	}
	for _, item := range append(first.Items, second.Items...) {
		seen[item.InstanceID] = true
	}
	if len(seen) != 3 {
		t.Errorf("%d instances are listed", len(seen))
	}
	main.refuse(t, "invalid_request", http.MethodGet, "/retained-data?cursor=nonsense", nil)
}

func TestDataOfRemovedInstancesIsDeletedOnlyOnRequest(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.serving(t, 1, 1, agent)
	id := main.instances(t)[0].ID
	path := "/retained-data/" + id.String()
	size := int64(4096)
	left := protocol.Report{Retained: []protocol.Retained{{
		InstanceID: id.String(), Volumes: []protocol.Storage{{Name: "world", Bytes: &size}, {Name: "../bad"}}, Files: true,
	}, {InstanceID: uuid.NewString()}, {InstanceID: "nonsense"}}}
	list := func() []generated.RetainedData {
		t.Helper()
		return call[generated.RetainedDataPage](t, main, 200, http.MethodGet, "/retained-data", nil).Items
	}

	// An agent cannot declare the data of an instance that still exists as left behind.
	agent.submit(t, left)
	if len(list()) != 0 {
		t.Fatal("an existing instance has retained data")
	}
	main.refuse(t, "instance_present", http.MethodDelete, path, nil)

	main.scale(t, 0, 1)
	world.reconcile(t)
	drain(t, agent)
	main.refuse(t, "not_found", http.MethodDelete, path, nil)
	agent.submit(t, left)
	found := list()
	if len(found) != 1 || found[0].InstanceID != id || len(found[0].Volumes) != 1 || *found[0].Volumes[0].Bytes != size {
		t.Fatalf("retained %+v", found)
	}
	if agent.claim(t) != nil {
		t.Fatal("removing an instance asked for its data to be deleted")
	}

	world.exec(t, "UPDATE grants SET role = 'viewer'")
	main.refuse(t, "forbidden", http.MethodDelete, path, nil)
	world.exec(t, "UPDATE grants SET role = 'operator'")
	queued := call[generated.Operation](t, main, 202, http.MethodDelete, path, nil)
	if repeated := call[generated.Operation](t, main, 202, http.MethodDelete, path, nil); repeated.ID != queued.ID {
		t.Error("repeating the request queued another operation")
	}
	operation := agent.must(t)
	if operation.Kind != protocol.KindErase || operation.InstanceID != id.String() {
		t.Fatalf("unexpected operation %+v", operation)
	}
	agent.fail(t, operation, "provider_failed", "The disk is busy.")
	if len(list()) != 1 {
		t.Fatal("a failed deletion forgot the data")
	}
	call[generated.Operation](t, main, 202, http.MethodDelete, path, nil)
	operation = agent.must(t)
	if status, content := agent.result(t, operation, protocol.Result{Status: protocol.StatusSucceeded}); status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
	if len(list()) != 0 {
		t.Error("deleted data is still listed")
	}
	details := query[json.RawMessage](t, world, "SELECT details FROM audits WHERE action = 'instance.data_erased' LIMIT 1")
	if !strings.Contains(string(details), `"world"`) {
		t.Errorf("the audit record is %s", details)
	}
}
