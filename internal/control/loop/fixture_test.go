package loop_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	semantic "github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	get  = http.MethodGet
	post = http.MethodPost
	put  = http.MethodPut

	testPollInterval = 50 * time.Millisecond
)

func pollLoop(configured *settings.Settings) {
	configured.LoopPollInterval = testPollInterval
}

type object = map[string]any

// person is a member with a session.
type person struct {
	*controltest.Caller

	id uuid.UUID
}

// fixture is an application beneath a group with one agent that holds two of its instances.
type fixture struct {
	control *controltest.Control
	root    *person
	prefix  string
	space   uuid.UUID

	base, group, app    uuid.UUID
	preview, production uuid.UUID

	agent     *agent
	instances []uuid.UUID
	release   uuid.UUID

	policies []uuid.UUID
}

// policy is a loop policy for the whole application. Without an instance it covers all of them.
type policy struct {
	pattern  string
	instance uuid.UUID
	settings generated.LoopSettings

	// preview limits the policy to the preview environment.
	preview bool
}

const inherited = "motd: hi\nport: 1\nlimits:\n  cpu: 1\n  memory: 2\nservers:\n  - id: a\n    port: 1\n  - id: b\n    port: 2\n"

func newFixture(t *testing.T, options ...func(*settings.Settings)) *fixture {
	t.Helper()

	control := controltest.Start(t, append([]func(*settings.Settings){pollLoop}, options...)...)
	f := &fixture{control: control, root: &person{Caller: control.Setup(t)}}
	f.root.id = expect[generated.Principal](t, f.root, 200, get, "/me", nil).ID

	workspace, prefix := controltest.Tenant(t, f.root.Caller, "main")
	f.space, f.prefix, f.base = workspace.ID, prefix, workspace.RootScopeID
	f.group = f.scope(t, f.base, "group", "games")
	f.app = f.scope(t, f.group, "application", "app")
	f.preview = f.environment(t, "preview")
	f.production = f.environment(t, "production")

	f.publish(t, f.root,
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{"image": "app:1"}},
		file(f.base, "config.yml", inherited), file(f.base, "notes.txt", "one\ntwo\nthree\nfour\nfive\n"),
	)

	f.agent = f.enrol(t, "one")
	f.build(t)

	for ordinal := range 2 {
		f.instances = append(f.instances, f.instance(t, f.agent, f.app, ordinal))
	}

	return f
}

func (f *fixture) scope(t *testing.T, parent uuid.UUID, kind, slug string) uuid.UUID {
	t.Helper()

	return expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}).ID
}

func (f *fixture) environment(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	return expect[generated.Environment](t, f.root, 201, post, f.prefix+"/environments", object{"slug": slug, "name": slug}).ID
}

func (f *fixture) member(t *testing.T, name, role string, scope uuid.UUID, environment *uuid.UUID) *person {
	t.Helper()

	email := name + "@example.com"
	created := expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})
	grant := object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope}

	if environment != nil {
		grant["environmentId"] = *environment
	}

	expect[any](t, f.root, 201, post, f.prefix+"/grants", grant)

	return &person{Caller: f.control.Enter(t, email), id: created.UserID}
}

// policy replaces every loop policy of the application.
func (f *fixture) policy(t *testing.T, mode generated.LoopMode, change ...func(*policy)) {
	t.Helper()

	for _, id := range f.policies {
		expect[any](t, f.root, 204, http.MethodDelete, f.prefix+"/policies/"+id.String(), nil)
	}

	f.policies = nil
	f.except(t, mode, change...)
}

func (f *fixture) except(t *testing.T, mode generated.LoopMode, change ...func(*policy)) {
	t.Helper()

	added := policy{settings: generated.LoopSettings{Mode: &mode, SettleSeconds: new(2)}}

	for _, edit := range change {
		edit(&added)
	}

	body := object{"kind": "loop", "scopeId": f.app, "settings": object{
		"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false, "loop": added.settings,
	}}

	if added.pattern != "" {
		body["path"] = added.pattern
	}

	if added.instance != uuid.Nil {
		body["instanceId"] = added.instance
	}

	if added.preview {
		body["environmentId"] = f.preview
	}

	f.policies = append(f.policies, expect[generated.Policy](t, f.root, 201, post, f.prefix+"/policies", body).ID)
	f.touch(t)
}

// pass lets the time go by for which a file must stay the same.
func (f *fixture) pass(t *testing.T) {
	t.Helper()

	f.execute(t, "UPDATE loop_changes SET received_at = received_at - interval '1 minute' WHERE current")
	f.touch(t)
}

func (f *fixture) touch(t *testing.T) {
	t.Helper()

	f.execute(t, "UPDATE loop_targets SET due_at = now(), touched = touched + 1, attempts = 0")
}

func (f *fixture) execute(t *testing.T, statement string, arguments ...any) {
	t.Helper()

	if _, err := f.control.Pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

func query[Item any](t *testing.T, f *fixture, statement string, arguments ...any) Item {
	t.Helper()

	var item Item

	if err := f.control.Pool.QueryRow(t.Context(), statement, arguments...).Scan(&item); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}

	return item
}

func file(scope uuid.UUID, path, text string) object {
	return object{"scopeId": scope, "kind": "file", "path": path, "file": object{"text": text}}
}

func operations(scope uuid.UUID, environment *uuid.UUID, path, operations string) object {
	change := object{
		"scopeId": scope, "kind": "patch", "path": path, "patch": json.RawMessage(`{"operations":[` + operations + `]}`),
	}

	if environment != nil {
		change["environmentId"] = *environment
	}

	return change
}

func (f *fixture) draft(t *testing.T, author *person, changes ...object) string {
	t.Helper()

	draft := expect[generated.Draft](t, author, 201, post, f.prefix+"/drafts", object{"title": "Draft"})
	path := f.prefix + "/drafts/" + draft.ID.String()

	for _, change := range changes {
		expect[any](t, author, 200, put, path+"/changes", change)
	}

	return path
}

func (f *fixture) publish(t *testing.T, author *person, changes ...object) {
	t.Helper()

	expect[any](t, author, 201, post, f.draft(t, author, changes...)+"/publish", object{})
}

// build makes a release of the latest revision, which later observations are compared with.
func (f *fixture) build(t *testing.T) map[string]string {
	t.Helper()

	f.release = expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": f.app, "environmentId": f.preview}).ID

	return f.files(t)
}

// files returns the text of the latest release.
func (f *fixture) files(t *testing.T) map[string]string {
	t.Helper()

	var encoded []byte

	statement := "SELECT manifest FROM releases WHERE id = $1"

	if err := f.control.Pool.QueryRow(t.Context(), statement, f.release).Scan(&encoded); err != nil {
		t.Fatal(err)
	}

	var manifest release.Manifest

	if err := json.Unmarshal(encoded, &manifest); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{}

	for _, item := range manifest.Files {
		if item.Asset {
			continue
		}

		files[item.Path] = string(query[[]byte](t, f, "SELECT content FROM blobs WHERE digest = $1", item.Digest))
	}

	return files
}

func (f *fixture) enrol(t *testing.T, name string) *agent {
	t.Helper()

	created := expect[generated.EnrolmentCreated](t, f.root, 201, post, f.prefix+"/enrolments", object{"name": name})
	value, digest := credential.Generate(credential.PrefixAgent)
	caller := &agent{url: f.control.URL, header: http.Header{protocol.HeaderVersion: {strconv.Itoa(protocol.Version)}}}
	enrolment := protocol.Enrolment{Token: created.Token, Credential: hex.EncodeToString(digest)}

	var identity protocol.Identity

	if status := caller.send(t, protocol.PathEnrol, enrolment, &identity); status != 201 {
		t.Fatalf("enrol: %d", status)
	}

	caller.id = uuid.MustParse(identity.AgentID)
	caller.header.Set("Authorization", "Bearer "+value)

	return caller
}

func (f *fixture) instance(t *testing.T, holder *agent, application uuid.UUID, ordinal int) uuid.UUID {
	t.Helper()

	id := uuid.New()

	f.execute(t, `INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
		VALUES (gen_random_uuid(), $1, $2, $3, 2, 'docker')
		ON CONFLICT DO NOTHING`, f.space, application, f.preview)
	f.execute(t, `INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider, agent_id,
		placement) VALUES ($1, $2, $3, $4, $5, $6, 'docker', $7, 1)`,
		id, f.space, application, f.preview, ordinal, fmt.Sprintf("app-%d", ordinal), holder.id)

	return id
}

// agent calls the agent API of the running control plane.
type agent struct {
	id     uuid.UUID
	url    string
	header http.Header
}

func (agent *agent) send(t *testing.T, path string, body any, result any) int {
	t.Helper()

	content, err := json.Marshal(body)

	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(t.Context(), post, agent.url+path, bytes.NewReader(content))

	if err != nil {
		t.Fatal(err)
	}

	request.Header = agent.header.Clone()
	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = response.Body.Close() }()

	if result != nil && response.StatusCode < 300 {
		if err := json.NewDecoder(response.Body).Decode(result); err != nil {
			t.Fatal(err)
		}
	}

	return response.StatusCode
}

// observation is what an agent would report about an instance whose files were edited.
func (f *fixture) observation(t *testing.T, instance uuid.UUID, edits map[string]string) protocol.Observation {
	t.Helper()

	files := f.files(t)
	observed := protocol.Observation{
		InstanceID: instance.String(), ReleaseID: f.release.String(), Placement: 1, Managed: 10, At: time.Now(),
	}

	for _, path := range slices.Sorted(func(yield func(string) bool) {
		for path := range edits {
			if !yield(path) {
				return
			}
		}
	}) {
		change := protocol.Change{
			Path: path, Digest: release.HashContent([]byte(edits[path])), Baseline: release.HashContent([]byte(files[path])),
			Size: int64(len(edits[path])), Form: protocol.FormContent, Content: []byte(edits[path]), First: time.Now(),
			Latest: time.Now(), Count: 1, Origin: protocol.Origin{Kind: "unknown"},
		}

		if format, err := semantic.DetectFormat(path); err == nil {
			difference, err := semantic.DerivePatch(format, []byte(files[path]), []byte(edits[path]))

			if err == nil {
				change.Form, change.Content = protocol.FormPatch, nil
				change.Patch, _ = json.Marshal(difference)
			}
		}

		observed.Changes = append(observed.Changes, change)
	}

	return observed
}

func (f *fixture) report(t *testing.T, observations ...protocol.Observation) protocol.ObservationReceipt {
	t.Helper()

	var receipt protocol.ObservationReceipt

	batch := protocol.ObservationBatch{PolicyVersion: 1, Observations: observations}

	if status := f.agent.send(t, protocol.PathObservations, batch, &receipt); status != 200 {
		t.Fatalf("report: %d", status)
	}

	return receipt
}

// edit reports that one instance has new content at a path and returns the change.
func (f *fixture) edit(t *testing.T, instance int, path, content string) generated.LoopChange {
	t.Helper()

	observed := f.observation(t, f.instances[instance], map[string]string{path: content})

	if receipt := f.report(t, observed); len(receipt.Accepted) != 1 {
		t.Fatalf("receipt %+v", receipt)
	}

	f.pass(t)

	return f.latest(t, instance, path)
}

func (f *fixture) latest(t *testing.T, instance int, path string) generated.LoopChange {
	t.Helper()

	page := expect[generated.LoopChangePage](t, f.root, 200, get, fmt.Sprintf(
		"%s/loop/changes?instanceId=%s&path=%s", f.prefix, f.instances[instance], path), nil)

	if len(page.Items) == 0 {
		t.Fatalf("no change of %s", path)
	}

	return page.Items[0]
}

func (f *fixture) change(t *testing.T, id uuid.UUID) generated.LoopChange {
	t.Helper()

	return expect[generated.LoopChange](t, f.root, 200, get, f.prefix+"/loop/changes/"+id.String(), nil)
}

// reach waits until a change has a state, and a reason if one is given.
func (f *fixture) reach(t *testing.T, id uuid.UUID, state generated.LoopState, reason string) generated.LoopChange {
	t.Helper()

	var found generated.LoopChange

	for range 200 {
		found = f.change(t, id)

		if found.State == state && (reason == "" || found.Reason != nil && *found.Reason == reason) {
			return found
		}

		time.Sleep(50 * time.Millisecond)
	}

	shown, _ := json.Marshal(found)
	t.Fatalf("change is not %s %s: %s\n%s", state, reason, shown, f.control.Logs.String())

	return found
}

// settled waits until nothing is due, so that a test can say what did not happen.
func (f *fixture) settled(t *testing.T) {
	t.Helper()

	for range 200 {
		if query[int](t, f, "SELECT count(*) FROM loop_targets WHERE due_at <= now() OR claim_id IS NOT NULL") == 0 {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatal("the targets do not come to rest")
}

func (f *fixture) decide(t *testing.T, caller *person, action string, changes ...uuid.UUID) []generated.LoopVerdict {
	t.Helper()

	return expect[generated.LoopDecisionResult](t, caller, 200, post, f.prefix+"/loop/decisions",
		object{"action": action, "changeIds": changes, "reason": "Because"}).Items
}

// entry returns the operations that the application itself has for a path, or an empty text without an entry.
func (f *fixture) entry(t *testing.T, path string, environment *uuid.UUID) string {
	t.Helper()

	return query[string](t, f, `SELECT coalesce((
		SELECT CASE WHEN x.deleted THEN '' WHEN x.kind = 'patch' THEN x.patch::text ELSE x.kind END
		FROM entries e JOIN entry_versions x ON x.entry_id = e.id
		WHERE e.scope_id = $1 AND e.path = $2 AND e.environment_id IS NOT DISTINCT FROM $3
		ORDER BY x.revision DESC LIMIT 1), '')`, f.app, path, environment)
}

func (f *fixture) revisions(t *testing.T) int {
	t.Helper()

	return query[int](t, f, "SELECT count(*) FROM revisions WHERE origin = 'loop'")
}

func expect[Result any](t *testing.T, caller *person, status int, method, path string, body any) Result {
	t.Helper()

	return controltest.Expect[Result](t, caller.Caller, status, method, path, body)
}

func refuse(t *testing.T, caller *person, code, method, path string, body any) {
	t.Helper()

	controltest.Refuse(t, caller.Caller, code, method, path, body)
}

func replace(content string, pairs ...string) string {
	return strings.NewReplacer(pairs...).Replace(content)
}

// store uploads content as a version of an asset.
func (f *fixture) store(t *testing.T, scope uuid.UUID, name, content string) generated.AssetVersion {
	t.Helper()

	upload := expect[generated.Upload](t, f.root, 201, post, f.prefix+"/uploads", object{
		"scopeId": scope, "name": name, "digest": digest(content), "size": len(content),
	})
	address := f.prefix + "/uploads/" + upload.ID.String()
	request, err := http.NewRequestWithContext(
		t.Context(), put, f.control.URL+"/api/v1"+address+"/content?offset=0", strings.NewReader(content),
	)

	if err != nil {
		t.Fatal(err)
	}

	f.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	_ = response.Body.Close()

	return expect[generated.AssetVersion](t, f.root, 201, post, address+"/complete", nil)
}

// manage publishes a binary at a path. The first one becomes part of the release that instances run.
func (f *fixture) manage(t *testing.T, path, content string) {
	t.Helper()

	stored := f.store(t, f.app, "tool.jar", content)
	first := f.files(t)[path] == "" && query[int](t, f, "SELECT count(*) FROM asset_versions") == 1

	f.publish(t, f.root, object{
		"scopeId": f.app, "kind": "asset", "path": path,
		"asset": object{"id": stored.AssetID, "version": stored.Version},
	})

	if first {
		f.release = expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
			object{"applicationId": f.app, "environmentId": f.preview}).ID
	}
}
