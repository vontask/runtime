package server_test

import (
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/databasetest"
)

// Existing grants keep exactly their effect, and an older server afterwards knows nothing of what was only included.
func TestGroupsMigrationMovesBothWays(t *testing.T) {
	const before, after = 148, 149

	pool := databasetest.Open(t)
	connection := stdlib.OpenDBFromPool(pool)

	t.Cleanup(func() { _ = connection.Close() })

	provider, err := goose.NewProvider(goose.DialectPostgres, connection, os.DirFS("../database/migrations"))

	if err != nil {
		t.Fatal(err)
	}

	move := func(version int64, up bool) {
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

	var ids [9]uuid.UUID

	for index := range ids {
		ids[index] = uuid.New()
	}

	user, space, root, group, near, far, live, custom, narrow := ids[0], ids[1], ids[2], ids[3], ids[4], ids[5], ids[6],
		ids[7], ids[8]
	instances := []uuid.UUID{uuid.New(), uuid.New()}

	run("INSERT INTO users (id, email, name, password_hash) VALUES ($1, 'ada@example.com', 'Ada', 'hash')", user)
	run(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, 'main', 'Main', $2))
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($2, $1, 'root', '', 'Main', ARRAY[$2::uuid])`,
		space, root)
	run("INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)", space, user)
	run("INSERT INTO environments (id, workspace_id, slug, name) VALUES ($1, $2, 'live', 'Live')", live, space)

	for name, scope := range map[string]uuid.UUID{"group": group, "far": far} {
		kind := map[string]string{"group": "group", "far": "application"}[name]

		run(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
			VALUES ($1, $2, $3, $4, $5, $5, $6)`, scope, space, root, kind, name, []uuid.UUID{root, scope})
	}

	run(`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', 'near', 'near', $4)`, near, space, group, []uuid.UUID{root, group, near})

	for index, application := range []uuid.UUID{near, far} {
		run(`INSERT INTO targets (id, workspace_id, application_id, environment_id, provider, replicas)
			VALUES ($1, $2, $3, $4, 'docker', 0)`, uuid.New(), space, application, live)
		run(`INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
			VALUES ($1, $2, $3, $4, 0, $5, 'docker')`, instances[index], space, application, live, fmt.Sprint(index))
	}

	run("INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES ($1, $2, $3, 'operator', $4)",
		uuid.New(), space, user, group)

	state := func() []string {
		return list("SELECT g::text FROM (SELECT id, role, scope_id, environment_id, authority FROM grants) g")
	}
	reached := func() []string {
		return list("SELECT instance_id::text FROM instance_authority WHERE state = 'approved' ORDER BY 1")
	}
	older := state()

	move(after, true)

	if !slices.Equal(state(), older) || !slices.Equal(list("SELECT included FROM grants"), []string{"none"}) ||
		!slices.Equal(reached(), []string{instances[0].String()}) {
		t.Fatalf("the grant became %v and reaches %v", state(), reached())
	}

	// An inclusion under the old grant gives nothing either.
	run("INSERT INTO scope_inclusions (workspace_id, group_id, member_id) VALUES ($1, $2, $3)", space, group, far)
	run("SELECT settle_group_access($1, ARRAY[$2::uuid], false)", space, group)

	if len(reached()) != 1 {
		t.Fatal("an existing grant reached something that was only included")
	}

	run("INSERT INTO grants (id, workspace_id, user_id, role, scope_id, included) VALUES ($1, $2, $3, 'viewer', $4, 'automatic')",
		uuid.New(), space, user, group)
	run("SELECT settle_group_access($1, ARRAY[$2::uuid], true)", space, group)
	run("INSERT INTO instance_grants (id, workspace_id, instance_id, user_id, role) VALUES ($1, $2, $3, $4, 'operator')",
		uuid.New(), space, instances[1], user)
	run("INSERT INTO group_rules (group_id, workspace_id, providers) VALUES ($1, $2, '{docker}')", group, space)
	run("INSERT INTO included_instances (workspace_id, group_id, instance_id) VALUES ($1, $2, $3)", space, group, instances[1])
	run(`INSERT INTO roles (id, workspace_id, name, permissions)
		VALUES ($1, $3, 'Both', '{config.read,group.manage}'), ($2, $3, 'One', '{group.manage}')`, custom, narrow, space)
	run(`INSERT INTO bulk_operations (id, workspace_id, action, batch_size, parallel, failure_limit, selection, incomplete,
			author_kind, author_id, author_name)
		VALUES ($1, $2, 'stop', 1, 1, 0, '{}', false, 'user', $3, 'Ada')`, uuid.New(), space, user)

	if len(reached()) != 4 {
		t.Fatalf("the grants reach %v", reached())
	}

	move(before, false)

	if len(state()) != 2 {
		t.Errorf("the grants are %v", state())
	}

	roles := list("SELECT array_to_string(permissions, ',') FROM roles ORDER BY name")

	if !slices.Equal(roles, []string{"config.read", "group.manage"}) {
		t.Errorf("the roles are %v", roles)
	}

	move(after, true)

	if len(reached()) != 2 || len(list("SELECT member_id::text FROM scope_inclusions")) != 0 {
		t.Errorf("something that was only included came back: %v", reached())
	}
}
