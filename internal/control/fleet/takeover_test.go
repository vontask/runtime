package fleet_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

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

	// A hold on either instance or on the application refuses a takeover, and ends one that waits for its agent.
	for _, target := range []object{{"instanceId": fresh}, {"scopeId": main.application}} {
		hold := object{"reason": "Keep the data in place."}
		maps.Copy(hold, target)
		held := call[generated.Hold](t, main, 201, http.MethodPost, "/holds", hold)
		main.refuse(t, "instance_held", http.MethodPost, path, body)
		call[generated.Hold](t, main, 200, http.MethodPost, "/holds/"+held.ID.String()+"/release", object{})
	}

	waiting := call[generated.Operation](t, main, 202, http.MethodPost, path, body)
	world.exec(t, `INSERT INTO administrative_holds (id, workspace_id, instance_id, reason, author_kind, author_name, created_at)
		VALUES ($1, $2, $3, 'Evidence', 'system', 'Runtime', now())`, uuid.New(), main.id, old)

	if taken := agent.claim(t); taken != nil {
		t.Fatalf("a held source gave up its volume: %+v", taken)
	}

	if ended := call[generated.Operation](
		t, main, 200, http.MethodGet, "/operations/"+waiting.ID.String(), nil,
	); ended.Code == nil || *ended.Code != "instance_held" {
		t.Fatalf("a takeover from a held instance ended as %+v", ended)
	}

	world.exec(t, "UPDATE administrative_holds SET released_at = now(), released_by_kind = 'system', release_reason = 'done'")

	queued := call[generated.Operation](t, main, 202, http.MethodPost, path, body)
	main.refuse(t, "data_claimed", http.MethodPost, path, body)
	main.refuse(t, "data_claimed", http.MethodDelete, "/retained-data/"+old.String(), nil)
	operation = agent.must(t)
	if operation.ID != queued.ID.String() || operation.Kind != protocol.KindTakeover || operation.Takeover == nil ||
		operation.Takeover.InstanceID != old.String() || operation.Takeover.Volume != "world" ||
		operation.Takeover.Name != "world" || !operation.Takeover.Replace || operation.Takeover.Source == nil ||
		operation.Takeover.Source.AgentID != agent.id.String() || operation.Takeover.Source.Placement != 1 ||
		operation.Takeover.Source.Provider != "docker" || operation.Takeover.Source.ApplicationID != main.application.String() ||
		operation.Takeover.Source.EnvironmentID != main.env.String() ||
		operation.Takeover.Source.InstanceName == "" || !operation.Takeover.Source.CapturedAt.Equal(world.clock.now) {
		t.Fatalf("unexpected operation %+v", operation)
	}
	if queued.TakenVolumes == nil || len(*queued.TakenVolumes) != 1 ||
		(*queued.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationPending ||
		(*queued.TakenVolumes)[0].Source == nil || (*queued.TakenVolumes)[0].Source.InstanceID != old {
		t.Fatalf("unexpected provenance %+v", queued.TakenVolumes)
	}
	agent.succeed(t, operation)
	settled := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if settled.TakenVolumes == nil || len(*settled.TakenVolumes) != 1 ||
		(*settled.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationUnverified ||
		(*settled.TakenVolumes)[0].VerifiedAt != nil {
		t.Fatalf("unexpected provenance after an unconfirmed takeover %+v", settled.TakenVolumes)
	}
	details := query[json.RawMessage](t, world, "SELECT details FROM audits WHERE action = 'instance.volume_taken' LIMIT 1")
	if !strings.Contains(string(details), old.String()) || !strings.Contains(string(details), `"sourcePlacement": 1`) {
		t.Errorf("the audit record is %s", details)
	}

	// Data on another machine cannot be reached.
	world.exec(t, "UPDATE retained_data SET agent_id = $1", other.id)
	main.refuse(t, "data_elsewhere", http.MethodPost, path, body)
}

// takeoverGround prepares a removed instance with a retained world volume and a stopped receiver on the same agent.
func takeoverGround(t *testing.T) (*world, *tenant, *machine, uuid.UUID, uuid.UUID) {
	t.Helper()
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
	call[generated.Operation](t, main, 202, http.MethodPost, "/instances/"+fresh.String()+"/commands", object{"action": "stop"})
	drain(t, agent)
	size := int64(10)
	agent.submit(t, protocol.Report{Retained: []protocol.Retained{{
		InstanceID: old.String(), Volumes: []protocol.Storage{{Name: "world", Bytes: &size}},
	}}})
	return world, main, agent, old, fresh
}

func postTakeover(t *testing.T, main *tenant, path, key string, body object) generated.Operation {
	t.Helper()
	status, content := transmit(t, http.MethodPost,
		main.world.url+"/api/v1/workspaces/"+main.id.String()+path, body,
		http.Header{"Test-User": {main.user.String()}, "Idempotency-Key": {key}})
	if status != http.StatusAccepted {
		t.Fatalf("takeover %s: %d %s", key, status, content)
	}
	var operation generated.Operation
	if err := json.Unmarshal(content, &operation); err != nil {
		t.Fatal(err)
	}
	return operation
}

func TestTakeoverProvenanceFollowsAttemptsAndEvidence(t *testing.T) {
	world, main, agent, old, fresh := takeoverGround(t)
	path := "/instances/" + fresh.String() + "/volumes/world/takeover"
	body := object{"sourceInstanceId": old, "replace": true}

	queued := postTakeover(t, main, path, "take-1", body)
	if queued.TakenVolumes == nil || len(*queued.TakenVolumes) != 1 {
		t.Fatalf("unexpected provenance %+v", queued.TakenVolumes)
	}
	taken := (*queued.TakenVolumes)[0]
	if taken.Volume != "world" || taken.SourceVolume != "world" ||
		taken.Verification != generated.TakenVolumeVerificationPending ||
		!taken.CapturedAt.Equal(world.clock.now) || taken.VerifiedAt != nil || taken.Source == nil ||
		taken.Source.InstanceID != old || taken.Source.AgentID != agent.id || taken.Source.Placement != 1 ||
		taken.Source.Provider == nil || *taken.Source.Provider != "docker" ||
		taken.Source.InstanceName == nil || *taken.Source.InstanceName == "" ||
		taken.Source.ApplicationID == nil || *taken.Source.ApplicationID != main.application ||
		taken.Source.EnvironmentID == nil || *taken.Source.EnvironmentID != main.env {
		t.Fatalf("unexpected provenance %+v", taken)
	}

	repeated := postTakeover(t, main, path, "take-1", body)
	if repeated.ID != queued.ID || !reflect.DeepEqual(repeated.TakenVolumes, queued.TakenVolumes) {
		t.Fatalf("repeating the request changed provenance: %+v", repeated.TakenVolumes)
	}

	detail := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if !reflect.DeepEqual(detail.TakenVolumes, queued.TakenVolumes) {
		t.Fatalf("detail provenance = %+v", detail.TakenVolumes)
	}
	list := call[generated.OperationPage](t, main, 200, http.MethodGet, "/operations?instanceId="+fresh.String(), nil)
	found := false
	for _, item := range list.Items {
		if item.ID == queued.ID && reflect.DeepEqual(item.TakenVolumes, queued.TakenVolumes) {
			found = true
		}
	}
	if !found {
		t.Fatalf("list did not carry provenance: %+v", list.Items)
	}

	// Another workspace cannot read the operation or the source it names.
	intruder := world.tenant(t, "intruder")
	status, content := transmit(t, http.MethodGet,
		world.url+"/api/v1/workspaces/"+main.id.String()+"/operations/"+queued.ID.String(), nil,
		http.Header{"Test-User": {intruder.user.String()}})
	if status != http.StatusNotFound || codeOf(t, content) != "not_found" {
		t.Fatalf("another workspace read the operation: %d %s", status, content)
	}

	first := agent.must(t)
	if first.ID != queued.ID.String() || first.Takeover == nil || first.Takeover.Source == nil ||
		first.Takeover.Source.InstanceName != *taken.Source.InstanceName ||
		first.Takeover.Source.Placement != taken.Source.Placement ||
		!first.Takeover.Source.CapturedAt.Equal(taken.CapturedAt) {
		t.Fatalf("claimed takeover = %+v", first.Takeover)
	}

	// An expired attempt is reissued without changing or duplicating provenance.
	world.expire(t)
	world.clock.advance(protocol.LeaseDuration + time.Second)
	world.expire(t)
	agent.submit(t, protocol.Report{Retained: []protocol.Retained{{
		InstanceID: old.String(), Volumes: []protocol.Storage{{Name: "world"}},
	}}})
	second := agent.must(t)
	if second.ID != first.ID || second.Attempt != 2 {
		t.Fatalf("unexpected reissued attempt %+v", second)
	}
	detail = call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if len(*detail.TakenVolumes) != 1 || !(*detail.TakenVolumes)[0].CapturedAt.Equal(taken.CapturedAt) ||
		(*detail.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationPending {
		t.Fatalf("provenance changed on reissue: %+v", detail.TakenVolumes)
	}

	diary := newDiary(world)
	exchange := protocol.VolumeExchange{
		Volume: second.Takeover.Name, SourceInstanceID: second.Takeover.InstanceID,
		SourceVolume: second.Takeover.Volume, Source: second.Takeover.Source,
		Verification: protocol.VerificationPending,
	}
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.add(t, protocol.Record{
		Action: protocol.ActionExchange, Phase: protocol.PhaseAnnounced, InstanceID: second.InstanceID,
		OperationID: second.ID, Attempt: second.Attempt, Connected: true, Exchange: &exchange,
	})}})
	detail = call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if (*detail.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationPending {
		t.Fatalf("an announced exchange verified provenance: %+v", detail.TakenVolumes)
	}

	verified := exchange
	verified.Verification = protocol.VerificationVerified
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.add(t, protocol.Record{
		Action: protocol.ActionExchange, Phase: protocol.PhaseEnded, Outcome: protocol.StatusSucceeded,
		InstanceID: second.InstanceID, OperationID: second.ID, Attempt: second.Attempt, Connected: true,
		Exchange: &verified,
	})}})
	detail = call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if (*detail.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationVerified ||
		(*detail.TakenVolumes)[0].VerifiedAt == nil || !(*detail.TakenVolumes)[0].VerifiedAt.Equal(world.clock.now) {
		t.Fatalf("confirmed exchange provenance = %+v", detail.TakenVolumes)
	}

	// Evidence naming another source volume is refused and changes nothing.
	wrong := exchange
	wrong.SourceVolume = "other"
	wrong.Verification = protocol.VerificationVerified
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.add(t, protocol.Record{
		Action: protocol.ActionExchange, Phase: protocol.PhaseEnded, Outcome: protocol.StatusSucceeded,
		InstanceID: second.InstanceID, OperationID: second.ID, Attempt: second.Attempt, Connected: true,
		Exchange: &wrong,
	})}})
	if world.audits(t, "evidence.refused") == 0 {
		t.Fatal("mismatched exchange provenance was accepted")
	}
	detail = call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if (*detail.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationVerified {
		t.Fatalf("refused evidence changed provenance: %+v", detail.TakenVolumes)
	}

	agent.succeed(t, second)
	settled := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if settled.State != generated.OperationStateSucceeded ||
		(*settled.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationVerified {
		t.Fatalf("settled provenance = %+v", settled.TakenVolumes)
	}
	details := query[json.RawMessage](t, world, `SELECT details FROM audits
		WHERE action = 'instance.volume_exchanged' AND details -> 'exchange' ->> 'verification' = 'verified' LIMIT 1`)
	if !strings.Contains(string(details), old.String()) || !strings.Contains(string(details), `"sourceVolume": "world"`) {
		t.Fatalf("exchange audit = %s", details)
	}

	// A later takeover is its own record, and stays unverified when no exchange evidence confirms it.
	later := postTakeover(t, main, path, "take-2", body)
	if later.ID == queued.ID || later.TakenVolumes == nil || len(*later.TakenVolumes) != 1 ||
		(*later.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationPending {
		t.Fatalf("later takeover = %+v", later.TakenVolumes)
	}
	agent.succeed(t, agent.must(t))
	settled = call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+later.ID.String(), nil)
	if (*settled.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationUnverified {
		t.Fatalf("unconfirmed later takeover = %+v", settled.TakenVolumes)
	}
	earlier := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if (*earlier.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationVerified {
		t.Fatalf("earlier provenance changed: %+v", earlier.TakenVolumes)
	}
}

func TestTakeoverProvenanceIsUnavailableWithoutSourceIdentity(t *testing.T) {
	world, main, agent, old, fresh := takeoverGround(t)
	world.exec(t, "UPDATE instances SET agent_id = NULL WHERE id = $1", old)
	path := "/instances/" + fresh.String() + "/volumes/world/takeover"
	queued := postTakeover(t, main, path, "take-missing", object{"sourceInstanceId": old, "replace": true})
	if queued.TakenVolumes == nil || len(*queued.TakenVolumes) != 1 {
		t.Fatalf("unexpected provenance %+v", queued.TakenVolumes)
	}
	taken := (*queued.TakenVolumes)[0]
	if taken.Volume != "world" || taken.SourceVolume != "world" || taken.Source != nil ||
		taken.Verification != generated.TakenVolumeVerificationUnavailable || taken.VerifiedAt != nil ||
		!taken.CapturedAt.Equal(world.clock.now) {
		t.Fatalf("unavailable provenance = %+v", taken)
	}
	operation := agent.must(t)
	if operation.Takeover == nil || operation.Takeover.Source != nil {
		t.Fatalf("claimed takeover carried a source: %+v", operation.Takeover)
	}
	agent.succeed(t, operation)
	detail := call[generated.Operation](t, main, 200, http.MethodGet, "/operations/"+queued.ID.String(), nil)
	if detail.TakenVolumes == nil || len(*detail.TakenVolumes) != 1 ||
		(*detail.TakenVolumes)[0].Source != nil ||
		(*detail.TakenVolumes)[0].Verification != generated.TakenVolumeVerificationUnavailable {
		t.Fatalf("unavailable provenance after ending = %+v", detail.TakenVolumes)
	}
}
