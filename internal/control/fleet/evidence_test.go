package fleet_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// diary writes a valid journal.
type diary struct {
	id       string
	sequence int64
	previous string
	at       time.Time
}

func newDiary(world *world) *diary { return &diary{id: uuid.NewString(), at: world.clock.now} }

func seal(t *testing.T, record protocol.Record) protocol.Record {
	t.Helper()
	hash, err := protocol.HashRecord(record)
	if err != nil {
		t.Fatal(err)
	}
	record.Hash = hash
	return record
}

func (diary *diary) add(t *testing.T, record protocol.Record) protocol.Record {
	t.Helper()
	diary.sequence++
	record.ID, record.Sequence, record.Previous, record.Count = uuid.NewString(), diary.sequence, diary.previous, 1
	if record.At.IsZero() {
		record.At = diary.at
	}
	record = seal(t, record)
	diary.previous = record.Hash
	return record
}

func (diary *diary) contact(t *testing.T) protocol.Record {
	t.Helper()
	return diary.add(t, protocol.Record{Action: protocol.ActionLost, Phase: protocol.PhaseObserved})
}

func (machine *machine) deliver(t *testing.T, batch protocol.Batch) protocol.Receipt {
	t.Helper()
	status, content := machine.send(t, http.MethodPost, protocol.PathEvidence, batch)
	if status != 200 {
		t.Fatalf("evidence: %d %s", status, content)
	}
	var receipt protocol.Receipt
	if err := json.Unmarshal(content, &receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func (world *world) audits(t *testing.T, action string) int {
	t.Helper()
	return query[int](t, world, "SELECT count(*) FROM audits WHERE action = $1", action)
}

func TestEvidenceIsRecordedOnce(t *testing.T) { // RC-GOV-11
	world := newWorld(t)
	agent := world.main.enrol(t, "one", 0)
	diary := newDiary(world)
	batch := protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.contact(t), diary.contact(t)}}
	for range 2 {
		if receipt := agent.deliver(t, batch); receipt.Sequence != 2 {
			t.Fatalf("acknowledged %d", receipt.Sequence)
		}
	}
	batch.Records = append(batch.Records, diary.contact(t))
	if receipt := agent.deliver(t, batch); receipt.Sequence != 3 {
		t.Fatalf("acknowledged %d", receipt.Sequence)
	}
	if count := world.audits(t, protocol.ActionLost); count != 3 {
		t.Fatalf("%d records for 3 events", count)
	}
	if faults := query[int](t, world, "SELECT count(*) FROM audits WHERE action LIKE 'evidence.%'"); faults != 0 {
		t.Fatalf("%d faults in a sound journal", faults)
	}
}

func TestEvidenceShowsTampering(t *testing.T) { // RC-GOV-12
	world := newWorld(t)
	agent := world.main.enrol(t, "one", 0)
	diary := newDiary(world)
	records := []protocol.Record{diary.contact(t), diary.contact(t), diary.contact(t), diary.contact(t), diary.contact(t)}
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: records[:1]})

	changed := records[0]
	changed.Action = protocol.ActionRegained
	for range 2 {
		if receipt := agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{seal(t, changed)}}); receipt.Sequence != 1 {
			t.Fatalf("acknowledged %d", receipt.Sequence)
		}
	}
	if world.audits(t, protocol.ActionRegained) != 0 || world.audits(t, "evidence.altered") != 1 {
		t.Fatal("an altered repeat was recorded as evidence, or not reported exactly once")
	}

	if receipt := agent.deliver(t, protocol.Batch{Journal: diary.id, Records: records[3:4]}); receipt.Sequence != 4 {
		t.Fatalf("acknowledged %d", receipt.Sequence)
	}
	gap := query[string](t, world, `SELECT (details ->> 'firstSequence') || '-' || (details ->> 'lastSequence') FROM audits
		WHERE action = 'evidence.missing'`)
	if gap != "2-3" {
		t.Fatalf("the gap is %s", gap)
	}

	broken := records[4]
	broken.Previous = strings.Repeat("0", 64)
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{seal(t, broken)}})
	forged := diary.contact(t)
	forged.Count = 9
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{forged}})
	codes := query[string](t, world, "SELECT string_agg(code, ',' ORDER BY id) FROM audits WHERE action = 'evidence.altered'")
	if codes != "repeat_altered,chain_broken,hash_mismatch" {
		t.Fatalf("recorded %s", codes)
	}

	next := newDiary(world)
	agent.deliver(t, protocol.Batch{Journal: next.id, Records: []protocol.Record{next.contact(t)}})
	last := query[string](t, world, "SELECT details ->> 'lastSequence' FROM audits WHERE action = 'evidence.replaced'")
	if last != "6" {
		t.Fatalf("the replaced journal ended at %s", last)
	}
}

func TestEvidenceSurvivesALostLease(t *testing.T) { // RC-GOV-02
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	world.expire(t)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	operation := agent.must(t)
	diary := newDiary(world)
	world.clock.advance(time.Hour)
	world.expire(t)
	record := protocol.Record{
		Action: protocol.ActionPromote, Phase: protocol.PhaseEnded, Outcome: protocol.StatusFailed, Code: "promotion_failed",
		InstanceID: operation.InstanceID, OperationID: operation.ID, Attempt: 1, ReleaseID: operation.Release.ID,
		Paths: []string{"server.properties", "not/ours/" + secretValue},
	}
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.add(t, record)}})
	found := query[string](t, world, `SELECT concat_ws(' ', actor_kind, outcome, code, details ->> 'late', details ->> 'paths',
		details ->> 'pathsOmitted', operation_id = $1, scope_id = $2) FROM audits WHERE action = 'release.promoted'`,
		operation.ID, main.application)
	if found != `agent failed promotion_failed true ["server.properties"] 1 t t` {
		t.Fatalf("recorded %s", found)
	}
}

func TestEvidenceCannotNameOthersOrAddWords(t *testing.T) {
	world := newWorld(t)
	main := world.main
	agent, other := main.enrol(t, "one", 100*mebibyte), main.enrol(t, "two", 0)
	main.serving(t, 1, 1, agent)
	instance := main.instances(t)[0].ID.String()
	diary := newDiary(world)
	drift := protocol.Record{Action: protocol.ActionDrift, Phase: protocol.PhaseObserved, InstanceID: instance, Connected: true}
	records := []protocol.Record{
		diary.add(t, drift),
		diary.add(t, protocol.Record{Action: secretValue, Phase: protocol.PhaseObserved}),
		diary.add(t, protocol.Record{Action: protocol.ActionLost, Phase: secretValue}),
		diary.add(t, protocol.Record{Action: protocol.ActionLost, Phase: protocol.PhaseObserved, Code: secretValue}),
	}
	if receipt := other.deliver(t, protocol.Batch{Journal: diary.id, Records: records}); receipt.Sequence != 4 {
		t.Fatalf("acknowledged %d", receipt.Sequence)
	}
	if world.audits(t, "evidence.refused") != 3 || world.audits(t, protocol.ActionDrift) != 0 {
		t.Fatal("evidence about another agent's instance, or in unknown words, was believed")
	}
	mine := newDiary(world)
	agent.deliver(t, protocol.Batch{Journal: mine.id, Records: []protocol.Record{mine.add(t, drift)}})
	author := query[string](t, world, "SELECT actor_kind || reporter_id::text FROM audits WHERE action = 'instance.drifted'")
	if author != "unknown"+agent.id.String() {
		t.Fatalf("drift was attributed to %s", author)
	}
	if strings.Contains(query[string](t, world, "SELECT string_agg(a::text, ' ') FROM audits a"), secretValue) {
		t.Fatal("agent text entered the audit log")
	}
}

func TestLossSummaryIsRecordedOnce(t *testing.T) { // RC-GOV-13
	world := newWorld(t)
	agent := world.main.enrol(t, "one", 0)
	lost := &protocol.Loss{Counts: map[string]int64{protocol.ActionDrift: 7, secretValue: 2}, First: world.clock.now, Last: world.clock.now}
	batch := protocol.Batch{Journal: uuid.NewString(), Lost: lost}
	for range 2 {
		if receipt := agent.deliver(t, batch); !receipt.Lost {
			t.Fatal("the summary was not acknowledged")
		}
	}
	if counts := query[string](t, world, "SELECT details ->> 'counts' FROM audits WHERE action = 'evidence.lost'"); counts != `{"unrecognised": 2, "instance.drifted": 7}` {
		t.Fatalf("recorded %s", counts)
	}
	if world.audits(t, "evidence.lost") != 1 {
		t.Fatal("the summary was recorded twice")
	}
}

func TestRevokedAgentIsRefusedEverywhere(t *testing.T) { // RC-GOV-15
	world := newWorld(t)
	main := world.main
	agent := main.enrol(t, "one", 100*mebibyte)
	main.scale(t, 1, 1)
	main.deploy(t, main.release(t, main.application, "first", mebibyte))
	operation := agent.must(t)
	diary := newDiary(world)
	agent.deliver(t, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.contact(t), diary.contact(t)}})
	call[any](t, main, 204, http.MethodDelete, "/agents/"+agent.id.String(), nil)
	for _, request := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, protocol.PathReports, protocol.Report{Sequence: 99}},
		{http.MethodPost, protocol.PathClaims, protocol.Claim{}},
		{http.MethodPost, protocol.PathOperations + "/" + operation.ID + "/renewals", protocol.Renewal{Attempt: 1, Placement: 1}},
		{http.MethodPost, protocol.PathOperations + "/" + operation.ID + "/results", protocol.Result{Attempt: 1, Placement: 1, Status: protocol.StatusSucceeded}},
		{http.MethodPost, protocol.PathEvidence, protocol.Batch{Journal: diary.id, Records: []protocol.Record{diary.contact(t)}}},
		{http.MethodGet, protocol.PathBlobs + "/" + operation.Release.Manifest.Files[0].Digest, nil},
	} {
		if status, _ := agent.send(t, request.method, request.path, request.body); status != 401 {
			t.Errorf("%s %s: %d", request.method, request.path, status)
		}
	}
	last := query[string](t, world, "SELECT details -> 'lastEvidence' ->> 'sequence' FROM audits WHERE action = 'agent.revoked'")
	kept := query[int](t, world, "SELECT sequence FROM agent_journals WHERE agent_id = $1", agent.id)
	if last != "2" || kept != 2 {
		t.Fatalf("the last evidence is %s and %d", last, kept)
	}
	if refused := query[int](t, world, "SELECT count(*) FROM audits WHERE action = 'credential.rejected' AND code = 'agent_revoked' AND workspace_id = $1", main.id); refused != 1 {
		t.Fatalf("%d refusals were recorded", refused)
	}
	if page := call[generated.AgentPage](t, main, 200, http.MethodGet, "/agents", nil); len(page.Items) != 0 {
		t.Fatal("a revoked agent is still listed")
	}
}
