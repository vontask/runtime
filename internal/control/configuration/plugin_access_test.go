package configuration

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/databasetest"
)

type pluginAccessWorld struct {
	t *testing.T

	pool *pgxpool.Pool

	workspace, root, first, second, person, activation uuid.UUID

	packageID string
}

func newPluginAccessWorld(t *testing.T) *pluginAccessWorld {
	t.Helper()

	world := &pluginAccessWorld{
		t: t, pool: databasetest.Open(t), workspace: uuid.New(), root: uuid.New(), first: uuid.New(),
		second: uuid.New(), person: uuid.New(), activation: uuid.New(), packageID: "acme/status",
	}

	world.exec(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id)
		VALUES ($1, 'first', 'First', $2))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
		VALUES ($2, $1, 'root', '', 'First', ARRAY[$2::uuid])`, world.workspace, world.root)
	world.exec(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', 'one', 'One', ARRAY[$3::uuid, $1::uuid])`,
		world.first, world.workspace, world.root)
	world.exec(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', 'two', 'Two', ARRAY[$3::uuid, $1::uuid])`,
		world.second, world.workspace, world.root)
	world.exec(`INSERT INTO users (id, email, name, password_hash) VALUES ($1, 'admin@example.com', 'Admin', 'hash')`,
		world.person)
	world.exec(`INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)`, world.workspace, world.person)
	world.exec(`INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES ($1, $2, $3, 'admin', $4)`,
		uuid.New(), world.workspace, world.person, world.root)
	world.exec(`INSERT INTO extension_packages (id, publisher, name, kind) VALUES ($1, 'acme', 'status', 'plugin')`,
		world.packageID)

	version := uuid.New()
	world.exec(`INSERT INTO extension_package_versions (id, package_id, version, digest, manifest, size_bytes,
		expanded_bytes, file_count, author_kind, author_name)
		VALUES ($1, $2, '1.2.0', $3, '{}', 10, 10, 1, 'user', 'Admin')`,
		version, world.packageID, strings.Repeat("a", 64))
	world.exec(`INSERT INTO extension_activations (id, workspace_id, scope_id, package_id, version_id, state,
		created_by_kind, created_by_name) VALUES ($1, $2, $3, $4, $5, 'active', 'user', 'Admin')`,
		world.activation, world.workspace, world.first, world.packageID, version)
	world.exec(`INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value, state,
		requested_version_id, decided_by_kind, decided_by_name, decided_at)
		SELECT $1, a.workspace_id, a.id, 'permission', 'config.read', 'approved', a.version_id, 'user', 'Admin', now()
		FROM extension_activations a WHERE a.id = $2`, uuid.New(), world.activation)

	return world
}

func (world *pluginAccessWorld) exec(statement string, arguments ...any) {
	world.t.Helper()

	if _, err := world.pool.Exec(world.t.Context(), statement, arguments...); err != nil {
		world.t.Fatalf("%s: %v", statement, err)
	}
}

func (world *pluginAccessWorld) plugin(caller *access.Principal) access.Principal {
	var value access.Principal

	if caller != nil {
		value = *caller
	}

	return access.NewPluginPrincipal(world.activation, world.packageID, "1.2.0", world.workspace, value)
}

func (world *pluginAccessWorld) setApproval(state string) {
	world.exec(`UPDATE extension_approvals SET state = $2 WHERE activation_id = $1 AND kind = 'permission'`,
		world.activation, state)
}

func (world *pluginAccessWorld) readableTemplate(ctx context.Context, scope uuid.UUID) bool {
	world.t.Helper()

	statement := `SELECT EXISTS (SELECT 1 FROM (SELECT $1::uuid AS scope_id, $2::uuid AS workspace_id) t
		WHERE ` + ReadableTemplate(ctx, 3) + `)`

	var visible bool

	if err := world.pool.QueryRow(
		ctx, statement, scope, world.workspace, access.Subject(ctx), access.Allowed(ctx, access.ConfigRead),
	).Scan(&visible); err != nil {
		world.t.Fatal(err)
	}

	return visible
}

func (world *pluginAccessWorld) readableEntry(
	ctx context.Context,
	scope uuid.UUID,
	include []uuid.UUID,
) bool {
	world.t.Helper()

	statement := `SELECT EXISTS (SELECT 1 FROM
		(SELECT $1::uuid AS scope_id, NULL::uuid AS environment_id, $2::uuid AS workspace_id) e
		CROSS JOIN (SELECT $3::uuid[] AS include, '{}'::uuid[] AS exclude) x
		WHERE ` + readableEntry(ctx, 4) + `)`

	var visible bool

	if err := world.pool.QueryRow(
		ctx, statement, scope, world.workspace, include, access.Subject(ctx),
		access.Allowed(ctx, access.ConfigRead),
	).Scan(&visible); err != nil {
		world.t.Fatal(err)
	}

	return visible
}

func TestPluginTemplateAndEntryReadsRespectApprovalScope(t *testing.T) {
	world := newPluginAccessWorld(t)
	admin := access.Principal{Kind: access.KindUser, ID: world.person, Name: "Admin", Administrator: true}
	triggered := access.Attach(t.Context(), world.plugin(&admin))
	background := access.Attach(t.Context(), world.plugin(nil))
	first, second := []uuid.UUID{world.first}, []uuid.UUID{world.second}

	if !world.readableTemplate(triggered, world.first) {
		t.Fatal("a triggered plugin could not read an approved template inside its activation scope")
	}

	if world.readableTemplate(triggered, world.second) {
		t.Fatal("a triggered plugin read a template outside its approval and activation scope")
	}

	if !world.readableTemplate(background, world.first) || world.readableTemplate(background, world.second) {
		t.Fatal("a background plugin escaped its approved template scope")
	}

	if !world.readableEntry(triggered, world.root, first) || world.readableEntry(triggered, world.root, second) {
		t.Fatal("a triggered plugin escaped its approved entry scope")
	}

	if !world.readableEntry(background, world.root, first) || world.readableEntry(background, world.root, second) {
		t.Fatal("a background plugin escaped its approved entry scope")
	}

	world.setApproval("withdrawn")

	if world.readableTemplate(triggered, world.first) || world.readableEntry(triggered, world.root, first) {
		t.Fatal("a plugin read a template or entry after its approval was withdrawn")
	}
}
