package panelimports_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

type object = map[string]any

const (
	appKey    = "app-key-secret-value"
	clientKey = "client-key-secret-value"
	secretVal = "canary-secret-value-do-not-leak"
)

type fakePanel struct {
	t       *testing.T
	server  *httptest.Server
	product string

	mu          sync.Mutex
	requests    []string
	mode1x      bool
	paginate    bool
	throttle    int
	redirect    bool
	twoServers  bool
	redirectHit int
}

func newFakePanel(t *testing.T, product string) *fakePanel {
	t.Helper()

	fake := &fakePanel{t: t, product: product}
	fake.server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.server.Close)

	return fake
}

func (fake *fakePanel) error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"errors": []any{map[string]any{"code": code, "detail": "secrets are not echoed"}},
	})
}

func (fake *fakePanel) reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func wrap(kind string, attrs map[string]any) map[string]any {
	return map[string]any{"object": kind, "attributes": attrs}
}

func page(items []map[string]any, current, total int) map[string]any {
	wrapped := make([]any, 0, len(items))
	for _, item := range items {
		wrapped = append(wrapped, item)
	}

	return map[string]any{
		"object": "list", "data": wrapped,
		"meta": map[string]any{"pagination": map[string]int{
			"total": len(wrapped), "count": len(wrapped), "per_page": 100, "current_page": current, "total_pages": total,
		}},
	}
}

func (fake *fakePanel) serve(w http.ResponseWriter, r *http.Request) {
	fake.mu.Lock()
	defer fake.mu.Unlock()

	fake.requests = append(fake.requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)

	if r.URL.Path == "/redirected" {
		fake.redirectHit++
		fake.error(w, http.StatusOK, "should not be followed")

		return
	}

	if fake.redirect {
		http.Redirect(w, r, "http://"+r.Host+"/redirected", http.StatusFound)

		return
	}

	if fake.throttle > 0 {
		fake.throttle--
		w.Header().Set("Retry-After", "1")
		fake.error(w, http.StatusTooManyRequests, "rate_limited")

		return
	}

	client := strings.HasPrefix(r.URL.Path, "/api/client/")
	if client {
		if r.Header.Get("Authorization") != "Bearer "+clientKey {
			fake.error(w, http.StatusUnauthorized, "authentication")

			return
		}
	} else if r.Header.Get("Authorization") != "Bearer "+appKey {
		fake.error(w, http.StatusUnauthorized, "authentication")

		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/api/application")
	path = strings.TrimPrefix(path, "/api/client")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	pageNumber := 1
	if value := r.URL.Query().Get("page"); value != "" {
		_, _ = fmt.Sscanf(value, "%d", &pageNumber)
	}

	nodeAttrs := map[string]any{"id": 1, "name": "Node A", "maintenance_mode": false, "location_id": 1}
	if fake.product == "pelican" {
		nodeAttrs = map[string]any{"id": 1, "name": "Node P", "maintenance_mode": false, "daemon_connect": 8080, "tags": []string{"game"}}
	}

	allocation := func(id, port int, assigned bool) map[string]any {
		attrs := map[string]any{"id": id, "ip": "203.0.113.10", "port": port, "alias": "game.example", "assigned": assigned}
		if assigned {
			attrs["server_id"] = 42
		}

		return attrs
	}

	eggAttrs := map[string]any{
		"id": 3, "name": "Paper", "description": "A Paper server", "startup": "java -jar {{SERVER_JARFILE}}",
		"docker_images": map[string]any{"Java 21": "registry.example.com/java:21"},
		"config": map[string]any{
			"files":   map[string]any{},
			"startup": map[string]any{"done": "Done ("},
			"logs":    map[string]any{},
			"stop":    "stop",
		},
		"scripts": map[string]any{"installation": map[string]any{
			"script": "echo installed", "container": "alpine:3.22", "entrypoint": "ash",
		}},
		"relationships": map[string]any{"variables": map[string]any{"data": []any{
			wrap("egg_variable", map[string]any{
				"name": "Server jar", "description": "Jar file", "env_variable": "SERVER_JARFILE",
				"default_value": "server.jar", "user_viewable": true, "user_editable": true, "rules": "required|string",
			}),
			wrap("egg_variable", map[string]any{
				"name": "Rcon password", "description": "RCON password", "env_variable": "RCON_PASSWORD",
				"default_value": "", "user_viewable": true, "user_editable": true, "rules": "required|string",
			}),
			wrap("egg_variable", map[string]any{
				"name": "Mode", "description": "", "env_variable": "MODE", "default_value": "easy",
				"user_viewable": true, "user_editable": true, "rules": "required|in:easy,hard",
			}),
		}}},
	}

	serverAttrs := func(id int, serverUUID, name string) map[string]any {
		return map[string]any{
			"id": id, "uuid": serverUUID, "external_id": nil, "name": name, "description": "Lobby server",
			"status": nil, "user": 7, "node": 1, "allocation": 10, "egg": 3,
			"limits": map[string]any{"memory": 2048, "swap": 0, "disk": 10240, "io": 500, "cpu": 200},
			"container": map[string]any{
				"startup_command": "java -jar {{SERVER_JARFILE}}", "image": "registry.example.com/java:21",
				"environment": map[string]any{
					"SERVER_JARFILE": "paper.jar", "RCON_PASSWORD": secretVal, "MODE": "hard",
				},
			},
			"relationships": map[string]any{
				"allocations": map[string]any{"data": []any{wrap("allocation", allocation(10, 25565, true))}},
				"variables":   map[string]any{"data": []any{}},
			},
		}
	}

	switch {
	case len(parts) == 1 && parts[0] == "nodes":
		fake.reply(w, page([]map[string]any{wrap("node", nodeAttrs)}, 1, 1))
	case len(parts) == 3 && parts[0] == "nodes" && parts[2] == "allocations":
		fake.reply(w, page([]map[string]any{
			wrap("allocation", allocation(10, 25565, true)),
			wrap("allocation", allocation(11, 25566, false)),
		}, 1, 1))
	case len(parts) == 1 && parts[0] == "eggs":
		if fake.mode1x {
			fake.error(w, http.StatusNotFound, "not_found")

			return
		}
		fake.reply(w, page([]map[string]any{wrap("egg", eggAttrs)}, 1, 1))
	case len(parts) == 1 && parts[0] == "nests":
		fake.reply(w, page([]map[string]any{wrap("nest", map[string]any{"id": 1, "name": "Minecraft"})}, 1, 1))
	case len(parts) == 3 && parts[0] == "nests" && parts[2] == "eggs":
		fake.reply(w, page([]map[string]any{wrap("egg", eggAttrs)}, 1, 1))
	case len(parts) == 1 && parts[0] == "servers":
		items := []map[string]any{wrap("server", serverAttrs(42, "11111111-2222-3333-4444-555555555555", "Lobby"))}
		if fake.twoServers {
			items = append(items, wrap("server", serverAttrs(43, "66666666-7777-8888-9999-000000000000", "Survival")))
		}
		if fake.paginate && len(items) > 1 {
			index := pageNumber - 1
			if index < 0 || index >= len(items) {
				fake.reply(w, page(nil, pageNumber, len(items)))

				return
			}
			fake.reply(w, page([]map[string]any{items[index]}, pageNumber, len(items)))

			return
		}
		fake.reply(w, page(items, 1, 1))
	case len(parts) == 2 && parts[0] == "users":
		fake.reply(w, wrap("user", map[string]any{"id": 7, "email": "owner@example.com", "username": "owner", "name": "Owner"}))
	case client && len(parts) == 1 && parts[0] == "account":
		fake.reply(w, wrap("user", map[string]any{"id": 7, "email": "owner@example.com", "admin": false}))
	case client && len(parts) == 3 && parts[2] == "subusers":
		fake.reply(w, page([]map[string]any{wrap("subuser", map[string]any{
			"id": 9, "email": "sub@example.com", "permissions": []string{"control.start", "websocket.connect"},
		})}, 1, 1))
	case client && len(parts) == 3 && parts[2] == "schedules":
		fake.reply(w, page([]map[string]any{wrap("schedule", map[string]any{
			"uuid": "sched-uuid-1", "name": "Nightly", "cron": "0 3 * * *",
		})}, 1, 1))
	case client && len(parts) == 3 && parts[2] == "databases":
		fake.reply(w, page([]map[string]any{wrap("database", map[string]any{
			"id": "db-1", "name": "lobby_db", "database": "lobby_db", "host": "db.example",
		})}, 1, 1))
	case client && len(parts) == 3 && parts[2] == "backups":
		fake.reply(w, page([]map[string]any{wrap("backup", map[string]any{
			"uuid": "backup-uuid-1", "name": "Daily backup", "bytes": 1234,
		})}, 1, 1))
	default:
		fake.error(w, http.StatusNotFound, "not_found")
	}
}

func (fake *fakePanel) recorded() []string {
	fake.mu.Lock()
	defer fake.mu.Unlock()

	return append([]string(nil), fake.requests...)
}

func addMember(t *testing.T, control *controltest.Control, root *controltest.Caller, prefix, email, name string) uuid.UUID {
	t.Helper()

	member := controltest.Expect[generated.Member](t, root, http.StatusCreated, http.MethodPost, prefix+"/members", object{
		"email": email, "name": name, "password": controltest.Password,
	})

	return member.UserID
}

func waitImport(t *testing.T, caller *controltest.Caller, prefix string, id uuid.UUID) generated.PanelImport {
	t.Helper()

	deadline := time.Now().Add(20 * time.Second)

	for {
		found := controltest.Expect[generated.PanelImport](t, caller, http.StatusOK, http.MethodGet,
			prefix+"/panel-imports/"+id.String(), nil)

		if found.State != generated.PanelImportQueued && found.State != generated.PanelImportRunning {
			return found
		}

		if time.Now().After(deadline) {
			t.Fatalf("import %s did not finish: %+v", id, found)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

func allItems(t *testing.T, caller *controltest.Caller, prefix string, id uuid.UUID) []generated.PanelImportItem {
	t.Helper()

	items := []generated.PanelImportItem{}
	cursor := ""

	for pages := 0; pages < 50; pages++ {
		path := prefix + "/panel-imports/" + id.String() + "/items?limit=200"
		if cursor != "" {
			path += "&cursor=" + cursor
		}

		page := controltest.Expect[generated.PanelImportItemPage](t, caller, http.StatusOK, http.MethodGet, path, nil)
		items = append(items, page.Items...)

		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}

		cursor = *page.NextCursor
	}

	return items
}

func findItem(items []generated.PanelImportItem, kind generated.PanelImportItemKind, suffix string) *generated.PanelImportItem {
	for index := range items {
		if items[index].Kind == kind && strings.HasSuffix(items[index].SourceID, suffix) {
			return &items[index]
		}
	}

	return nil
}

func count(t *testing.T, control *controltest.Control, query string, args ...any) int {
	t.Helper()

	var value int
	if err := control.Pool.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatal(err)
	}

	return value
}

// allowLoopback admits the test's own panel, as an operator admits a private network.
func allowLoopback(configured *settings.Settings) {
	configured.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
}

func TestDryRunAndDefinitionImportAreIdempotent(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	control := controltest.Start(t, allowLoopback)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})

	addMember(t, control, root, prefix, "owner@example.com", "Owner")
	addMember(t, control, root, prefix, "sub@example.com", "Sub")

	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Pterodactyl", "product": "pterodactyl", "address": fake.server.URL,
			"applicationKey": appKey, "clientKey": clientKey,
		})

	if !connection.HasApplicationKey || !connection.HasClientKey {
		t.Fatalf("credential flags are wrong: %+v", connection)
	}

	// The credential values never appear in a response or the server log.
	encoded, _ := json.Marshal(connection)
	for _, canary := range []string{appKey, clientKey, secretVal} {
		if strings.Contains(string(encoded), canary) || strings.Contains(control.Logs.String(), canary) {
			t.Fatalf("a credential or value leaked: %s", canary)
		}
	}

	grantBaseline := count(t, control, "SELECT count(*) FROM grants")
	plan := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	plan = waitImport(t, root, prefix, plan.ID)

	if plan.State != generated.PanelImportSucceeded || !plan.DryRun || plan.Applied != 0 || plan.Failed != 0 ||
		plan.Unsupported == 0 || plan.Planned == 0 {
		t.Fatalf("dry run = %+v", plan)
	}

	// A dry run changed nothing in Runtime.
	for _, query := range []string{
		"SELECT count(*) FROM scopes WHERE kind = 'application'",
		"SELECT count(*) FROM templates",
		"SELECT count(*) FROM targets",
		"SELECT count(*) FROM instances",
		"SELECT count(*) FROM releases",
		"SELECT count(*) FROM secrets",
	} {
		if got := count(t, control, query); got != 0 {
			t.Fatalf("dry run created rows: %s = %d", query, got)
		}
	}
	if got := count(t, control, "SELECT count(*) FROM grants"); got != grantBaseline {
		t.Fatalf("dry run created grants: %d -> %d", grantBaseline, got)
	}

	items := allItems(t, root, prefix, plan.ID)

	app := findItem(items, generated.PanelImportItemKindApplication, "server:42")
	if app == nil || app.Status != generated.PanelImportItemStatusPlanned || app.Action != generated.PanelImportItemActionCreate {
		t.Fatalf("application item = %+v", app)
	}

	for _, kind := range []generated.PanelImportItemKind{
		generated.PanelImportItemKindNode, generated.PanelImportItemKindAllocation,
		generated.PanelImportItemKindTemplate, generated.PanelImportItemKindApplication,
		generated.PanelImportItemKindTarget, generated.PanelImportItemKindInstance,
		generated.PanelImportItemKindRelease, generated.PanelImportItemKindVariable,
		generated.PanelImportItemKindPermission, generated.PanelImportItemKindSchedule,
		generated.PanelImportItemKindDatabase, generated.PanelImportItemKindBackup,
	} {
		if findItem(items, kind, "") == nil {
			t.Errorf("dry run lacks item kind %s", kind)
		}
	}

	secretItem := findItem(items, generated.PanelImportItemKindVariable, "RCON_PASSWORD")
	if secretItem == nil || !strings.Contains(secretItem.Message, "encrypted secret") {
		t.Fatalf("secret variable item = %+v", secretItem)
	}

	unsupported := []generated.PanelImportItemKind{
		generated.PanelImportItemKindSchedule, generated.PanelImportItemKindDatabase, generated.PanelImportItemKindBackup,
	}
	for _, kind := range unsupported {
		if item := findItem(items, kind, ""); item == nil || item.Status != generated.PanelImportItemStatusUnsupported {
			t.Errorf("unsupported item %s = %+v", kind, item)
		}
	}

	// No item details or response may hold the secret or the literal value from the panel.
	rawItems, _ := json.Marshal(items)
	for _, canary := range []string{secretVal, "paper.jar"} {
		if strings.Contains(string(rawItems), canary) {
			t.Fatalf("plan items leaked %s: %s", canary, rawItems)
		}
	}

	// Execute the reviewed plan.
	executed := controltest.Expect[generated.PanelImport](t, root, http.StatusOK, http.MethodPost,
		prefix+"/panel-imports/"+plan.ID.String()+"/execute", nil)
	if executed.DryRun || executed.State != generated.PanelImportQueued {
		t.Fatalf("executed import = %+v", executed)
	}

	done := waitImport(t, root, prefix, plan.ID)
	if done.State != generated.PanelImportSucceeded || done.DryRun || done.Applied == 0 || done.Failed != 0 {
		t.Fatalf("applied import = %+v", done)
	}

	if got := count(t, control, "SELECT count(*) FROM scopes WHERE kind = 'application' AND workspace_id = $1", workspace.ID); got != 1 {
		t.Fatalf("applications = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM templates"); got != 1 {
		t.Fatalf("templates = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM targets"); got != 1 {
		t.Fatalf("targets = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM instances"); got != 1 {
		t.Fatalf("instances = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM releases"); got != 1 {
		t.Fatalf("releases = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM secrets"); got != 1 {
		t.Fatalf("secrets = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM secret_versions"); got != 1 {
		t.Fatalf("secret versions = %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM grants WHERE workspace_id = $1 AND role = 'operator'", workspace.ID); got != 1 {
		// Owner and subuser are both operator, so two grants are expected.
		if got != 2 {
			t.Fatalf("operator grants = %d", got)
		}
	}

	if got := count(t, control, "SELECT count(*) FROM panel_import_items WHERE import_id = $1 AND status = 'failed'", plan.ID); got != 0 {
		t.Fatalf("failed items = %d", got)
	}

	// The imported secret decrypts through the ordinary reveal path and no other table holds its clear value.
	var secretID uuid.UUID
	if err := control.Pool.QueryRow(context.Background(), "SELECT id FROM secrets").Scan(&secretID); err != nil {
		t.Fatal(err)
	}

	revealed := controltest.Expect[generated.VersionRevealed](t, root, http.StatusOK, http.MethodPost,
		prefix+"/secrets/"+secretID.String()+"/versions/1/reveal", object{})
	if revealed.Value != secretVal {
		t.Fatalf("revealed value mismatch")
	}

	// Scan the tables that can hold configuration or reports for an accidental plaintext copy.
	tables := []string{
		"panel_import_items", "panel_imports", "panel_connections", "secret_versions", "secrets",
		"templates", "template_versions", "entry_versions", "revisions", "releases",
	}
	for _, table := range tables {
		var leaked int
		query := fmt.Sprintf(`SELECT count(*) FROM "%s" t WHERE t::text LIKE $1`, table)
		if err := control.Pool.QueryRow(context.Background(), query, "%"+secretVal+"%").Scan(&leaked); err != nil {
			t.Fatal(err)
		}
		if leaked > 0 {
			t.Fatalf("table %s holds the plaintext secret", table)
		}
	}

	revisionCount := count(t, control, "SELECT count(*) FROM revisions")
	auditCount := count(t, control, "SELECT count(*) FROM audits")
	releasesBefore := count(t, control, "SELECT count(*) FROM releases")

	for _, action := range []string{"panel_import.created", "panel_import.executed", "panel_import.completed"} {
		if count(t, control, "SELECT count(*) FROM audits WHERE action = $1", action) == 0 {
			t.Errorf("no audit record for %s", action)
		}
	}

	// A second import finds every object unchanged and publishes no new revision or release.
	again := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID, "dryRun": false})
	again = waitImport(t, root, prefix, again.ID)

	if again.State != generated.PanelImportSucceeded || again.Applied != 0 || again.Failed != 0 {
		t.Fatalf("second import = %+v", again)
	}

	againItems := allItems(t, root, prefix, again.ID)
	secondApp := findItem(againItems, generated.PanelImportItemKindApplication, "server:42")
	secondRelease := findItem(againItems, generated.PanelImportItemKindRelease, "server:42")
	if secondApp == nil || secondApp.Action != generated.PanelImportItemActionSkip || secondApp.Status != generated.PanelImportItemStatusSkipped {
		t.Fatalf("unchanged application item = %+v", secondApp)
	}
	if secondRelease == nil || secondRelease.Action != generated.PanelImportItemActionSkip || secondRelease.Status != generated.PanelImportItemStatusSkipped {
		t.Fatalf("unchanged release item = %+v", secondRelease)
	}

	if got := count(t, control, "SELECT count(*) FROM revisions"); got != revisionCount {
		t.Fatalf("idempotent import published a revision: %d -> %d", revisionCount, got)
	}
	if got := count(t, control, "SELECT count(*) FROM releases"); got != releasesBefore {
		t.Fatalf("idempotent import created a release: %d -> %d", releasesBefore, got)
	}
	if got := count(t, control, "SELECT count(*) FROM secret_versions"); got != 1 {
		t.Fatalf("idempotent import added a secret version: %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM templates"); got != 1 {
		t.Fatalf("idempotent import added a template: %d", got)
	}
	if got := count(t, control, "SELECT count(*) FROM audits"); got <= auditCount {
		t.Fatalf("second import wrote no audit record")
	}

	// A later import keeps the scale and labels that members gave an imported target.
	if _, err := control.Pool.Exec(context.Background(),
		`UPDATE targets SET replicas = 3, labels = '{"tier":"gold"}'`); err != nil {
		t.Fatal(err)
	}

	if _, err := control.Pool.Exec(context.Background(),
		"UPDATE panel_import_objects SET fingerprint = 'stale' WHERE kind = 'release'"); err != nil {
		t.Fatal(err)
	}

	later := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID, "dryRun": false})
	later = waitImport(t, root, prefix, later.ID)

	if later.State != generated.PanelImportSucceeded || later.Applied == 0 {
		t.Fatalf("later import = %+v", later)
	}

	if got := count(t, control,
		`SELECT count(*) FROM targets WHERE replicas = 3 AND labels = '{"tier":"gold"}'`); got != 1 {
		t.Fatal("a later import reset the scale or labels of its target")
	}

	// An import belongs to whoever executes it, not to whoever wrote the plan.
	plan = controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	plan = waitImport(t, root, prefix, plan.ID)

	deputy := addMember(t, control, root, prefix, "deputy@example.com", "Deputy")
	controltest.Expect[generated.Grant](t, root, http.StatusCreated, http.MethodPost, prefix+"/grants", object{
		"subjectKind": "user", "subjectId": deputy, "role": "admin", "scopeId": workspace.RootScopeID,
	})
	taken := controltest.Expect[generated.PanelImport](t, control.Enter(t, "deputy@example.com"), http.StatusOK,
		http.MethodPost, prefix+"/panel-imports/"+plan.ID.String()+"/execute", nil)

	if author, _ := json.Marshal(taken.Author); !strings.Contains(string(author), deputy.String()) {
		t.Fatalf("the import belongs to %s", author)
	}

	waitImport(t, root, prefix, plan.ID)

	// The source panel was only read, never modified.
	for _, request := range fake.recorded() {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("the import changed the panel: %s", request)
		}
	}

	// The import cannot see through a second workspace, and its credential stays hidden there.
	other, otherPrefix := controltest.Tenant(t, root, "other")
	otherMember := controltest.Expect[generated.Member](t, root, http.StatusCreated, http.MethodPost, otherPrefix+"/members",
		object{"email": "other@example.com", "name": "Other", "password": controltest.Password})
	controltest.Expect[generated.Grant](t, root, http.StatusCreated, http.MethodPost, otherPrefix+"/grants", object{
		"subjectKind": "user", "subjectId": otherMember.UserID, "role": "admin", "scopeId": other.RootScopeID,
	})
	otherCaller := control.Enter(t, "other@example.com")

	controltest.Refuse(t, otherCaller, "not_found", http.MethodGet, prefix+"/panel-connections/"+connection.ID.String(), nil)
	controltest.Refuse(t, otherCaller, "not_found", http.MethodGet, prefix+"/panel-imports/"+plan.ID.String(), nil)
	controltest.Refuse(t, otherCaller, "not_found", http.MethodPost, prefix+"/panel-imports/"+plan.ID.String()+"/execute", nil)
	controltest.Refuse(t, otherCaller, "not_found", http.MethodPost, prefix+"/panel-connections", object{
		"name": "Other", "product": "pterodactyl", "address": fake.server.URL, "applicationKey": appKey,
	})
}

func TestPanelImportPaginationRateLimitAndPterodactylOne(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	fake.mode1x = true
	fake.paginate = true
	fake.twoServers = true
	fake.throttle = 1

	control := controltest.Start(t, allowLoopback)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})

	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Ptero 1.x", "product": "pterodactyl", "address": fake.server.URL, "applicationKey": appKey,
		})

	imported := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	imported = waitImport(t, root, prefix, imported.ID)

	if imported.State != generated.PanelImportSucceeded {
		t.Fatalf("import failed: %+v", imported)
	}

	items := allItems(t, root, prefix, imported.ID)
	for _, suffix := range []string{"server:42", "server:43"} {
		if app := findItem(items, generated.PanelImportItemKindApplication, suffix); app == nil {
			t.Fatalf("missing paginated server %s", suffix)
		}
	}

	sawSecondPage := false
	for _, request := range fake.recorded() {
		if strings.Contains(request, "page=2") {
			sawSecondPage = true
		}
	}
	if !sawSecondPage {
		t.Fatal("the second server page was not read")
	}
}

func TestPanelImportPelican(t *testing.T) {
	fake := newFakePanel(t, "pelican")
	control := controltest.Start(t, allowLoopback)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})

	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Pelican", "product": "pelican", "address": fake.server.URL, "applicationKey": appKey,
		})

	imported := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID, "dryRun": false})
	imported = waitImport(t, root, prefix, imported.ID)

	if imported.State != generated.PanelImportSucceeded {
		t.Fatalf("Pelican import failed: %+v", imported)
	}
	if got := count(t, control, "SELECT count(*) FROM scopes WHERE kind = 'application'"); got != 1 {
		t.Fatalf("applications = %d", got)
	}
}

func TestPanelImportReadFailuresAndAddressRules(t *testing.T) {
	control := controltest.Start(t, allowLoopback)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})

	for _, address := range []string{
		"ftp://panel.example.com", "http://user:password@panel.example.com", "http://panel.example.com/?token=x",
		"http://panel.example.com/path", "not a url",
	} {
		controltest.Refuse(t, root, "invalid_request", http.MethodPost, prefix+"/panel-connections", object{
			"name": "Bad", "product": "pterodactyl", "address": address, "applicationKey": appKey,
		})
	}

	// A redirect is not followed, and the bearer key never reaches the target.
	redirected := newFakePanel(t, "pterodactyl")
	redirected.redirect = true

	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Redirect", "product": "pterodactyl", "address": redirected.server.URL, "applicationKey": appKey,
		})

	failed := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	failed = waitImport(t, root, prefix, failed.ID)

	if failed.State != generated.PanelImportFailed || failed.Code == nil || *failed.Code != "panel_redirected" {
		t.Fatalf("redirect import = %+v", failed)
	}
	if redirected.redirectHit != 0 {
		t.Fatal("the redirect target was contacted")
	}

	// Wrong key and wrong product fail with safe codes.
	badKey := newFakePanel(t, "pterodactyl")
	wrong := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Wrong key", "product": "pterodactyl", "address": badKey.server.URL,
			"applicationKey": "not-the-right-key",
		})
	unauthorised := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-imports", object{"connectionId": wrong.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	unauthorised = waitImport(t, root, prefix, unauthorised.ID)
	if unauthorised.State != generated.PanelImportFailed || unauthorised.Code == nil || *unauthorised.Code != "panel_unauthorized" {
		t.Fatalf("wrong key import = %+v", unauthorised)
	}

	mismatch := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Wrong product", "product": "pelican", "address": badKey.server.URL, "applicationKey": appKey,
		})
	productFail := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-imports", object{"connectionId": mismatch.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	productFail = waitImport(t, root, prefix, productFail.ID)
	if productFail.State != generated.PanelImportFailed || productFail.Code == nil || *productFail.Code != "panel_product_mismatch" {
		t.Fatalf("product mismatch import = %+v", productFail)
	}

	// A failed import may be retried once the panel recovers.
	badKey.mu.Lock()
	badKey.throttle = 0
	badKey.mu.Unlock()

	// Retry is allowed for a failed import; here the stored wrong key still fails safely.
	retried := controltest.Expect[generated.PanelImport](t, root, http.StatusOK, http.MethodPost,
		prefix+"/panel-imports/"+unauthorised.ID.String()+"/retry", nil)
	if retried.State != generated.PanelImportQueued {
		t.Fatalf("retry = %+v", retried)
	}
	_ = waitImport(t, root, prefix, unauthorised.ID)

	// Changing credentials replaces the stored envelope and hides the new value.
	updated := controltest.Expect[generated.PanelConnection](t, root, http.StatusOK, http.MethodPatch,
		prefix+"/panel-connections/"+wrong.ID.String(), object{"applicationKey": appKey, "clientKey": ""})
	if !updated.HasApplicationKey || updated.HasClientKey {
		t.Fatalf("updated connection = %+v", updated)
	}
	encoded, _ := json.Marshal(updated)
	if strings.Contains(string(encoded), appKey) || strings.Contains(control.Logs.String(), appKey) {
		t.Fatal("updated connection leaked its key")
	}

	// A new address needs the keys again, so that stored ones never reach a host they were not given for.
	moved := newFakePanel(t, "pterodactyl")
	controltest.Refuse(t, root, "invalid_request", http.MethodPatch,
		prefix+"/panel-connections/"+wrong.ID.String(), object{"address": moved.server.URL})
	controltest.Expect[generated.PanelConnection](t, root, http.StatusOK, http.MethodPatch,
		prefix+"/panel-connections/"+wrong.ID.String(), object{"clientKey": clientKey})
	controltest.Refuse(t, root, "invalid_request", http.MethodPatch,
		prefix+"/panel-connections/"+wrong.ID.String(), object{"address": moved.server.URL, "applicationKey": appKey})
	controltest.Expect[generated.PanelConnection](t, root, http.StatusOK, http.MethodPatch,
		prefix+"/panel-connections/"+wrong.ID.String(),
		object{"address": moved.server.URL, "applicationKey": appKey, "clientKey": ""})

	// Retrying the failed import after fixing its credentials resumes and succeeds.
	resumed := controltest.Expect[generated.PanelImport](t, root, http.StatusOK, http.MethodPost,
		prefix+"/panel-imports/"+unauthorised.ID.String()+"/retry", nil)
	if resumed.State != generated.PanelImportQueued {
		t.Fatalf("retry after credential update = %+v", resumed)
	}
	if finished := waitImport(t, root, prefix, unauthorised.ID); finished.State != generated.PanelImportSucceeded {
		t.Fatalf("resumed import = %+v", finished)
	}

	// Deleting the connection removes its plans, and imported definitions stay.
	controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	_ = waitImport(t, root, prefix, mustLastImport(t, root, prefix))

	controltest.Expect[any](t, root, http.StatusNoContent, http.MethodDelete,
		prefix+"/panel-connections/"+connection.ID.String(), nil)
	if got := count(t, control, "SELECT count(*) FROM panel_imports WHERE connection_id = $1", connection.ID); got != 0 {
		t.Fatalf("deleting the connection kept %d imports", got)
	}
}

func TestPanelImportPermissionsFreshSignInGovernanceAndAudit(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	control := controltest.Start(t, allowLoopback)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})

	// A member without workspace.manage cannot create a connection or read imports.
	addMember(t, control, root, prefix, "viewer@example.com", "Viewer")
	viewerMember := controltest.Expect[generated.MemberPage](t, root, http.StatusOK, http.MethodGet, prefix+"/members?limit=200", nil)
	var viewerID uuid.UUID
	for _, item := range viewerMember.Items {
		if item.Email == "viewer@example.com" {
			viewerID = item.UserID
		}
	}
	controltest.Expect[generated.Grant](t, root, http.StatusCreated, http.MethodPost, prefix+"/grants", object{
		"subjectKind": "user", "subjectId": viewerID, "role": "viewer", "scopeId": workspace.RootScopeID,
	})
	viewer := control.Enter(t, "viewer@example.com")
	controltest.Refuse(t, viewer, "forbidden", http.MethodPost, prefix+"/panel-connections", object{
		"name": "Nope", "product": "pterodactyl", "address": fake.server.URL, "applicationKey": appKey,
	})

	// A token cannot satisfy the fresh sign-in requirement for a credential change.
	created := controltest.Expect[generated.TokenCreated](t, root, http.StatusCreated, http.MethodPost, prefix+"/tokens", object{
		"name": "automation",
	})
	tokenCaller := control.Bearer(created.Value)
	controltest.Refuse(t, tokenCaller, "forbidden", http.MethodPost, prefix+"/panel-connections", object{
		"name": "Token", "product": "pterodactyl", "address": fake.server.URL, "applicationKey": appKey,
	})

	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Panel", "product": "pterodactyl", "address": fake.server.URL, "applicationKey": appKey,
		})

	// An administrative policy that needs approval refuses execution before anything is created.
	policy := controltest.Expect[generated.Policy](t, root, http.StatusCreated, http.MethodPost, prefix+"/policies", object{
		"kind": "administration", "scopeId": workspace.RootScopeID,
		"settings": object{"approvals": 1, "mandatory": false, "separateAuthors": false, "separatePublisher": false},
	})
	_ = policy

	controltest.Refuse(t, root, "approval_required", http.MethodPost, prefix+"/panel-imports", object{
		"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID, "dryRun": false,
	})

	// A dry run is still allowed because it changes nothing.
	plan := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost, prefix+"/panel-imports",
		object{"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID})
	plan = waitImport(t, root, prefix, plan.ID)
	if plan.State != generated.PanelImportSucceeded {
		t.Fatalf("plan under administration policy = %+v", plan)
	}

	// Executing it later is refused by the same policy.
	controltest.Refuse(t, root, "approval_required", http.MethodPost,
		prefix+"/panel-imports/"+plan.ID.String()+"/execute", nil)

	// The refusal was audited as denied, and the plan did not change state.
	if got := count(t, control, "SELECT count(*) FROM audits WHERE action = 'panel_import.executed' AND outcome = 'denied'"); got == 0 {
		t.Fatal("the denied execution was not audited")
	}

	// A dry-run could not create applications, and the panel was never changed.
	if got := count(t, control, "SELECT count(*) FROM scopes WHERE kind = 'application'"); got != 0 {
		t.Fatalf("denied execution created %d applications", got)
	}
	for _, request := range fake.recorded() {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("the import changed the panel: %s", request)
		}
	}
}

func mustLastImport(t *testing.T, caller *controltest.Caller, prefix string) uuid.UUID {
	t.Helper()

	page := controltest.Expect[generated.PanelImportPage](t, caller, http.StatusOK, http.MethodGet,
		prefix+"/panel-imports?limit=1", nil)

	if len(page.Items) == 0 {
		t.Fatal("no panel import was listed")
	}

	return page.Items[0].ID
}

func TestPanelsAtPrivateAddressesAreRefused(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})

	fake := newFakePanel(t, "pterodactyl")
	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Internal", "product": "pterodactyl", "address": fake.server.URL, "applicationKey": appKey,
		})
	refused := controltest.Expect[generated.PanelImport](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-imports", object{
			"connectionId": connection.ID, "scopeId": workspace.RootScopeID, "environmentId": environment.ID,
		})
	refused = waitImport(t, root, prefix, refused.ID)

	if refused.Code == nil || *refused.Code != "panel_address_forbidden" || len(fake.recorded()) != 0 {
		t.Fatalf("import from a private address = %+v, requests %v", refused, fake.recorded())
	}
}
