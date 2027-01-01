package access_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
)

type pluginWorld struct {
	t *testing.T

	pool *pgxpool.Pool

	workspace, root, group, application, sibling, environment, otherEnvironment uuid.UUID

	other, otherRoot uuid.UUID

	person, viewer, token, tokenOwner uuid.UUID

	activation uuid.UUID

	packageID string
}

func newPluginWorld(t *testing.T) *pluginWorld {
	t.Helper()

	world := &pluginWorld{
		t: t, pool: databasetest.Open(t), workspace: uuid.New(), root: uuid.New(), group: uuid.New(),
		application: uuid.New(), sibling: uuid.New(), environment: uuid.New(), otherEnvironment: uuid.New(),
		other: uuid.New(), otherRoot: uuid.New(), person: uuid.New(), viewer: uuid.New(), token: uuid.New(),
		tokenOwner: uuid.New(), activation: uuid.New(), packageID: "acme/status",
	}

	world.exec(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id)
		VALUES ($1, 'first', 'First', $2))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
		VALUES ($2, $1, 'root', '', 'First', ARRAY[$2::uuid])`, world.workspace, world.root)
	world.exec(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'group', 'team', 'Team', ARRAY[$3::uuid, $1::uuid])`,
		world.group, world.workspace, world.root)
	world.exec(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', 'app', 'App', ARRAY[$4::uuid, $3::uuid, $1::uuid])`,
		world.application, world.workspace, world.group, world.root)
	world.exec(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', 'sibling', 'Sibling', ARRAY[$3::uuid, $1::uuid])`,
		world.sibling, world.workspace, world.root)
	world.exec(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id)
		VALUES ($1, 'second', 'Second', $2))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
		VALUES ($2, $1, 'root', '', 'Second', ARRAY[$2::uuid])`, world.other, world.otherRoot)
	world.exec(`INSERT INTO environments (id, workspace_id, slug, name)
		VALUES ($1, $2, 'live', 'Live'), ($3, $2, 'staging', 'Staging')`,
		world.environment, world.workspace, world.otherEnvironment)

	for index, item := range []struct {
		id   uuid.UUID
		mail string
		name string
	}{
		{world.person, "admin@example.com", "Admin"},
		{world.viewer, "viewer@example.com", "Viewer"},
		{world.tokenOwner, "token@example.com", "Token Owner"},
	} {
		world.exec(`INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, $3, 'hash')`,
			item.id, item.mail, item.name)

		_ = index
	}

	for _, member := range []uuid.UUID{world.person, world.viewer, world.tokenOwner} {
		world.exec(`INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)`, world.workspace, member)
	}

	world.grant(world.person, "user", "admin", world.root, nil)
	world.grant(world.viewer, "user", "viewer", world.root, nil)
	world.grant(world.viewer, "user", "viewer", world.root, &world.environment)
	world.grant(world.tokenOwner, "user", "admin", world.root, nil)
	world.exec(`INSERT INTO tokens (id, workspace_id, name, owner_id, digest)
		VALUES ($1, $2, 'automation', $3, $4)`, world.token, world.workspace, world.tokenOwner, tokenDigest(world.token))
	world.grant(world.token, "token", "viewer", world.application, &world.environment)

	world.exec(`INSERT INTO extension_packages (id, publisher, name, kind) VALUES ($1, 'acme', 'status', 'plugin')`,
		world.packageID)

	version := uuid.New()
	world.exec(`INSERT INTO extension_package_versions (id, package_id, version, digest, manifest, size_bytes,
		expanded_bytes, file_count, author_kind, author_name)
		VALUES ($1, $2, '1.2.0', $3, '{}', 10, 10, 1, 'user', 'Admin')`,
		version, world.packageID, strings.Repeat("a", 64))
	world.exec(`INSERT INTO extension_activations (id, workspace_id, scope_id, package_id, version_id, state,
		created_by_kind, created_by_name) VALUES ($1, $2, $3, $4, $5, 'active', 'user', 'Admin')`,
		world.activation, world.workspace, world.root, world.packageID, version)

	for _, permission := range []string{
		string(access.ConfigRead), string(access.InstanceRead), string(access.InstanceControl),
		string(access.SecretReveal),
	} {
		world.approve(permission)
	}

	return world
}

func tokenDigest(id uuid.UUID) []byte {
	digest := make([]byte, 32)
	copy(digest, id[:])

	return digest
}

func (world *pluginWorld) exec(statement string, arguments ...any) {
	world.t.Helper()

	if _, err := world.pool.Exec(world.t.Context(), statement, arguments...); err != nil {
		world.t.Fatalf("%s: %v", statement, err)
	}
}

func (world *pluginWorld) grant(subject uuid.UUID, kind, role string, scope uuid.UUID, environment *uuid.UUID) {
	subjectColumn := "user_id"

	if kind == access.KindToken {
		subjectColumn = "token_id"
	}

	statement := `INSERT INTO grants (id, workspace_id, ` + subjectColumn + `, role, scope_id, environment_id)
		VALUES ($1, $2, $3, $4, $5, $6)`

	world.exec(statement, uuid.New(), world.workspace, subject, role, scope, environment)
}

func (world *pluginWorld) approve(permission string) uuid.UUID {
	id := uuid.New()

	world.exec(`INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value, state,
		requested_version_id, decided_by_kind, decided_by_name, decided_at)
		SELECT $1, a.workspace_id, a.id, 'permission', $2, 'approved', a.version_id, 'user', 'Admin', now()
		FROM extension_activations a WHERE a.id = $3`, id, permission, world.activation)

	return id
}

func (world *pluginWorld) plugin(caller *access.Principal) access.Principal {
	var value access.Principal

	if caller != nil {
		value = *caller
	}

	return access.NewPluginPrincipal(world.activation, world.packageID, "1.2.0", world.workspace, value)
}

func (world *pluginWorld) human(kind string, id uuid.UUID, name string, administrator bool) access.Principal {
	principal := access.Principal{Kind: kind, ID: id, Name: name, Administrator: administrator}

	if kind == access.KindToken {
		principal.Workspace = world.workspace
		principal.Owner = world.tokenOwner
		principal.OwnerName = "Token Owner"
	}

	return principal
}

func contains(permissions []access.Permission, wanted access.Permission) bool {
	return slices.Contains(permissions, wanted)
}

func TestPluginPrincipalHeldIntersectionAndWithdrawal(t *testing.T) {
	world := newPluginWorld(t)
	background := world.plugin(nil)

	if background.Kind != access.KindPlugin || background.ID != world.activation ||
		background.Activation != world.activation || background.Name != world.packageID ||
		background.Workspace != world.workspace || background.Caller != nil || background.Owner != uuid.Nil ||
		background.Administrator {
		t.Fatalf("background principal = %+v", background)
	}

	ctx := access.Attach(t.Context(), background)
	request := access.Request{Workspace: world.workspace, Scope: world.application, Environment: &world.environment}

	held, err := access.Held(ctx, world.pool, request)

	if err != nil {
		t.Fatal(err)
	}

	for _, permission := range []access.Permission{access.ConfigRead, access.InstanceRead, access.InstanceControl} {
		if !contains(held, permission) {
			t.Errorf("background plugin lacks %s: %v", permission, held)
		}
	}

	if contains(held, access.SecretReveal) {
		t.Errorf("a blocked permission was held: %v", held)
	}

	if err := access.Require(ctx, world.pool, access.Request{
		Workspace: world.workspace, Scope: world.application, Environment: &world.environment,
		Permission: access.InstanceControl,
	}); err != nil {
		t.Fatalf("background Require: %v", err)
	}

	if err := access.Anywhere(ctx, world.pool, world.other, access.ConfigRead); err == nil {
		t.Fatal("a plugin reached another workspace")
	}

	if err := access.Require(ctx, world.pool, access.Request{
		Workspace: world.other, Scope: world.otherRoot, Permission: access.ConfigRead,
	}); err == nil {
		t.Fatal("a plugin passed Require in another workspace")
	}

	admin := world.human(access.KindUser, world.person, "Admin", true)
	triggered := world.plugin(&admin)

	if triggered.Owner != world.person || triggered.OwnerName != "Admin" || triggered.Administrator {
		t.Fatalf("triggered principal = %+v", triggered)
	}

	if subject := access.Subject(access.Attach(t.Context(), triggered)); subject != world.person {
		t.Fatalf("Subject = %s, want the caller", subject)
	}

	// The admin person can approve everything, but the plugin only holds what it was approved for.
	adminCtx := access.Attach(t.Context(), admin)

	if held, err := access.Held(adminCtx, world.pool, request); err != nil || len(held) < 5 {
		t.Fatalf("admin held %v: %v", held, err)
	}

	if held, err := access.Held(access.Attach(t.Context(), triggered), world.pool, request); err != nil ||
		contains(held, access.SecretReveal) || !contains(held, access.ConfigRead) {
		t.Fatalf("triggered plugin held %v: %v", held, err)
	}

	// A viewer calling a plugin with more approved rights receives only the viewer's rights.
	viewer := world.human(access.KindUser, world.viewer, "Viewer", false)
	viewerCall := world.plugin(&viewer)
	viewerCtx := access.Attach(t.Context(), viewerCall)
	viewerHeld, err := access.Held(viewerCtx, world.pool, request)

	if err != nil {
		t.Fatal(err)
	}

	if !contains(viewerHeld, access.ConfigRead) || contains(viewerHeld, access.InstanceControl) {
		t.Fatalf("a viewer drove a plugin beyond the viewer's rights: %v", viewerHeld)
	}

	if err := access.Require(viewerCtx, world.pool, access.Request{
		Workspace: world.workspace, Scope: world.application, Environment: &world.environment,
		Permission: access.InstanceControl,
	}); err == nil {
		t.Fatal("a viewer drove a plugin with instance.control")
	}

	if err := access.Anywhere(viewerCtx, world.pool, world.workspace, access.InstanceControl); err == nil {
		t.Fatal("Anywhere allowed a viewer to drive instance.control through a plugin")
	}

	// A plugin with fewer rights than the person holds only its approval.
	world.exec(`UPDATE extension_approvals SET state = 'withdrawn'
		WHERE activation_id = $1 AND kind = 'permission' AND value = 'instance.read'`, world.activation)
	held, err = access.Held(access.Attach(t.Context(), background), world.pool, request)

	if err != nil || contains(held, access.InstanceRead) {
		t.Fatalf("a withdrawn approval remained held: %v, %v", held, err)
	}

	// A deactivated activation holds nothing.
	world.exec("UPDATE extension_activations SET state = 'disabled' WHERE id = $1", world.activation)
	held, err = access.Held(access.Attach(t.Context(), background), world.pool, request)

	if err != nil || len(held) != 0 {
		t.Fatalf("a disabled activation held %v: %v", held, err)
	}

	if err := access.Require(access.Attach(t.Context(), background), world.pool, access.Request{
		Workspace: world.workspace, Scope: world.application, Environment: &world.environment,
		Permission: access.ConfigRead,
	}); err == nil {
		t.Fatal("a disabled activation passed Require")
	}

	world.exec("UPDATE extension_activations SET state = 'active' WHERE id = $1", world.activation)
}

func TestPluginTokenCallerAndListFilters(t *testing.T) {
	world := newPluginWorld(t)
	token := world.human(access.KindToken, world.token, "automation", false)
	triggered := world.plugin(&token)
	ctx := access.Attach(t.Context(), triggered)

	live := access.Request{Workspace: world.workspace, Scope: world.application, Environment: &world.environment}
	held, err := access.Held(ctx, world.pool, live)

	if err != nil || !contains(held, access.InstanceRead) {
		t.Fatalf("token-driven plugin at its granted scope held %v: %v", held, err)
	}

	// The token's grant is limited to the application and the live environment.
	for _, request := range []access.Request{
		{Workspace: world.workspace, Scope: world.sibling, Environment: &world.environment},
		{Workspace: world.workspace, Scope: world.application, Environment: &world.otherEnvironment},
	} {
		held, err := access.Held(ctx, world.pool, request)

		if err != nil || contains(held, access.InstanceRead) {
			t.Fatalf("token-driven plugin escaped its grant at %+v: %v, %v", request, held, err)
		}
	}

	// List filters agree with direct checks over nested scopes.
	read := `SELECT s.id::text FROM scopes s WHERE s.workspace_id = $1 AND ` +
		access.ScopedClause(ctx, "s.id", "$2::uuid", 3) + ` ORDER BY s.id`
	rows, err := world.pool.Query(ctx, read, world.workspace, world.environment,
		access.Subject(ctx), access.Allowed(ctx, access.ConfigRead))

	if err != nil {
		t.Fatal(err)
	}

	visible, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(visible, []string{world.application.String()}) {
		t.Fatalf("list filter returned %v, want only the granted application", visible)
	}

	// A background plugin sees the scope its activation covers and nothing in another workspace.
	background := world.plugin(nil)
	backgroundCtx := access.Attach(t.Context(), background)
	scope := world.application

	world.exec(`UPDATE extension_activations SET scope_id = $2 WHERE id = $1`, world.activation, scope)
	backgroundRead := `SELECT s.id::text FROM scopes s WHERE s.workspace_id = $1 AND ` +
		access.ScopedClause(backgroundCtx, "s.id", "$2::uuid", 3) + ` ORDER BY s.id`
	rows, err = world.pool.Query(backgroundCtx, backgroundRead, world.workspace, world.environment,
		access.Subject(backgroundCtx), access.Allowed(backgroundCtx, access.ConfigRead))

	if err != nil {
		t.Fatal(err)
	}

	visible, err = pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(visible, []string{world.application.String()}) {
		t.Fatalf("background list filter returned %v", visible)
	}

	nameable := `SELECT s.id::text FROM scopes s WHERE s.workspace_id = $1 AND ` +
		access.ScopedVisible(backgroundCtx, "s", 2) + ` ORDER BY s.id`
	rows, err = world.pool.Query(backgroundCtx, nameable, world.workspace, access.Subject(backgroundCtx))

	if err != nil {
		t.Fatal(err)
	}

	visible, err = pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(visible, world.application.String()) || !slices.Contains(visible, world.root.String()) ||
		slices.Contains(visible, world.sibling.String()) {
		t.Fatalf("scoped visibility returned %v", visible)
	}
}

func TestPluginAuditAttribution(t *testing.T) {
	world := newPluginWorld(t)
	viewer := world.human(access.KindUser, world.viewer, "Viewer", false)
	triggered := world.plugin(&viewer)
	background := world.plugin(nil)

	record := audit.Record{Workspace: world.workspace, Action: "instance.read", Kind: "instance"}

	if err := database.Transact(t.Context(), world.pool, func(tx pgx.Tx) error {
		return audit.Write(access.Attach(t.Context(), triggered), tx, record)
	}); err != nil {
		t.Fatal(err)
	}

	if err := database.Transact(t.Context(), world.pool, func(tx pgx.Tx) error {
		return audit.Write(access.Attach(t.Context(), background), tx, record)
	}); err != nil {
		t.Fatal(err)
	}

	type stored struct {
		kind, name, details string
		ownerName           *string
		actor               *uuid.UUID
		owner               *uuid.UUID
	}

	read := `SELECT actor_kind, actor_id, actor_name, owner_id, owner_name, details::text
		FROM audits WHERE workspace_id = $1 AND action = 'instance.read' ORDER BY owner_id NULLS FIRST LIMIT 2`
	rows, err := world.pool.Query(t.Context(), read, world.workspace)

	if err != nil {
		t.Fatal(err)
	}

	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stored, error) {
		var item stored

		err := row.Scan(&item.kind, &item.actor, &item.name, &item.owner, &item.ownerName, &item.details)

		return item, err
	})

	if err != nil {
		t.Fatal(err)
	}

	if len(found) != 2 {
		t.Fatalf("found %d records", len(found))
	}

	first, second := found[0], found[1]

	if first.kind != access.KindPlugin || first.actor == nil || *first.actor != world.activation ||
		first.name != world.packageID || first.owner != nil || !strings.Contains(first.details, `"version": "1.2.0"`) ||
		strings.Contains(first.details, "callerKind") {
		t.Fatalf("background record = %+v", first)
	}

	if second.kind != access.KindPlugin || second.owner == nil || *second.owner != world.viewer ||
		second.ownerName == nil || *second.ownerName != "Viewer" ||
		!strings.Contains(second.details, `"callerKind": "user"`) ||
		!strings.Contains(second.details, `"packageId": "acme/status"`) ||
		!strings.Contains(second.details, `"activationId"`) {
		t.Fatalf("person-triggered record = %+v", second)
	}

}

func TestPluginBlockedPermissionRefusedByAnywhere(t *testing.T) {
	world := newPluginWorld(t)
	world.approve(string(access.AccessManage))
	admin := world.human(access.KindUser, world.person, "Admin", true)

	for _, principal := range []access.Principal{world.plugin(nil), world.plugin(&admin)} {
		ctx := access.Attach(t.Context(), principal)

		if err := access.Anywhere(ctx, world.pool, world.workspace, access.AccessManage); err == nil {
			t.Fatal("a plugin exercised a blocked permission through Anywhere")
		}
	}
}

func TestAuthorResolvesTriggeredPluginToCaller(t *testing.T) {
	activation := uuid.New()
	workspace := uuid.New()
	caller := access.Principal{Kind: access.KindToken, ID: uuid.New(), Owner: uuid.New(), Name: "Token"}

	triggered := access.Attach(t.Context(), access.NewPluginPrincipal(activation, "acme/status", "1.0.0", workspace, caller))

	if author := access.Author(triggered); author != caller {
		t.Fatalf("triggered author = %+v, want caller %+v", author, caller)
	}

	background := access.Attach(t.Context(), access.NewPluginPrincipal(activation, "acme/status", "1.0.0", workspace, access.Principal{}))

	if author := access.Author(background); author.Kind != access.KindPlugin || author.ID != activation {
		t.Fatalf("background author = %+v, want activation %s", author, activation)
	}
}
