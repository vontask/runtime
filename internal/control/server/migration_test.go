package server_test

import (
	"os"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// openMigrations returns a function that moves a database to another version.
func openMigrations(t *testing.T, pool *pgxpool.Pool) func(version int64, up bool) {
	t.Helper()

	connection := stdlib.OpenDBFromPool(pool)

	t.Cleanup(func() { _ = connection.Close() })

	provider, err := goose.NewProvider(goose.DialectPostgres, connection, os.DirFS("../database/migrations"))

	if err != nil {
		t.Fatal(err)
	}

	return func(version int64, up bool) {
		t.Helper()

		if up {
			_, err = provider.UpTo(t.Context(), version)
		} else {
			_, err = provider.DownTo(t.Context(), version)
		}

		pool.Reset()

		if err != nil {
			t.Fatalf("move to %d: %v", version, err)
		}
	}
}

// Downgrading keeps built-in grants, drops what the older version cannot represent, and never widens access.
func TestAccessMigrationsMoveBothWays(t *testing.T) {
	const before, after = 60, 71

	pool := databasetest.Open(t)
	move := openMigrations(t, pool)

	run := func(statement string, arguments ...any) {
		t.Helper()

		if _, err := pool.Exec(t.Context(), statement, arguments...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	list := func(statement string) []string {
		t.Helper()

		rows, err := pool.Query(t.Context(), statement)

		if err != nil {
			t.Fatal(err)
		}

		found, err := pgx.CollectRows(rows, pgx.RowTo[string])

		if err != nil {
			t.Fatal(err)
		}

		return found
	}

	move(before, false)

	user, space, root := uuid.New(), uuid.New(), uuid.New()

	run("INSERT INTO users (id, email, name, password_hash) VALUES ($1, 'ada@example.com', 'Ada', 'hash')", user)
	run(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, 'main', 'Main', $2))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($2, $1, 'root', '', 'Main', ARRAY[$2::uuid])`,
		space, root)
	run("INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)", space, user)
	run(`INSERT INTO grants (id, workspace_id, user_id, role, scope_id)
		SELECT gen_random_uuid(), $1, $2, role, $3 FROM unnest(ARRAY['admin', 'viewer']) AS role`, space, user, root)

	move(after, true)

	const authorities = "SELECT array_to_string(authority, ',') FROM grants ORDER BY 1"

	if found := list(authorities); !slices.Equal(found, []string{"admin", "viewer"}) {
		t.Fatalf("existing grants became %v", found)
	}

	role, issuer, mapping, guest := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	run("INSERT INTO users (id, email, name) VALUES ($1, 'eve@example.com', 'Eve')", guest)
	run("INSERT INTO roles (id, workspace_id, name, permissions) VALUES ($1, $2, 'Reader', '{config.read}')", role, space)
	run(`INSERT INTO identity_providers (id, name, issuer, client_id, groups_claim)
		VALUES ($1, 'Directory', 'https://id.example.com', 'runtime', 'groups')`, issuer)
	run(`INSERT INTO group_mappings (id, workspace_id, provider_id, group_name, role, scope_id)
		VALUES ($1, $2, $3, 'staff', 'admin', $4)`, mapping, space, issuer, root)
	run("INSERT INTO members (workspace_id, user_id, provider_id) VALUES ($1, $2, $3)", space, guest, issuer)
	run(`INSERT INTO grants (id, workspace_id, user_id, role, scope_id, mapping_id)
		VALUES (gen_random_uuid(), $1, $2, 'admin', $3, $4)`, space, guest, root, mapping)
	run(`INSERT INTO grants (id, workspace_id, user_id, role, role_id, scope_id)
		VALUES (gen_random_uuid(), $1, $2, 'custom', $3, $4)`, space, user, role, root)
	run(`INSERT INTO tokens (id, workspace_id, name, owner_id, digest, networks)
		SELECT gen_random_uuid(), $1, name, $2, sha256(name::bytea), networks::cidr[]
		FROM (VALUES ('free', '{}'), ('limited', '{192.0.2.0/24}')) AS item (name, networks)`, space, user)

	move(before, false)

	if found := list("SELECT u.name || ' ' || role FROM grants g JOIN users u ON u.id = g.user_id ORDER BY 1"); !slices.Equal(
		found, []string{"Ada admin", "Ada viewer"},
	) {
		t.Fatalf("grants after the downgrade: %v", found)
	}

	if found := list("SELECT name FROM tokens WHERE revoked_at IS NULL"); !slices.Equal(found, []string{"free"}) {
		t.Fatalf("a token that lost its networks still works: %v", found)
	}

	if found := list("SELECT password_hash FROM users WHERE name = 'Eve'"); !slices.Equal(found, []string{""}) {
		t.Fatalf("an account without a password has %v", found)
	}

	move(after, true)
}

// Upgrading records nothing about earlier moves, so old revisions use the tree of the upgrade. Downgrading loses the
// recorded homes in the same way but keeps every revision.
func TestScopeMoveMigrationKeepsRevisions(t *testing.T) {
	const before = 147

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	move := openMigrations(t, control.Pool)
	left := addScope(t, root, prefix, workspace.RootScopeID, "group", "left").ID
	right := addScope(t, root, prefix, workspace.RootScopeID, "group", "right").ID
	application := addScope(t, root, prefix, left, "application", "app").ID
	environment := addEnvironment(t, root, prefix, "live").ID
	draft := create[generated.Draft](t, root, prefix+"/drafts", object{"title": "First"}).ID.String()

	for name, scope := range map[string]uuid.UUID{"left": left, "right": right} {
		succeed(t, root, 200, put, prefix+"/drafts/"+draft+"/changes", object{
			"scopeId": scope, "kind": "file", "path": "name.txt", "file": object{"text": name},
		})
	}

	succeed(t, root, 201, post, prefix+"/drafts/"+draft+"/publish", object{})

	digest := func(revision string) string {
		return read[generated.Effective](t, root, prefix+"/applications/"+application.String()+"/effective?environmentId="+
			environment.String()+"&revision="+revision).Digest
	}

	relocate := func(parent uuid.UUID) {
		succeed(t, root, 200, patch, prefix+"/scopes/"+application.String(), object{"parentId": parent})
	}

	inLeft := digest("1")

	relocate(right)

	inRight := digest("2")

	if digest("1") != inLeft || inLeft == inRight {
		t.Fatal("the move is not recorded")
	}

	move(before, false)
	// The server needs the current schema.
	move(goose.MaxVersion, true)

	if digest("1") != inRight || digest("2") != inRight {
		t.Error("revisions without a recorded move do not use the tree of the upgrade")
	}

	relocate(left)

	if digest("1") != inRight || digest("2") != inRight || digest("3") != inLeft {
		t.Error("a move after the upgrade changed earlier revisions")
	}

	if found := read[generated.RevisionPage](t, root, prefix+"/revisions").Items; len(found) != 2 {
		t.Errorf("listed %d revisions", len(found))
	}
}

func TestSecretPermissionMigration(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	move := openMigrations(t, control.Pool)

	member, id := addMember(t, control, root, prefix, "reader")
	role := create[generated.RoleDefinition](t, root, prefix+"/roles", object{
		"name": "Reader", "permissions": []string{"secret.read", "secret.reveal", "config.read", "policy.manage"},
	})
	award := grant(id, "user", "custom", workspace.RootScopeID, nil)

	award["roleId"] = role.ID

	create[generated.Grant](t, root, prefix+"/grants", award)
	// The server needs the current schema, so it stores the grant before the older one returns.
	move(189, false)
	move(goose.MaxVersion, true)

	permissions := read[generated.Principal](t, member, "/me").Workspaces[0].Grants[0].Permissions

	if !slices.Contains(permissions, "secret.use") || slices.Contains(permissions, "secret.declassify") {
		t.Fatal("the grant must retain reference access without gaining declassification")
	}

	policy := create[generated.Policy](t, root, prefix+"/policies", object{
		"kind": "protected", "scopeId": workspace.RootScopeID, "path": "private",
		"settings": object{"mandatory": true, "approvals": 0, "separateAuthors": false, "separatePublisher": false},
	})

	refuse(t, member, "forbidden", remove, prefix+"/policies/"+policy.ID.String(), nil)
	succeed(t, root, 204, remove, prefix+"/policies/"+policy.ID.String(), nil)
}

// The older version knows neither loop nor detection policies. Its other policies must survive with their history.
func TestLoopPolicyMigrationMovesBothWays(t *testing.T) {
	const before = 149

	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	move := openMigrations(t, control.Pool)

	for _, kind := range []string{"publication", "loop", "detection"} {
		settings := object{"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false}

		switch kind {
		case "loop":
			settings["loop"] = object{}
		case "detection":
			settings["detection"] = object{"intake": "warn"}
		}

		succeed(t, root, 201, post, prefix+"/policies", object{
			"kind": kind, "scopeId": workspace.RootScopeID, "settings": settings,
		})
	}

	move(before, false)
	// The server needs the current schema.
	move(goose.MaxVersion, true)

	var policies, versions int

	const count = "SELECT (SELECT count(*) FROM policies), (SELECT count(*) FROM policy_versions)"

	if err := control.Pool.QueryRow(t.Context(), count).Scan(&policies, &versions); err != nil {
		t.Fatal(err)
	}

	if policies != 1 || versions != 1 {
		t.Fatalf("%d policies with %d versions remain", policies, versions)
	}
}
