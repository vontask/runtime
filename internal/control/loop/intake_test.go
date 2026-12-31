package loop_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/protocol"
)

// absent describes files that are gone.
func (f *fixture) absent(t *testing.T, instance int, paths ...string) protocol.Observation {
	t.Helper()

	observed := f.observation(t, f.instances[instance], nil)

	for _, path := range paths {
		observed.Changes = append(observed.Changes, protocol.Change{
			Path: path, Form: protocol.FormMissing, First: time.Now(), Latest: time.Now(), Count: 1,
			Origin: protocol.Origin{Kind: "unknown"},
		})
	}

	return observed
}

// session records that a person edited files of an instance through Runtime, and returns the session's ID.
func (f *fixture) session(t *testing.T, author *person, instance int) string {
	t.Helper()

	id := uuid.New()
	ctx := access.Attach(t.Context(), access.Principal{Kind: "user", ID: author.id, Name: "editor"})
	err := database.Transact(ctx, f.control.Pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, audit.Record{
			Workspace: f.space, Action: "file.change_requested", Kind: "instance", Resource: f.instances[instance],
			Scope: f.app, Environment: &f.preview, Details: object{"sessionId": id.String()},
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	return id.String()
}

func (f *fixture) count(t *testing.T) int {
	t.Helper()

	return query[int](t, f, "SELECT count(*) FROM loop_changes")
}

func TestIntakeAcceptsOnlyTheAgentsOwn(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	edits := map[string]string{"notes.txt": "live"}
	stranger := f.enrol(t, "two")

	var receipt protocol.ObservationReceipt

	batch := protocol.ObservationBatch{Observations: []protocol.Observation{f.observation(t, f.instances[0], edits)}}

	if status := stranger.send(t, protocol.PathObservations, batch, &receipt); status != 200 || len(receipt.Accepted) > 0 {
		t.Errorf("another agent: %d %+v", status, receipt)
	}

	moved := f.observation(t, f.instances[0], edits)
	moved.Placement = 2

	foreign := f.observation(t, f.instances[0], edits)
	foreign.ReleaseID = uuid.NewString()

	unmanaged := f.observation(t, f.instances[0], map[string]string{"world/level.dat": "live", "../notes.txt": "live"})

	if receipt := f.report(t, moved, foreign, unmanaged); len(receipt.Accepted) > 0 || f.count(t) > 0 {
		t.Errorf("receipt %+v, %d changes", receipt, f.count(t))
	}

	anonymous := &agent{url: f.agent.url, header: map[string][]string{}}

	if status := anonymous.send(t, protocol.PathObservations, batch, nil); status != 401 && status != 426 {
		t.Errorf("without a credential: %d", status)
	}
}

func TestIntakeIsBounded(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	observed := f.observation(t, f.instances[0], nil)
	observed.Settled = slices.Repeat([]string{"notes.txt"}, 10_001)

	batch := protocol.ObservationBatch{Observations: []protocol.Observation{observed}}

	if status := f.agent.send(t, protocol.PathObservations, batch, nil); status != 413 {
		t.Errorf("too many paths: %d", status)
	}

	large := f.edit(t, 0, "notes.txt", strings.Repeat("a", 256<<10+1))

	if large.State != generated.LoopWithheld || *large.Reason != "too_large" {
		t.Errorf("large file %+v", large)
	}

	binary := f.edit(t, 1, "notes.txt", "a\x00b")

	if binary.State != generated.LoopWithheld || *binary.Reason != "binary" {
		t.Errorf("binary file %+v", binary)
	}

	broken := f.observation(t, f.instances[0], map[string]string{"config.yml": replace(inherited, "motd: hi", "motd: b")})
	broken.Changes[0].Patch = json.RawMessage(`{"operations":[{"op":"explode","path":["motd"]}]}`)

	f.report(t, broken)

	if found := f.latest(t, 0, "config.yml"); found.State != generated.LoopWithheld || *found.Reason != "malformed" {
		t.Errorf("broken patch %+v", found)
	}

	f.settled(t)

	if f.revisions(t) > 0 {
		t.Error("something was published")
	}
}

// An agent repeats a report until it is acknowledged. A delayed one never replaces what came after it.
func TestReportsRepeatWithoutEffect(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	first := f.observation(t, f.instances[0], map[string]string{"notes.txt": "first"})
	receipt := f.report(t, first)
	want := protocol.AcceptedChange{
		InstanceID: f.instances[0].String(), Path: "notes.txt", Digest: first.Changes[0].Digest, Form: protocol.FormContent,
	}

	if len(receipt.Accepted) != 1 || receipt.Accepted[0] != want {
		t.Fatalf("receipt %+v", receipt)
	}

	f.report(t, first)

	change := f.latest(t, 0, "notes.txt")
	records := query[int](t, f, "SELECT count(*) FROM audits WHERE resource_id = $1", change.ID)

	if f.count(t) != 1 || records != 1 {
		t.Errorf("%d changes, %d records", f.count(t), records)
	}

	f.report(t, f.observation(t, f.instances[0], map[string]string{"notes.txt": "second"}))

	if found := f.change(t, change.ID); found.State != generated.LoopSuperseded || *found.Reason != "newer_content" {
		t.Errorf("earlier change %+v", found)
	}

	if receipt := f.report(t, first); len(receipt.Accepted) != 1 {
		t.Errorf("delayed report %+v", receipt)
	}

	second := f.latest(t, 0, "notes.txt")

	if second.ID == change.ID || f.count(t) != 2 {
		t.Errorf("%d changes, latest %+v", f.count(t), second)
	}

	settled := f.observation(t, f.instances[0], nil)
	settled.Settled = []string{"notes.txt"}

	if receipt := f.report(t, settled); len(receipt.Accepted) != 1 || receipt.Accepted[0].Digest != "" {
		t.Errorf("receipt %+v", receipt)
	}

	if found := f.change(t, second.ID); found.State != generated.LoopSuperseded || *found.Reason != "settled" {
		t.Errorf("settled change %+v", found)
	}
}

// A credential that slips through an agent is dropped at the control plane, and one that the agent recognised holds
// back only its own key.
func TestCredentialsNeverBecomeConfiguration(t *testing.T) {
	const password = "Tr0ub4dor-and-3"

	f := newFixture(t)

	f.policy(t, generated.LoopDirect)

	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": "database", "value": password})

	f.publish(t, f.root, object{
		"scopeId": f.app, "kind": "variable", "path": "database.password", "variable": object{"secret": object{"id": secret.ID}},
	}, object{
		"scopeId": f.app, "kind": "file", "path": "database.yml",
		"file": object{"text": "host: a\npassword: ${database.password}\n", "template": true},
	})
	f.build(t)

	// Reported as an older agent might, with the value itself, plainly and behind an escape.
	for index, form := range []protocol.ChangeForm{protocol.FormContent, protocol.FormPatch} {
		observed := f.observation(t, f.instances[index], map[string]string{"database.yml": "host: b\n"})
		observed.Changes[0].Form = form
		observed.Changes[0].Content, observed.Changes[0].Patch = nil, nil

		if form == protocol.FormContent {
			observed.Changes[0].Content = []byte("password: " + password)
		} else {
			observed.Changes[0].Patch = json.RawMessage(
				`{"operations":[{"op":"set","path":["copy"],"value":"Tr0ub4dor-and-3"}]}`)
		}

		f.report(t, observed)

		found := f.latest(t, index, "database.yml")

		if found.State != generated.LoopWithheld || *found.Reason != "secret_present" {
			t.Errorf("%s: %+v", form, found)
		}
	}

	observed := f.observation(t, f.instances[0], map[string]string{
		"config.yml": inherited + "mail:\n  host: smtp\n  password: ${config.mail.password}\n",
	})
	observed.Changes[0].Findings = []protocol.Finding{
		{Kind: "name", Confidence: "likely", Key: []string{"mail", "password"}, Reference: "config.mail.password", Line: 4},
		{Kind: password, Confidence: "likely"},
	}

	f.report(t, observed)
	f.pass(t)

	change := f.reach(t, f.latest(t, 0, "config.yml").ID, generated.LoopHeld, "credential")

	if !strings.Contains(*change.Message, "mail.password") || len(*change.Findings) != 1 ||
		*(*change.Findings)[0].Reference != "config.mail.password" {
		t.Errorf("change %+v", change)
	}

	if entry := f.entry(t, "config.yml", &f.preview); entry != `{"operations":[{"op":"set","path":["mail"],"value":{"host":"smtp"}}]}` {
		t.Errorf("entry %s", entry)
	}

	f.settled(t)

	if f.revisions(t) != 1 {
		t.Errorf("%d revisions", f.revisions(t))
	}

	if verdict := f.decide(t, f.root, "publish", change.ID)[0]; verdict.Accepted || *verdict.Code != "credential" {
		t.Errorf("verdict %+v", verdict)
	}
}

// Rulings reach the agent that holds the instance and no other one.
func TestDecisionsBecomeRulings(t *testing.T) {
	f := newFixture(t)

	f.policy(t, generated.LoopObserve)

	kept := f.edit(t, 0, "notes.txt", "kept")
	discarded := f.edit(t, 1, "notes.txt", "discarded")

	f.decide(t, f.root, "keep", kept.ID)
	f.decide(t, f.root, "restore", discarded.ID)

	handler := loop.NewHandler(f.control.Pool, loop.Options{})
	decisions, err := handler.ListDecisions(t.Context(), f.control.Pool, f.agent.id)

	if err != nil {
		t.Fatal(err)
	}

	for index, want := range []protocol.Ruling{
		{ChangeID: kept.ID.String(), Path: "notes.txt", Digest: *kept.Digest, Action: "tolerate"},
		{ChangeID: discarded.ID.String(), Path: "notes.txt", Digest: *discarded.Digest, Action: "restore"},
	} {
		if rulings := decisions[f.instances[index]].Rulings; len(rulings) != 1 || rulings[0] != want {
			t.Errorf("rulings %+v, want %+v", rulings, want)
		}
	}

	decisions, err = handler.ListDecisions(t.Context(), f.control.Pool, f.enrol(t, "two").id)

	if err != nil || len(decisions) > 0 {
		t.Errorf("another agent: %+v, %v", decisions, err)
	}

	// The agent says what it did.
	restored := f.observation(t, f.instances[1], map[string]string{"notes.txt": "discarded"})
	restored.Changes[0].Action = protocol.DriftRestore

	f.report(t, restored)

	if found := f.change(t, discarded.ID); found.State != generated.LoopRestored {
		t.Errorf("restored change %+v", found)
	}
}

// An agent that recognises fewer credentials than the control plane must not bring one into its storage.
func TestUnrecognisedCredentialsAreNotStored(t *testing.T) {
	f := newFixture(t)

	const password, token = "hunter2-Tr0ub4dor", "ghp_0123456789abcdefghijABCDEFGHIJ012345"

	f.policy(t, generated.LoopDirect)

	structured := f.edit(t, 0, "config.yml", strings.Replace(inherited, "port: 1\n", "port: 7\nadminPassword: "+password+"\n", 1))
	ordinary := f.edit(t, 0, "notes.txt", "one\ntwo\nthree\nfour\nfive\ntoken="+token+"\n")

	for _, value := range []string{password, token} {
		statement := `SELECT count(*) FROM loop_changes c WHERE position($1 IN c.patch::text) > 0
			OR position($1::bytea IN c.content) > 0 OR position($1 IN c::text) > 0`

		if query[int](t, f, strings.Replace(statement, "$1::bytea", "convert_to($1, 'UTF8')", 1), value) != 0 {
			t.Error("a credential is stored")
		}
	}

	if structured.Findings == nil || len(*structured.Findings) != 1 || ordinary.Findings == nil || len(*ordinary.Findings) != 1 {
		t.Fatalf("findings %+v and %+v", structured.Findings, ordinary.Findings)
	}

	f.pass(t)
	f.reach(t, ordinary.ID, generated.LoopHeld, "credential")
	f.reach(t, structured.ID, generated.LoopHeld, "credential")

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "port: 7") || strings.Contains(content, "adminPassword") {
		t.Errorf("the rest of the file did not continue: %s", content)
	}
}
