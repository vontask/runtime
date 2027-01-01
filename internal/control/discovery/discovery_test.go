package discovery_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/secrets"
	rules "github.com/vontask/runtime/internal/discovery"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
	"github.com/vontask/runtime/internal/sensitive"
)

const (
	get  = http.MethodGet
	post = http.MethodPost
	put  = http.MethodPut
)

type object = map[string]any

// fixture is a workspace whose group holds the applications left and right, with one agent.
type fixture struct {
	control     *controltest.Control
	root        *controltest.Caller
	handler     *discovery.Handler
	prefix      string
	base        uuid.UUID
	workspace   uuid.UUID
	group       uuid.UUID
	left, right uuid.UUID
	live, trial uuid.UUID
	agent       uuid.UUID
	token       string
	clock       time.Time
}

// unit is an instance and the release that its inventories name.
type unit struct {
	id      uuid.UUID
	release uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	f := &fixture{
		control: control, root: root, prefix: prefix, base: workspace.RootScopeID, workspace: workspace.ID,
		clock: time.Now().Add(-time.Hour).UTC().Truncate(time.Second),
		handler: discovery.NewHandler(control.Pool, discovery.Options{
			Drafts: configuration.NewHandler(control.Pool, nil, nil, nil), Logger: slog.New(slog.DiscardHandler),
		}),
	}

	f.group = f.scope(t, f.base, "group", "fleet")
	f.left = f.scope(t, f.group, "application", "left")
	f.right = f.scope(t, f.group, "application", "right")
	f.live = f.stage(t, "live")
	f.trial = f.stage(t, "trial")

	// A release needs a published revision.
	draft := controltest.Expect[generated.Draft](t, root, 201, post, prefix+"/drafts", object{"title": "First"})
	path := prefix + "/drafts/" + draft.ID.String()

	controltest.Expect[any](t, root, 200, put, path+"/changes", object{
		"scopeId": f.group, "kind": "file", "path": "owned.txt", "file": object{"text": "owned"},
	})
	controltest.Expect[any](t, root, 201, post, path+"/publish", object{})

	enrolment := controltest.Expect[generated.EnrolmentCreated](
		t, root, 201, post, prefix+"/enrolments", object{"name": "machine"},
	)
	value, digest := credential.Generate(credential.PrefixAgent)
	f.token = value

	status, content := f.transmit(t, protocol.PathEnrol, protocol.Enrolment{
		Token: enrolment.Token, Credential: hex.EncodeToString(digest),
	})

	if status != 201 {
		t.Fatalf("enrol: %d %s", status, content)
	}

	f.agent = controltest.Expect[generated.AgentPage](t, root, 200, get, prefix+"/agents", nil).Items[0].ID

	return f
}

func (f *fixture) scope(t *testing.T, parent uuid.UUID, kind string, slug string) uuid.UUID {
	t.Helper()

	body := object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}

	return controltest.Expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes", body).ID
}

func (f *fixture) stage(t *testing.T, slug string) uuid.UUID {
	t.Helper()

	return controltest.Expect[generated.Environment](
		t, f.root, 201, post, f.prefix+"/environments", object{"slug": slug, "name": slug},
	).ID
}

func (f *fixture) member(t *testing.T, name string, role string, scope uuid.UUID) *controltest.Caller {
	t.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope})

	return f.control.Enter(t, email)
}

func (f *fixture) execute(t *testing.T, statement string, arguments ...any) {
	t.Helper()

	if _, err := f.control.Pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) count(t *testing.T, statement string, arguments ...any) int {
	t.Helper()

	var count int

	if err := f.control.Pool.QueryRow(t.Context(), statement, arguments...).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func (f *fixture) build(t *testing.T, application uuid.UUID, environment uuid.UUID) generated.Release {
	t.Helper()

	return controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": application, "environmentId": environment})
}

// place adds a replica and puts it on the agent without a deployment, which has no part in discovery.
func (f *fixture) place(t *testing.T, application uuid.UUID, environment uuid.UUID) unit {
	t.Helper()

	const claim = `UPDATE instances SET agent_id = $3, placement = 1 WHERE id = (
			SELECT id FROM instances WHERE application_id = $1 AND environment_id = $2 AND agent_id IS NULL LIMIT 1
		) RETURNING id`

	target := f.prefix + "/applications/" + application.String() + "/targets/" + environment.String()
	placed := f.count(t, "SELECT count(*) FROM instances WHERE application_id = $1 AND environment_id = $2",
		application, environment)

	controltest.Expect[any](t, f.root, 200, put, target, object{"replicas": placed + 1, "provider": "docker"})

	added := unit{release: f.build(t, application, environment).ID}

	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		err := f.control.Pool.QueryRow(t.Context(), claim, application, environment, f.agent).Scan(&added.id)

		if err == nil {
			return added
		}

		if !errors.Is(err, pgx.ErrNoRows) || time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
}

func (f *fixture) transmit(t *testing.T, path string, body any) (int, []byte) {
	t.Helper()

	encoded, err := json.Marshal(body)

	if err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequestWithContext(t.Context(), post, f.control.URL+path, bytes.NewReader(encoded))

	if err != nil {
		t.Fatal(err)
	}

	request.Header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))
	request.Header.Set("Content-Type", "application/json")

	if path != protocol.PathEnrol {
		request.Header.Set("Authorization", "Bearer "+f.token)
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return response.StatusCode, content
}

// inventory describes a complete search, one minute after the previous one.
func (f *fixture) inventory(placed unit, candidates ...protocol.Candidate) protocol.Inventory {
	f.clock = f.clock.Add(time.Minute)

	return protocol.Inventory{
		InstanceID: placed.id.String(), Placement: 1, ReleaseID: placed.release.String(), At: f.clock, Complete: true,
		Candidates: candidates,
	}
}

func (f *fixture) send(t *testing.T, inventory protocol.Inventory) {
	t.Helper()

	if status, content := f.transmit(t, protocol.PathInventories, inventory); status >= 300 {
		t.Fatalf("inventory: %d %s", status, content)
	}
}

func (f *fixture) refuse(t *testing.T, code string, inventory protocol.Inventory) {
	t.Helper()

	status, content := f.transmit(t, protocol.PathInventories, inventory)

	if status < 400 || !strings.Contains(string(content), `"`+code+`"`) {
		t.Errorf("expected %s: %d %s", code, status, content)
	}
}

func (f *fixture) files(t *testing.T, caller *controltest.Caller, query string) map[string]generated.DiscoveredFile {
	t.Helper()

	page := controltest.Expect[generated.DiscoveredFilePage](
		t, caller, 200, get, f.prefix+"/discovery/files?"+query, nil,
	)
	found := map[string]generated.DiscoveredFile{}

	for _, item := range page.Items {
		found[item.Path] = item
	}

	return found
}

func (f *fixture) of(t *testing.T, placed unit) map[string]generated.DiscoveredFile {
	t.Helper()

	return f.files(t, f.root, "instanceId="+placed.id.String())
}

func (f *fixture) content(id uuid.UUID) string {
	return f.prefix + "/discovery/files/" + id.String() + "/content"
}

func (f *fixture) take(t *testing.T, caller *controltest.Caller, body object) generated.FileImportResult {
	t.Helper()

	return controltest.Expect[generated.FileImportResult](
		t, caller, 201, post, f.prefix+"/discovery/imports", body,
	)
}

// deny imports files that are all refused, and returns the code and outcome of the first one.
func (f *fixture) deny(t *testing.T, caller *controltest.Caller, body object) (string, generated.FileOutcome) {
	t.Helper()

	failure := controltest.Refuse(t, caller, "nothing_imported", post, f.prefix+"/discovery/imports", body)
	encoded, _ := json.Marshal(failure.Details)

	var details struct{ Items []generated.FileOutcome }

	if err := json.Unmarshal(encoded, &details); err != nil || len(details.Items) == 0 || details.Items[0].Code == nil {
		t.Fatalf("details: %s %v", encoded, err)
	}

	return *details.Items[0].Code, details.Items[0]
}

// reject imports one file that must be refused with the code.
func (f *fixture) reject(t *testing.T, code string, id uuid.UUID) {
	t.Helper()

	if found, _ := f.deny(t, f.root, object{"fileIds": []uuid.UUID{id}, "template": false}); found != code {
		t.Errorf("%s instead of %s", found, code)
	}
}

func text(path string, content string) protocol.Candidate {
	return protocol.Candidate{
		Path: path, Digest: release.HashContent([]byte(content)), Size: int64(len(content)),
		Modified: time.Now().UTC(), Content: []byte(content),
	}
}

func bare(path string, reason rules.Reason, digest string) protocol.Candidate {
	return protocol.Candidate{
		Path: path, Digest: digest, Size: 9, Modified: time.Now().UTC(), Withheld: string(reason),
	}
}

// masked prepares a file as an agent does.
func masked(t *testing.T, path string, content string) protocol.Candidate {
	t.Helper()

	template, findings, possible := sensitive.NewDetector(nil).Inspect(path, []byte(content)).Mask([]byte(content))

	if !possible || len(findings) == 0 {
		t.Fatalf("%s was not masked: %+v", path, findings)
	}

	return protocol.Candidate{
		Path: path, Digest: strings.Repeat("e", 64), Size: int64(len(content)), Modified: time.Now().UTC(),
		Content: template, Findings: findings,
	}
}

func TestInventoriesFollowTheFiles(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.send(t, f.inventory(placed, text("a.txt", "one"), text("b.txt", "two"), bare("c.bin", rules.Binary, "")))

	found := f.of(t, placed)

	if len(found) != 3 || !found["a.txt"].Content || found["c.bin"].Content || *found["c.bin"].Withheld != "binary" {
		t.Fatalf("%+v", found)
	}

	first := found["a.txt"]
	partial := f.inventory(placed, text("a.txt", "changed"))
	partial.Complete, partial.Limit = false, rules.LimitTime

	f.send(t, partial)

	found = f.of(t, placed)

	if len(found) != 3 || found["b.txt"].State != generated.DiscoveredCandidate || found["a.txt"].ID != first.ID {
		t.Fatalf("a partial search removed files: %+v", found)
	}

	read := controltest.Expect[generated.DiscoveredContent](t, f.root, 200, get, f.content(first.ID), nil)

	if read.Content != "changed" || len(read.Findings) != 0 {
		t.Fatalf("%+v", read)
	}

	listed := controltest.Expect[generated.DiscoveryInventoryPage](
		t, f.root, 200, get, f.prefix+"/discovery/inventories", nil,
	).Items

	if len(listed) != 1 || listed[0].Complete || listed[0].Limit == nil || *listed[0].Limit != "time" ||
		len(listed[0].Folders) != 1 {
		t.Fatalf("%+v", listed)
	}

	late := f.inventory(placed)
	late.At = late.At.Add(-30 * time.Minute)

	f.send(t, late)

	if found = f.of(t, placed); found["a.txt"].State != generated.DiscoveredCandidate {
		t.Fatal("an older search won")
	}

	f.send(t, f.inventory(placed, text("a.txt", "changed")))

	found = f.of(t, placed)

	if found["b.txt"].State != generated.DiscoveredGone || found["b.txt"].Content {
		t.Fatalf("%+v", found["b.txt"])
	}

	f.reject(t, "file_gone", found["b.txt"].ID)

	f.send(t, f.inventory(placed, text("a.txt", "changed"), text("b.txt", "two")))

	if found = f.of(t, placed); found["b.txt"].State != generated.DiscoveredCandidate || !found["b.txt"].Content {
		t.Fatalf("%+v", found["b.txt"])
	}
}

func TestInventoriesAreChecked(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)
	other := f.place(t, f.right, f.live)
	change := func(edit func(*protocol.Inventory)) protocol.Inventory {
		inventory := f.inventory(placed, text("a.txt", "one"))

		edit(&inventory)

		return inventory
	}

	f.refuse(t, "placement_superseded", change(func(sent *protocol.Inventory) { sent.Placement = 2 }))
	f.refuse(t, "not_found", change(func(sent *protocol.Inventory) { sent.ReleaseID = other.release.String() }))
	f.refuse(t, "not_found", change(func(sent *protocol.Inventory) { sent.InstanceID = uuid.NewString() }))
	f.refuse(t, "invalid_request", change(func(sent *protocol.Inventory) { sent.Complete = false }))
	f.refuse(t, "invalid_request", change(func(sent *protocol.Inventory) { sent.Candidates[0].Path = "../a.txt" }))
	f.refuse(t, "invalid_request", change(func(sent *protocol.Inventory) { sent.Candidates[0].Content = []byte("two") }))
	f.refuse(t, "invalid_request", change(func(sent *protocol.Inventory) {
		sent.Candidates = append(sent.Candidates, sent.Candidates[0])
	}))

	// Findings without their reference, or of an unknown kind, describe nothing.
	forged := protocol.Finding{Kind: "name", Confidence: "likely", Reference: "absent"}

	f.refuse(t, "invalid_request", change(func(sent *protocol.Inventory) {
		sent.Candidates[0].Findings = []protocol.Finding{forged}
	}))

	forged.Kind = "guess"

	f.refuse(t, "invalid_request", change(func(sent *protocol.Inventory) {
		sent.Candidates[0].Content = nil
		sent.Candidates[0].Findings = []protocol.Finding{forged}
	}))

	many := f.inventory(placed)

	for index := range rules.RowLimit + 1 {
		many.Candidates = append(many.Candidates, bare("n/"+strconv.Itoa(index), rules.Off, ""))
	}

	f.refuse(t, "too_many_files", many)

	if stored := f.count(t, "SELECT count(*) FROM discovery_files"); stored != 0 {
		t.Fatalf("%d files were stored", stored)
	}

	many.Candidates = many.Candidates[:rules.RowLimit]

	f.send(t, many)

	if stored := f.count(t, "SELECT count(*) FROM discovery_files"); stored != rules.RowLimit {
		t.Fatalf("%d files were stored", stored)
	}
}

func TestCredentialsNeverArrive(t *testing.T) {
	const password = "correct-horse-battery"

	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.control.Seeds().Add(password)

	content := "host: db.example.com\npassword: " + password + "\nmotd: ${player}\n"
	careless := text("careless.yml", content)

	f.send(t, f.inventory(
		placed, masked(t, "masked.yml", content), careless, text(".env", "MODE=fast"),
		bare("keys/id_ed25519", rules.Binary, strings.Repeat("a", 64)),
	))

	found := f.of(t, placed)

	for _, name := range []string{"careless.yml", ".env", "keys/id_ed25519"} {
		file := found[name]

		if file.Content || file.Digest != nil || file.Withheld == nil || *file.Withheld != "credentials" {
			t.Errorf("%s: %+v", name, file)
		}

		controltest.Refuse(t, f.root, "content_withheld", get, f.content(file.ID), nil)

		f.reject(t, "credentials_detected", file.ID)
	}

	read := controltest.Expect[generated.DiscoveredContent](t, f.root, 200, get, f.content(found["masked.yml"].ID), nil)

	if len(read.Findings) != 1 || !strings.Contains(read.Content, "${"+*read.Findings[0].Reference+"}") ||
		!strings.Contains(read.Content, "$${player}") {
		t.Fatalf("%+v", read)
	}

	for _, template := range []bool{false, true} {
		body := object{"fileIds": []uuid.UUID{found["masked.yml"].ID}, "template": template}
		code, outcome := f.deny(t, f.root, body)

		if code != "credentials_detected" || outcome.Findings == nil || !slices.Equal(*(*outcome.Findings)[0].Key, []string{"password"}) {
			t.Errorf("%s %+v", code, outcome)
		}
	}

	if drafts := f.count(t, "SELECT count(*) FROM drafts WHERE state = 'open'"); drafts != 0 {
		t.Errorf("%d drafts were left", drafts)
	}

	// Somebody who could write to the table still cannot make the importer take a credential for a binary.
	f.execute(t, "UPDATE discovery_files SET withheld = 'binary', digest = repeat('a', 64) WHERE path = '.env'")

	f.reject(t, "content_withheld", found[".env"].ID)
}

func TestAccessIsDecidedForEachFile(t *testing.T) {
	f := newFixture(t)
	left, right := f.place(t, f.left, f.live), f.place(t, f.right, f.live)

	f.send(t, f.inventory(left, text("a.txt", "left")))
	f.send(t, f.inventory(right, text("a.txt", "right")))

	mine, theirs := f.of(t, left)["a.txt"].ID, f.of(t, right)["a.txt"].ID
	viewer := f.member(t, "vera", "viewer", f.left)
	developer := f.member(t, "dan", "developer", f.left)
	admin := f.member(t, "ada", "admin", f.left)

	if found := f.files(t, viewer, ""); len(found) != 1 || found["a.txt"].ID != mine {
		t.Fatalf("%+v", found)
	}

	controltest.Refuse(t, viewer, "forbidden", get, f.content(mine), nil)
	controltest.Refuse(t, admin, "not_found", get, f.content(theirs), nil)

	both := object{"fileIds": []uuid.UUID{mine, theirs}, "template": false}

	if code, _ := f.deny(t, developer, both); code != "forbidden" {
		t.Error("a file was imported without permission to read it: " + code)
	}

	dismissal := object{"fileIds": []uuid.UUID{mine, theirs}, "dismissed": true, "reason": "Generated"}

	controltest.Refuse(t, viewer, "forbidden", post, f.prefix+"/discovery/dismissals", dismissal)

	wanted := object{"instanceIds": []uuid.UUID{left.id, right.id}}
	asked := controltest.Expect[generated.SearchResult](t, admin, 202, post, f.prefix+"/discovery/searches", wanted)

	if !asked.Items[0].Accepted || asked.Items[1].Accepted || *asked.Items[1].Code != "not_found" {
		t.Errorf("%+v", asked)
	}

	decisions, err := f.handler.ListDecisions(t.Context(), f.control.Pool, f.agent)

	if err != nil || len(decisions) != 1 || decisions[left.id].Request != 1 {
		t.Errorf("%+v %v", decisions, err)
	}

	above := object{"fileIds": []uuid.UUID{mine}, "template": false, "scopeId": f.group}

	if response := admin.Send(t, post, f.prefix+"/discovery/imports", above); response.Status < 403 || response.Status > 404 {
		t.Errorf("a scope above was open: %d %s", response.Status, response.Body)
	}

	result := f.take(t, admin, both)

	if !result.Items[0].Accepted || *result.Items[1].Code != "not_found" {
		t.Errorf("%+v", result)
	}

	// The draft of somebody else is not for the caller to extend.
	both["draftId"] = result.DraftID

	if response := f.member(t, "amy", "admin", f.left).Send(t, post, f.prefix+"/discovery/imports", both); response.Status != 403 {
		t.Errorf("%d %s", response.Status, response.Body)
	}
}

func TestImportReachesARelease(t *testing.T) {
	const source = "motd: ${player} pays $${price} in $ and ${{ x }}\n"

	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.send(t, f.inventory(placed, text("lang.yml", source), text("plain.txt", "plain"), text("data/session/x", "s")))

	found := f.of(t, placed)
	var ids []uuid.UUID

	for _, name := range []string{"lang.yml", "plain.txt"} {
		ids = append(ids, found[name].ID)
	}

	f.reject(t, "content_withheld", found["data/session/x"].ID)

	result := f.take(t, f.root, object{"fileIds": ids, "template": false, "environmentId": f.live})
	draft := f.prefix + "/drafts/" + result.DraftID.String()

	if state := f.of(t, placed)["lang.yml"]; state.State != generated.DiscoveredImported || *state.DraftID != *result.DraftID {
		t.Fatalf("%+v", state)
	}

	controltest.Expect[any](t, f.root, 201, post, draft+"/publish", object{})

	// Nothing owns the file until a release with it is active, but it cannot be imported twice.
	if code, _ := f.deny(t, f.root, object{"fileIds": ids[:1], "template": false}); code != "path_managed" {
		t.Error(code)
	}

	built := f.build(t, f.left, f.live)

	previewed := controltest.Expect[generated.DiscoveredFilePage](
		t, f.root, 200, get, f.prefix+"/discovery/files?state=imported", nil,
	)

	if len(previewed.Items) != 2 {
		t.Errorf("%+v", previewed)
	}

	// The release holds an escaped template, and what an agent writes from it must equal what was found.
	for name, expected := range map[string]string{"lang.yml": source, "plain.txt": "plain"} {
		var template []byte

		err := f.control.Pool.QueryRow(t.Context(), `SELECT b.content FROM release_files f
			JOIN blobs b ON b.workspace_id = f.workspace_id AND b.digest = f.digest
			WHERE f.release_id = $1 AND f.path = $2`, built.ID, name).Scan(&template)

		if err != nil {
			t.Fatal(err)
		}

		if rendered, err := resolve.Substitute(template, nil); err != nil || string(rendered) != expected {
			t.Errorf("%s holds %q: %v", name, rendered, err)
		}
	}

	next := unit{id: placed.id, release: built.ID}

	f.send(t, f.inventory(next, text("lang.yml", source)))

	if state := f.of(t, placed); state["lang.yml"].State != generated.DiscoveredManaged || state["lang.yml"].Content {
		t.Errorf("%+v", state["lang.yml"])
	}

	// A path that configuration once had is remembered after its removal.
	memory, err := discovery.Recall(t.Context(), f.control.Pool, f.workspace,
		configuration.Destination{Application: f.left, Environment: f.live}, []string{"lang.yml", "never.txt"})

	if err != nil || !memory["lang.yml"].Managed || len(memory) != 1 {
		t.Errorf("%+v %v", memory, err)
	}
}

func TestSharedScopesAndDifferences(t *testing.T) {
	f := newFixture(t)
	first, second := f.place(t, f.left, f.live), f.place(t, f.left, f.live)
	other := f.place(t, f.left, f.trial)

	f.send(t, f.inventory(first, text("same.txt", "same"), text("diff.txt", "one")))
	f.send(t, f.inventory(second, text("same.txt", "same"), text("diff.txt", "two")))
	f.send(t, f.inventory(other, text("same.txt", "same")))

	one, two, three := f.of(t, first), f.of(t, second), f.of(t, other)

	if one["same.txt"].Instances != 2 || one["diff.txt"].Instances != 1 {
		t.Errorf("%+v", one)
	}

	result := f.take(t, f.root, object{
		"fileIds":  []uuid.UUID{one["same.txt"].ID, two["same.txt"].ID, one["diff.txt"].ID, two["diff.txt"].ID, three["same.txt"].ID},
		"template": false, "scopeId": f.group, "environmentId": f.live,
	})
	items := result.Items

	if !items[0].Accepted || !items[1].Accepted || items[0].OtherApplications == nil || *items[0].OtherApplications != 1 {
		t.Errorf("%+v", items)
	}

	for index, code := range map[int]string{2: "content_differs", 3: "content_differs", 4: "environment_mismatch"} {
		if items[index].Accepted || *items[index].Code != code {
			t.Errorf("%d: %+v", index, items[index])
		}
	}

	strange := object{"fileIds": []uuid.UUID{one["diff.txt"].ID}, "template": false, "scopeId": f.right}

	if code, _ := f.deny(t, f.root, strange); code != "scope_mismatch" {
		t.Error(code)
	}

	changes := controltest.Expect[generated.ChangePage](
		t, f.root, 200, get, f.prefix+"/drafts/"+result.DraftID.String()+"/changes", nil,
	).Items

	if len(changes) != 1 || changes[0].ScopeID != f.group {
		t.Fatalf("%+v", changes)
	}

	controltest.Expect[any](t, f.root, 204, http.MethodDelete,
		f.prefix+"/drafts/"+result.DraftID.String()+"/changes/"+changes[0].ID.String(), nil)

	if state := f.of(t, second)["same.txt"].State; state != generated.DiscoveredCandidate {
		t.Errorf("a removed change left the file %s", state)
	}

	again := f.take(t, f.root, object{
		"fileIds": []uuid.UUID{one["same.txt"].ID}, "template": false, "draftId": result.DraftID,
	})

	if *again.DraftID != *result.DraftID {
		t.Error("another draft was used")
	}

	controltest.Expect[any](t, f.root, 204, http.MethodDelete, f.prefix+"/drafts/"+result.DraftID.String(), nil)

	if state := f.of(t, first)["same.txt"].State; state != generated.DiscoveredCandidate {
		t.Errorf("a discarded draft left the file %s", state)
	}
}

func TestDismissalsBelongToTheTarget(t *testing.T) {
	f := newFixture(t)
	first := f.place(t, f.left, f.live)
	trial := f.place(t, f.left, f.trial)

	f.send(t, f.inventory(first, text("cache.txt", "one")))
	f.send(t, f.inventory(trial, text("cache.txt", "one")))

	id := f.of(t, first)["cache.txt"].ID
	decide := func(dismissed bool) {
		controltest.Expect[any](t, f.root, 200, post, f.prefix+"/discovery/dismissals",
			object{"fileIds": []uuid.UUID{id}, "dismissed": dismissed, "reason": "Generated"})
	}

	decide(true)

	later := f.place(t, f.left, f.live)

	f.send(t, f.inventory(later, text("cache.txt", "other")))
	f.send(t, f.inventory(first, text("cache.txt", "two")))

	for name, expected := range map[*unit]generated.DiscoveredState{
		&first: generated.DiscoveredDismissed, &later: generated.DiscoveredDismissed, &trial: generated.DiscoveredCandidate,
	} {
		if state := f.of(t, *name)["cache.txt"].State; state != expected {
			t.Errorf("%s instead of %s", state, expected)
		}
	}

	target := configuration.Destination{Application: f.left, Environment: f.live}
	memory, err := discovery.Recall(t.Context(), f.control.Pool, f.workspace, target, []string{"cache.txt"})

	if err != nil || !memory["cache.txt"].Dismissed || memory["cache.txt"].Managed {
		t.Errorf("%+v %v", memory, err)
	}

	decide(false)

	if state := f.of(t, later)["cache.txt"].State; state != generated.DiscoveredCandidate {
		t.Errorf("the file stayed %s", state)
	}
}

func TestContentExpires(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.send(t, f.inventory(placed, text("a.txt", "one"), text("b.txt", "")))

	file := f.of(t, placed)["a.txt"]

	f.execute(t, "UPDATE discovery_files SET expires_at = now() - interval '1 second'")

	controltest.Refuse(t, f.root, "content_unavailable", get, f.content(file.ID), nil)

	if err := f.handler.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}

	if held := f.count(t, "SELECT count(*) FROM discovery_files WHERE ciphertext IS NOT NULL"); held != 0 {
		t.Errorf("%d contents were kept", held)
	}

	f.send(t, f.inventory(placed, text("a.txt", "one"), text("b.txt", "")))

	if found := f.of(t, placed); !found["a.txt"].Content || !found["b.txt"].Content {
		t.Errorf("a new search did not bring the content back: %+v", found)
	}

	f.execute(t, "UPDATE instances SET removed_at = now(), desired_removed = true WHERE id = $1", placed.id)

	if err := f.handler.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}

	if left := f.count(t, "SELECT count(*) FROM discovery_files"); left != 0 {
		t.Errorf("%d files of a removed instance were kept", left)
	}
}

func TestBinariesBecomeAssets(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)
	content := []byte("a\x00binary")
	digest := release.HashContent(content)

	f.send(t, f.inventory(placed, bare("mods/a.jar", rules.Binary, digest)))

	body := object{"fileIds": []uuid.UUID{f.of(t, placed)["mods/a.jar"].ID}, "template": false}

	// Nothing can go into a draft yet, so there is none, but the agent is asked for the content.
	waiting := f.take(t, f.root, body)

	if waiting.DraftID != nil || waiting.Items[0].Accepted || *waiting.Items[0].Code != "needs_upload" {
		t.Fatalf("%+v", waiting)
	}

	// Importing it again asks for nothing twice.
	f.take(t, f.root, body)

	const wanted = `SELECT count(*) FROM asset_requests WHERE state = 'wanted' AND instance_id = $1 AND placement = 1
		AND path = 'mods/a.jar' AND name = 'a.jar' AND scope_id = $2 AND digest = $3 AND holder = 'discovery'`

	if count := f.count(t, wanted, placed.id, f.left, digest); count != 1 {
		t.Fatalf("%d open requests", count)
	}

	if upload := f.of(t, placed)["mods/a.jar"].Upload; upload == nil || upload.State != generated.DiscoveredUploadWanted {
		t.Fatalf("%+v", upload)
	}

	if count := f.count(t, "SELECT count(*) FROM drafts WHERE state = 'open'"); count != 0 {
		t.Fatalf("%d drafts for nothing", count)
	}

	upload := controltest.Expect[generated.Upload](t, f.root, 201, post, f.prefix+"/uploads",
		object{"scopeId": f.left, "name": "a.jar", "digest": digest, "size": len(content)})
	location := f.prefix + "/uploads/" + upload.ID.String()

	request, err := http.NewRequestWithContext(
		t.Context(), put, f.control.URL+"/api/v1"+location+"/content?offset=0", bytes.NewReader(content),
	)

	if err != nil {
		t.Fatal(err)
	}

	f.root.Authorise(request)

	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)

	if err != nil || response.StatusCode != 200 {
		t.Fatalf("%v %+v", err, response)
	}

	response.Body.Close()

	stored := controltest.Expect[generated.AssetVersion](t, f.root, 201, post, location+"/complete", nil)

	f.execute(t, "UPDATE asset_versions SET verification = 'confirmed'")

	result := f.take(t, f.root, body)
	changes := controltest.Expect[generated.ChangePage](
		t, f.root, 200, get, f.prefix+"/drafts/"+result.DraftID.String()+"/changes", nil,
	).Items

	if len(changes) != 1 || changes[0].Asset == nil || changes[0].Asset.ID != stored.AssetID {
		t.Fatalf("%+v", changes)
	}
}

func TestImportsOfBinariesDependOnTheCaller(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)
	digest := release.HashContent([]byte("a\x00b"))

	f.send(t, f.inventory(placed, text("a.txt", "one"), bare("mods/a.jar", rules.Binary, digest),
		bare("keys/server.pem", rules.Binary, release.HashContent([]byte("b\x00c")))))

	found := f.of(t, placed)
	body := object{"fileIds": []uuid.UUID{found["a.txt"].ID, found["mods/a.jar"].ID}, "template": false}

	controltest.Refuse(t, f.member(t, "viewer", "viewer", f.left), "forbidden", post, f.prefix+"/discovery/imports", body)

	// Text goes into the draft at once.
	result := f.take(t, f.member(t, "editor", "operator", f.left), body)

	if result.DraftID == nil || !result.Items[0].Accepted || *result.Items[1].Code != "needs_upload" {
		t.Fatalf("%+v", result)
	}

	// A file of credentials is not even requested, whatever an agent calls it.
	if code, _ := f.deny(t, f.root, object{
		"fileIds": []uuid.UUID{found["keys/server.pem"].ID}, "template": false,
	}); code == "needs_upload" {
		t.Error(code)
	}

	if count := f.count(t, "SELECT count(*) FROM asset_requests"); count != 1 {
		t.Fatalf("%d requests", count)
	}

	controltest.Expect[any](t, f.root, 200, post, f.prefix+"/discovery/dismissals", object{
		"fileIds": []uuid.UUID{found["mods/a.jar"].ID}, "dismissed": true, "reason": "Not ours",
	})

	if count := f.count(t, "SELECT count(*) FROM asset_requests WHERE state = 'withdrawn'"); count != 1 {
		t.Error("a dismissed file is still being uploaded")
	}

	if upload := f.of(t, placed)["mods/a.jar"].Upload; upload != nil {
		t.Errorf("%+v", upload)
	}
}

func (f *fixture) policy(t *testing.T, kind string, scope uuid.UUID, body object) {
	t.Helper()

	settings := object{"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false}
	request := object{"kind": kind, "scopeId": scope, "settings": settings}

	if kind == "protected" {
		settings["mandatory"] = true
		request["path"] = body["path"]
	} else {
		settings[kind] = body
	}

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/policies", request)
}

func TestProtectedPathsStayHidden(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.send(t, f.inventory(placed, text("private/a.txt", "one"), text("b.txt", "two")))
	f.policy(t, "protected", f.base, object{"path": "private"})

	found := f.of(t, placed)
	editor := f.member(t, "editor", "admin", f.left)
	hidden, open := found["private/a.txt"].ID, found["b.txt"].ID

	controltest.Refuse(t, editor, "secret_protected", get, f.content(hidden), nil)
	controltest.Expect[generated.DiscoveredContent](t, editor, 200, get, f.content(open), nil)
	controltest.Expect[generated.DiscoveredContent](t, f.root, 200, get, f.content(hidden), nil)

	result := f.take(t, editor, object{"fileIds": []uuid.UUID{hidden, open}, "template": false})

	if result.Items[0].Accepted || *result.Items[0].Code != "secret_protected" || !result.Items[1].Accepted {
		t.Fatalf("%+v", result)
	}
}

func TestDetectionPoliciesDecideWhatIsImported(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)
	rule := func(treatment string, pattern string, key string) object {
		return object{"rules": []object{{
			"pattern": pattern, "treatment": treatment, "reason": "Because", "key": []string{key},
		}}}
	}

	f.policy(t, "detection", f.group, rule("ordinary", "known.yml", "password"))
	f.send(t, f.inventory(placed, text("known.yml", "password: Kx8!vQ2#mZ7p\n"), text("other.yml", "colour: blue\n"),
		text("withheld.yml", "password: Kx8!vQ2#mZ7p\n")))

	found := f.of(t, placed)

	if !found["known.yml"].Content || found["withheld.yml"].Content {
		t.Fatalf("%+v", found)
	}

	// A rule that came after the search applies to what is already stored.
	f.policy(t, "detection", f.left, rule("secret", "other.yml", "colour"))
	f.reject(t, "credentials_detected", found["other.yml"].ID)

	if result := f.take(t, f.root, object{
		"fileIds": []uuid.UUID{found["known.yml"].ID}, "template": false,
	}); !result.Items[0].Accepted {
		t.Fatalf("%+v", result)
	}
}

func TestRequestedSearchesReachTheMandate(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.policy(t, "loop", f.base, object{"discovery": object{"rules": []object{{"pattern": "**"}}}})
	controltest.Expect[any](t, f.root, 202, post, f.prefix+"/discovery/searches",
		object{"instanceIds": []uuid.UUID{placed.id}})

	var payload []byte
	var bundle protocol.PolicyBundle

	err := f.control.Pool.QueryRow(t.Context(), "SELECT payload FROM policy_bundles WHERE agent_id = $1", f.agent).
		Scan(&payload)

	if err != nil || json.Unmarshal(payload, &bundle) != nil || len(bundle.Mandates) != 1 {
		t.Fatalf("%s %v", payload, err)
	}

	if found := bundle.Mandates[0].Discovery; found == nil || found.Request != 1 || len(found.Rules) != 1 {
		t.Fatalf("%+v", found)
	}
}

// mandate lets Loop change one target, unless it holds an error.
type mandate struct {
	application, environment uuid.UUID
	refusal                  error
}

func (mandate mandate) Target() (uuid.UUID, uuid.UUID) {
	return mandate.application, mandate.environment
}

func (mandate mandate) AdmitPlaces(
	context.Context, database.Source, uuid.UUID, access.Permission, []configuration.Place,
) error {
	return mandate.refusal
}

func TestPoliciesImportWithoutAPerson(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	f.send(t, f.inventory(placed, text("a.txt", "one")))

	body := generated.FileImport{FileIds: []uuid.UUID{f.of(t, placed)["a.txt"].ID}, ScopeID: &f.left}
	ring, err := keyring.New(f.control.Pool, func() ([][]byte, error) {
		return [][]byte{make([]byte, 32)}, nil
	}, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatal(err)
	}

	if err := ring.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}

	handler := discovery.NewHandler(f.control.Pool, discovery.Options{
		Vault: secrets.NewVault(ring), Drafts: configuration.NewHandler(f.control.Pool, nil, nil, nil),
	})
	take := func(ctx context.Context) (result generated.FileImportResult, err error) {
		err = database.Transact(ctx, f.control.Pool, func(tx pgx.Tx) (err error) {
			result, err = handler.Import(ctx, tx, f.workspace, body)

			return err
		})

		return result, err
	}

	if _, err := take(t.Context()); err == nil {
		t.Error("somebody without any permission imported a file")
	}

	target := mandate{application: f.left, environment: f.live, refusal: fault.Forbidden("The policy changed.")}

	if _, err := take(configuration.Entrust(t.Context(), target)); err == nil {
		t.Error("a file was imported against the policy")
	}

	target.refusal = nil

	result, err := take(configuration.Entrust(t.Context(), target))

	if err != nil || !result.Items[0].Accepted {
		t.Fatalf("%+v %v", result, err)
	}

	// Loop finds the draft again by its target.
	body.DraftID = result.DraftID

	if again, err := take(configuration.Entrust(t.Context(), target)); err != nil || !again.Items[0].Accepted {
		t.Fatalf("%+v %v", again, err)
	}
}

func TestContentIsBounded(t *testing.T) {
	f := newFixture(t)
	placed := f.place(t, f.left, f.live)

	// An agent splits nothing, but searches that end early can report other files each time.
	for part := range 4 {
		inventory := f.inventory(placed)
		inventory.Complete, inventory.Limit = false, rules.LimitTime

		for index := range 40 {
			name := strconv.Itoa(part) + "/" + strconv.Itoa(index) + ".txt"
			inventory.Candidates = append(
				inventory.Candidates, text(name, strings.Repeat("a b\n", rules.ContentLimit/4)),
			)
		}

		f.send(t, inventory)
	}

	kept := f.count(t, "SELECT count(*) FROM discovery_files WHERE ciphertext IS NOT NULL")
	listed := f.count(t, "SELECT count(*) FROM discovery_files WHERE state = 'candidate'")

	if kept != 128 || listed != 160 {
		t.Errorf("%d of %d files have content", kept, listed)
	}

	found := controltest.Expect[generated.DiscoveryInventoryPage](
		t, f.root, 200, get, f.prefix+"/discovery/inventories", nil,
	).Items[0]

	if found.Complete || found.Limit == nil || *found.Limit != "content" {
		t.Errorf("%+v", found)
	}
}
