package fleet_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func TestVolumeTakeoverIsExplicitAndExclusive(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	agent.native(protocol.CapabilityVolumes, protocol.CapabilityTakeover)
	agent.report(t)
	stored := main.shape(t, main.application, "stored", func(workload *release.Workload) {
		workload.Volumes = []release.Volume{{Name: "world", Mount: "/world"}}
	})
	main.scale(t, 1, 1)
	main.deploy(t, stored)
	drain(t, agent)
	old := main.instances(t)[0].ID
	main.scale(t, 0, 1)
	world.reconcile(t)
	drain(t, agent)
	main.scale(t, 1, 1)
	world.reconcile(t)
	drain(t, agent)
	fresh := main.instances(t)[0].ID
	other := main.enrol(t, "two", 100*mebibyte)
	path := "/instances/" + fresh.String() + "/volumes/world/takeover"
	body := object{"sourceInstanceId": old, "replace": true}

	main.refuse(t, "instance_running", http.MethodPost, path, body)
	call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+fresh.String()+"/commands", object{"action": "stop"})
	drain(t, agent)
	main.refuse(t, "not_found", http.MethodPost, path, body)
	size := int64(10)
	left := protocol.Report{Retained: []protocol.Retained{{
		InstanceID: old.String(), Volumes: []protocol.Storage{{Name: "world", Bytes: &size}},
	}}}
	agent.submit(t, left)
	for code, change := range map[string]object{
		"not_found":       {"sourceInstanceId": uuid.New()},
		"invalid_request": {"sourceInstanceId": fresh},
	} {
		main.refuse(t, code, http.MethodPost, path, change)
	}
	main.refuse(t, "volume_undeclared", http.MethodPost, "/instances/"+fresh.String()+"/volumes/other/takeover", body)
	main.refuse(t, "not_found", http.MethodPost, path, object{"sourceInstanceId": old, "sourceVolume": "other"})

	// Both permissions are needed at both instances.
	world.exec(t, "UPDATE grants SET role = 'viewer'")
	main.refuse(t, "forbidden", http.MethodPost, path, body)
	world.exec(t, "UPDATE grants SET role = 'operator'")

	erasure := call[generated.Operation](t, main, 202, http.MethodDelete, "/retained-data/"+old.String(), nil)
	main.refuse(t, "data_erasing", http.MethodPost, path, body)
	operation := agent.must(t)
	if operation.ID != erasure.ID.String() {
		t.Fatalf("unexpected operation %+v", operation)
	}
	agent.fail(t, operation, "provider_failed", "The disk is busy.")

	queued := call[generated.Operation](t, main, 202, http.MethodPost, path, body)
	main.refuse(t, "data_claimed", http.MethodPost, path, body)
	main.refuse(t, "data_claimed", http.MethodDelete, "/retained-data/"+old.String(), nil)
	operation = agent.must(t)
	if operation.ID != queued.ID.String() || operation.Kind != protocol.KindTakeover || operation.Takeover == nil ||
		*operation.Takeover != (protocol.Takeover{InstanceID: old.String(), Volume: "world", Name: "world", Replace: true}) {
		t.Fatalf("unexpected operation %+v", operation)
	}
	agent.succeed(t, operation)
	details := query[json.RawMessage](t, world, "SELECT details FROM audits WHERE action = 'instance.volume_taken' LIMIT 1")
	if !strings.Contains(string(details), old.String()) {
		t.Errorf("the audit record is %s", details)
	}

	// Data on another machine cannot be reached.
	world.exec(t, "UPDATE retained_data SET agent_id = $1", other.id)
	main.refuse(t, "data_elsewhere", http.MethodPost, path, body)
}
