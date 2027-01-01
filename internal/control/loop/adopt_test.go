package loop_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	runner "github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/ledger"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const planted = "Tr0ub4dor-and-3"

// adopt lets Loop adopt credentials in the preview environment.
func (f *fixture) adopt(t *testing.T, mode generated.LoopMode) {
	t.Helper()

	for _, id := range f.policies {
		expect[any](t, f.root, 204, "DELETE", f.prefix+"/policies/"+id.String(), nil)
	}

	f.policies = []uuid.UUID{expect[generated.Policy](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "loop", "scopeId": f.app, "environmentId": f.preview, "settings": object{
			"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
			"loop": object{"mode": mode, "settleSeconds": 2, "credentials": "adopt"},
		},
	}).ID}
	f.touch(t)
}

// credential reports a change as an agent does that left out one credential.
func (f *fixture) credential(t *testing.T, instance int, path, operations string, key ...string) generated.LoopChange {
	t.Helper()

	reference := strings.Join(append([]string{strings.TrimSuffix(path, filepath.Ext(path))}, key...), ".")

	return f.observe(t, instance, protocol.Change{
		Path: path, Form: protocol.FormPatch, Template: true,
		Patch: json.RawMessage(`{"operations":[` + strings.ReplaceAll(operations, "REF", "${"+reference+"}") + `]}`),
		Findings: []protocol.Finding{
			{Kind: "name", Confidence: "likely", Key: key, Reference: reference, Line: 1},
		},
	})
}

func (f *fixture) observe(t *testing.T, instance int, change protocol.Change) generated.LoopChange {
	t.Helper()

	change.Digest = release.HashContent([]byte(uuid.NewString()))
	change.Baseline = release.HashContent([]byte("baseline"))
	change.Size, change.Count, change.First, change.Latest = 1, 1, time.Now(), time.Now()
	change.Origin = protocol.Origin{Kind: "unknown"}

	observed := f.observation(t, f.instances[instance], nil)
	observed.Changes = []protocol.Change{change}

	if receipt := f.report(t, observed); len(receipt.Accepted) != 1 {
		t.Fatalf("receipt %+v", receipt)
	}

	f.pass(t)

	return f.latest(t, instance, change.Path)
}

// wanted waits for the requests that the next bundle of the agent carries for an instance.
func (f *fixture) wanted(t *testing.T, instance int) []protocol.WantedSecret {
	t.Helper()

	handler := loop.NewHandler(f.control.Pool, loop.Options{})

	for range 200 {
		decisions, err := handler.ListDecisions(t.Context(), f.control.Pool, f.agent.id)

		if err != nil {
			t.Fatal(err)
		}

		if found := decisions[f.instances[instance]].Secrets; len(found) > 0 {
			return found
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("no credential is requested\n%s", f.control.Logs.String())

	return nil
}

func (f *fixture) deliver(t *testing.T, instance int, request, value string) int {
	t.Helper()

	return f.agent.send(t, protocol.PathSecrets, protocol.SecretDelivery{
		InstanceID: f.instances[instance].String(), Placement: 1, Request: request, Value: []byte(value),
	}, nil)
}

func (f *fixture) secrets(t *testing.T) []generated.Secret {
	t.Helper()

	return expect[generated.SecretPage](t, f.root, 200, get, f.prefix+"/secrets", nil).Items
}

func (f *fixture) reveal(t *testing.T, secret generated.Secret) string {
	t.Helper()

	return expect[generated.VersionRevealed](t, f.root, 200, post, fmt.Sprintf(
		"%s/secrets/%s/versions/%d/reveal", f.prefix, secret.ID, secret.LatestVersion), nil).Value
}

func (f *fixture) stages(t *testing.T) int {
	t.Helper()

	return query[int](t, f, "SELECT count(*) FROM secret_stages")
}

// conceals searches everything that is stored or logged for a value in the forms that it could take.
func (f *fixture) conceals(t *testing.T, value string) {
	t.Helper()

	rows, err := f.control.Pool.Query(t.Context(),
		"SELECT quote_ident(tablename) FROM pg_tables WHERE schemaname = current_schema() ORDER BY 1")

	if err != nil {
		t.Fatal(err)
	}

	var tables []string

	for rows.Next() {
		var name string

		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}

		tables = append(tables, name)
	}

	if len(tables) < 20 || !slices.Contains(tables, "audits") {
		t.Fatalf("tables %v", tables)
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(value))

	for _, form := range []string{value, encoded, hex.EncodeToString([]byte(value)), release.HashContent([]byte(value))} {
		for _, table := range tables {
			if query[int](t, f, "SELECT count(*) FROM "+table+" x WHERE position($1 IN x::text) > 0", form) > 0 {
				t.Errorf("%s holds a credential", table)
			}
		}

		if strings.Contains(f.control.Logs.String(), form) {
			t.Error("the log holds a credential")
		}
	}

	// The policy bundle is stored as bytes, whose text form is hexadecimal and was covered above. Responses are not.
	for _, path := range []string{
		"/loop/changes", "/loop/events", "/audit", "/drafts", "/proposals", "/revisions", "/secrets",
		"/scopes/" + f.app.String() + "/entries",
	} {
		response, err := json.Marshal(expect[any](t, f.root, 200, get, f.prefix+path, nil))

		if err != nil || strings.Contains(string(response), value) || strings.Contains(string(response), encoded) {
			t.Errorf("%s shows a credential, or fails: %v", path, err)
		}
	}
}

const mail = `{"op":"set","path":["mail"],"value":{"host":"smtp $${config.port}","password":"REF"}}`

// RC-SEN-05 and RC-SEN-06: a credential that somebody writes into a live file becomes a secret with the revision that
// refers to it, and only the agent that was asked can deliver it.
func TestLiveCredentialsBecomeSecrets(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, file(f.base, "config.yml", inherited+"note: ${config.port}\n"))
	f.build(t)
	f.adopt(t, generated.LoopDirect)

	change := f.credential(t, 0, "config.yml", mail, "mail", "password")

	f.reach(t, change.ID, generated.LoopPending, "credential_requested")

	wanted := f.wanted(t, 0)

	if len(wanted) != 1 || wanted[0].Path != "config.yml" || wanted[0].Digest != *change.Digest ||
		wanted[0].Reference != "config.mail.password" {
		t.Fatalf("wanted %+v", wanted)
	}

	request := wanted[0].Request
	holder := f.agent
	f.agent = f.enrol(t, "other")

	if status := f.deliver(t, 0, request, planted); status != 404 {
		t.Errorf("another agent: %d", status)
	}

	f.agent = holder

	for name, status := range map[string]int{
		"another instance": f.deliver(t, 1, request, planted),
		"unknown request":  f.deliver(t, 0, uuid.NewString(), planted),
		"another placement": f.agent.send(t, protocol.PathSecrets, protocol.SecretDelivery{
			InstanceID: f.instances[0].String(), Placement: 2, Request: request, Value: []byte(planted),
		}, nil),
	} {
		if status != 404 {
			t.Errorf("%s: %d", name, status)
		}
	}

	for _, value := range []string{"", "a\x00b", "\xff", strings.Repeat("a", 64<<10+1)} {
		if status := f.deliver(t, 0, request, value); status != 422 {
			t.Errorf("value of %d bytes: %d", len(value), status)
		}
	}

	if status := f.deliver(t, 0, request, planted); status != 204 {
		t.Fatalf("deliver: %d\n%s", status, f.control.Logs.String())
	}

	f.reach(t, change.ID, generated.LoopPublished, "")

	found := f.secrets(t)

	if len(found) != 1 || found[0].Name != "config.mail.password" || found[0].LatestVersion != 1 ||
		found[0].ScopeID != f.app || found[0].EnvironmentID == nil || *found[0].EnvironmentID != f.preview {
		t.Fatalf("secrets %+v", found)
	}

	if value := f.reveal(t, found[0]); value != planted {
		t.Errorf("the secret has another value")
	}

	content := f.build(t)["config.yml"]

	// What only looks like a reference stays what it was, because the file is a template from now on.
	for _, part := range []string{"password: ${config.mail.password}", "note: $${config.port}", "smtp $${config.port}"} {
		if !strings.Contains(strings.ReplaceAll(content, `"`, ""), part) {
			t.Errorf("%q is not in %s", part, content)
		}
	}

	if f.stages(t) != 0 || f.revisions(t) != 1 {
		t.Errorf("%d stages, %d revisions", f.stages(t), f.revisions(t))
	}

	created := query[int](t, f, `SELECT count(*) FROM audits WHERE action = 'secret.created'
		AND details = '{"name": "config.mail.password", "version": 1}'`)

	if created != 1 {
		t.Errorf("%d records of the new secret", created)
	}

	f.conceals(t, planted)
}

// secret publishes a file with a reference to a secret of the preview environment.
func (f *fixture) secret(t *testing.T, value string) generated.Secret {
	t.Helper()

	secret := expect[generated.Secret](t, f.root, 201, post, f.prefix+"/secrets",
		object{"scopeId": f.app, "environmentId": f.preview, "name": "database", "value": value})

	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "variable", "path": "database.secret",
		"variable": object{"secret": object{"id": secret.ID}},
	}, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "file", "path": "database.yml",
		"file": object{"text": "host: a\npassword: ${database.secret}\n", "template": true},
	})
	f.build(t)

	return secret
}

func changedSecret() protocol.Change {
	return protocol.Change{
		Path: "database.yml", Form: protocol.FormWithheld,
		Withheld: []protocol.Withholding{{Reason: "secret_changed", Key: []string{"password"}}},
	}
}

// A changed value behind a reference becomes a new version, unless somebody else uses the secret.
func TestChangedCredentialsRotateTheirSecret(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(t, "the-first-value")

	f.adopt(t, generated.LoopDirect)

	change := f.observe(t, 0, changedSecret())
	wanted := f.wanted(t, 0)

	if status := f.deliver(t, 0, wanted[0].Request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.reach(t, change.ID, generated.LoopPublished, "")

	found := f.secrets(t)

	if len(found) != 1 || found[0].ID != secret.ID || found[0].LatestVersion != 2 || f.reveal(t, found[0]) != planted {
		t.Fatalf("secrets %+v", found)
	}

	f.conceals(t, planted)

	// The same value on another instance is nothing new.
	repeated := f.observe(t, 1, changedSecret())

	if status := f.deliver(t, 1, f.wanted(t, 1)[0].Request, planted); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.reach(t, repeated.ID, generated.LoopPublished, "")

	f.publish(t, f.root, object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "variable", "path": "elsewhere",
		"variable": object{"secret": object{"id": secret.ID}},
	})

	shared := f.observe(t, 0, changedSecret())

	if status := f.deliver(t, 0, f.wanted(t, 0)[0].Request, "a-third-value"); status != 204 {
		t.Fatalf("deliver: %d", status)
	}

	f.reach(t, shared.ID, generated.LoopHeld, "secret_shared")

	if found := f.secrets(t); found[0].LatestVersion != 2 {
		t.Errorf("secrets %+v", found)
	}
}

// RC-SEN-06: a proposal shows that a secret is added, and nothing can use it before the publication.
func TestProposedCredentialsStayStaged(t *testing.T) {
	f := newFixture(t)

	f.adopt(t, generated.LoopProposal)

	change := f.credential(t, 0, "config.yml", mail, "mail", "password")

	f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted)

	proposed := f.reach(t, change.ID, generated.LoopProposed, "")
	stage := query[uuid.UUID](t, f, "SELECT secret_id FROM secret_stages WHERE draft_id IS NOT NULL")

	if found := f.secrets(t); len(found) != 0 {
		t.Errorf("a staged secret is listed: %+v", found)
	}

	refuse(t, f.root, "not_found", get, f.prefix+"/secrets/"+stage.String()+"/versions", nil)

	draft := f.draft(t, f.root)

	refuse(t, f.root, "secret_unavailable", put, draft+"/changes", object{
		"scopeId": f.app, "environmentId": f.preview, "kind": "variable", "path": "stolen",
		"variable": object{"secret": object{"id": stage}},
	})

	expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposed.ProposalID.String()+"/reject",
		object{"comment": "No"})
	f.reach(t, change.ID, generated.LoopRejected, "")

	if f.stages(t) != 0 || query[int](t, f, "SELECT count(*) FROM secret_versions") != 0 {
		t.Error("a rejected credential is still stored")
	}

	again := f.credential(t, 0, "config.yml", mail, "mail", "password")

	f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted)

	proposed = f.reach(t, again.ID, generated.LoopProposed, "")

	expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposed.ProposalID.String()+"/publish", nil)
	f.reach(t, again.ID, generated.LoopPublished, "")

	if found := f.secrets(t); len(found) != 1 || f.reveal(t, found[0]) != planted {
		t.Errorf("secrets %+v", found)
	}

	f.conceals(t, planted)
}

// Newer content erases what was staged for the content before.
func TestReplacedCredentialsAreErased(t *testing.T) {
	f := newFixture(t)

	f.adopt(t, generated.LoopProposal)

	first := f.credential(t, 0, "config.yml", mail, "mail", "password")
	stale := f.wanted(t, 0)[0].Request

	f.deliver(t, 0, stale, planted)
	f.reach(t, first.ID, generated.LoopProposed, "")
	f.credential(t, 0, "config.yml", mail, "mail", "password")

	if status := f.deliver(t, 0, stale, planted); status != 404 {
		t.Errorf("an answer to an old request: %d", status)
	}

	if query[int](t, f, "SELECT count(*) FROM secret_stages WHERE ciphertext IS NOT NULL") != 0 {
		t.Error("the replaced credential is still stored")
	}
}

func TestInstancesWithOtherCredentialsConflict(t *testing.T) {
	f := newFixture(t)

	f.adopt(t, generated.LoopDirect)

	first := f.credential(t, 0, "config.yml", mail, "mail", "password")
	second := f.credential(t, 1, "config.yml", mail, "mail", "password")

	f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted)
	f.deliver(t, 1, f.wanted(t, 1)[0].Request, "another-value-9")

	for _, change := range []generated.LoopChange{first, second} {
		f.reach(t, change.ID, generated.LoopConflict, "instances_diverge")

		found := query[[]string](t, f, "SELECT conflicts FROM loop_changes WHERE id = $1", change.ID)

		if !slices.Equal(found, []string{"mail.password"}) {
			t.Errorf("conflicts %+v", found)
		}
	}

	f.conceals(t, planted)
}

// RC-SEN-05: a variable that happens to have the name is never taken over.
func TestTakenNamesGetASuffix(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, object{
		"scopeId": f.base, "kind": "variable", "path": "config.mail.password", "variable": object{"literal": "other"},
		"credentials": object{"all": "allow"},
	})
	f.adopt(t, generated.LoopDirect)

	change := f.credential(t, 0, "config.yml", mail, "mail", "password")

	f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted)
	f.reach(t, change.ID, generated.LoopPublished, "")

	found := f.secrets(t)

	if len(found) != 1 || !strings.HasPrefix(found[0].Name, "config.mail.password-") ||
		len(found[0].Name) != len("config.mail.password-")+8 {
		t.Fatalf("secrets %+v", found)
	}

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "${"+found[0].Name+"}") {
		t.Errorf("file %s", content)
	}
}

// A dedicated file becomes a single reference.
func TestDedicatedFilesBecomeOneReference(t *testing.T) {
	f := newFixture(t)

	placeholder := file(f.app, "keys/server.key", "placeholder\n")
	placeholder["credentials"] = object{"all": "allow"}

	f.publish(t, f.root, placeholder)
	f.build(t)
	f.adopt(t, generated.LoopDirect)

	change := f.observe(t, 0, protocol.Change{
		Path: "keys/server.key", Form: protocol.FormWithheld,
		Findings: []protocol.Finding{{Kind: "file", Confidence: "likely", Line: 1}},
		Withheld: []protocol.Withholding{{Reason: "credential"}},
	})
	wanted := f.wanted(t, 0)

	if len(wanted) != 1 || wanted[0].Reference != "" {
		t.Fatalf("wanted %+v", wanted)
	}

	f.deliver(t, 0, wanted[0].Request, planted+"\n")
	f.reach(t, change.ID, generated.LoopPublished, "")

	if content := f.build(t)["keys/server.key"]; content != "${keys.server}" {
		t.Errorf("file %q", content)
	}

	f.conceals(t, planted)
}

// A value whose meaning depends on its quotation marks is not moved, and the rest of the file continues.
func TestUnsafeCredentialsStayWithheld(t *testing.T) {
	f := newFixture(t)

	f.adopt(t, generated.LoopDirect)

	change := f.credential(t, 0, "config.yml", mail+`,{"op":"set","path":["port"],"value":7}`, "mail", "password")

	f.deliver(t, 0, f.wanted(t, 0)[0].Request, `Tr0ub4\x64or`)

	f.reach(t, change.ID, generated.LoopHeld, "")
	f.settled(t)

	found := f.reach(t, change.ID, generated.LoopHeld, "credential_unsupported")

	if strings.Contains(*found.Message, "Tr0ub4") || len(f.secrets(t)) != 0 {
		t.Errorf("change %+v", found)
	}

	if content := f.build(t)["config.yml"]; !strings.Contains(content, "port: 7") || strings.Contains(content, "password") {
		t.Errorf("file %s", content)
	}
}

// A staged value moves to a new master key like every other one, and can still be published afterwards.
func TestStagedCredentialsFollowTheMasterKey(t *testing.T) {
	first, second := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	f := newFixture(t, func(configured *settings.Settings) {
		configured.Masters = func() ([][]byte, error) { return [][]byte{first, second}, nil }
	})
	signer, err := ledger.NewSigner(second)

	if err != nil {
		t.Fatal(err)
	}

	f.adopt(t, generated.LoopProposal)

	change := f.credential(t, 0, "config.yml", mail, "mail", "password")

	f.deliver(t, 0, f.wanted(t, 0)[0].Request, planted)

	proposed := f.reach(t, change.ID, generated.LoopProposed, "")
	id := signer.Key().ID

	if query[int](t, f, "SELECT count(*) FROM secret_stages WHERE key_id <> $1", id) != 1 {
		t.Fatal("the credential is not encrypted with the first key")
	}

	expect[any](t, f.root, 200, post, "/master-keys/"+id+"/activation", object{"reason": "test"})

	// The server looks for work only now and then, so another one does it here.
	logger := slog.New(slog.DiscardHandler)
	ring, err := keyring.New(f.control.Pool, func() ([][]byte, error) { return [][]byte{first, second}, nil }, logger)

	if err != nil {
		t.Fatal(err)
	}

	ring.Adopt(secrets.RecordRetirement, secrets.NewVault(ring).Holding(f.control.Pool, secrets.Stages, logger))

	if err := ring.Renew(t.Context()); err != nil {
		t.Fatal(err)
	}

	if query[int](t, f, "SELECT count(*) FROM secret_stages WHERE key_id = $1", id) != 1 {
		t.Fatal("the staged credential keeps the old key")
	}

	expect[any](t, f.root, 200, post, f.prefix+"/proposals/"+proposed.ProposalID.String()+"/publish", nil)

	if found := f.secrets(t); len(found) != 1 || f.reveal(t, found[0]) != planted {
		t.Errorf("secrets %+v", found)
	}
}

// A real agent finds a password that somebody wrote into a live file, delivers it when it is asked, and the reference
// reaches published configuration.
func TestAgentDeliversLiveCredentials(t *testing.T) {
	f := newFixture(t)
	app := f.scope(t, f.group, "application", "real")

	f.app = app

	f.publish(t, f.root,
		object{"scopeId": app, "kind": "workload", "path": "workload", "workload": object{}},
		file(app, "settings.yml", "motd: hello\nport: 1\n"),
	)
	f.adopt(t, generated.LoopDirect)

	token := expect[generated.EnrolmentCreated](t, f.root, 201, post, f.prefix+"/enrolments", object{}).Token
	directory := t.TempDir()

	var output controltest.Journal

	process, err := runner.New(runner.Settings{
		Address: f.control.URL, Token: token, Directory: directory, Name: "real", Labels: map[string]string{"node": "real"},
		Providers: []runner.Provider{runner.Files{}}, Substitute: resolve.Substitute, Grace: time.Second,
		Logger: slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})

	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- process.Run(ctx) }()

	t.Cleanup(func() {
		cancel()

		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("agent: %v", err)
		}
	})

	expect[any](t, f.root, 200, put, f.prefix+"/applications/"+app.String()+"/targets/"+f.preview.String(),
		object{"replicas": 1, "provider": "files", "labels": object{"node": "real"}})

	created := expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": app, "environmentId": f.preview})

	expect[any](t, f.root, 201, post, f.prefix+"/deployments", object{"releaseId": created.ID})

	await := func(what string, condition func() bool) {
		t.Helper()

		for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if condition() {
				return
			}
		}

		t.Fatalf("%s did not happen\nagent:\n%s\nserver:\n%s", what, output.String(), f.control.Logs.String())
	}

	await("the deployment", func() bool {
		return query[int](t, f, "SELECT count(*) FROM deployments WHERE state = 'succeeded'") == 1
	})

	instance := query[uuid.UUID](t, f, "SELECT id FROM instances WHERE application_id = $1", app)
	live := filepath.Join(directory, "instances", instance.String(), "files", "settings.yml")
	edited := "motd: hello\nport: 1\ndatabase:\n  host: db\n  password: " + planted + "\n"

	if err := os.WriteFile(live, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	await("the publication", func() bool { return f.revisions(t) == 1 })

	found := f.secrets(t)

	if len(found) != 1 || found[0].Name != "settings.database.password" || f.reveal(t, found[0]) != planted {
		t.Fatalf("secrets %+v", found)
	}

	if content := f.build(t)["settings.yml"]; !strings.Contains(content, "${settings.database.password}") ||
		!strings.Contains(content, "host: db") {
		t.Errorf("file %s", content)
	}

	entry := f.entry(t, "settings.yml", &f.preview)

	if !strings.HasPrefix(entry, `{"operations":`) || strings.Contains(entry, "motd") {
		t.Errorf("the environment does not inherit the rest of the file: %s", entry)
	}

	if strings.Contains(output.String(), planted) {
		t.Error("the agent logged the credential")
	}

	f.conceals(t, planted)
}
