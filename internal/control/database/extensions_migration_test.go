package database_test

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/databasetest"
)

// The extension migrations apply, undo and apply again, and the tables enforce workspace isolation and activation
// cascades.
func TestExtensionMigrationsMoveBothWays(t *testing.T) {
	const before, latest = 234, 250

	pool := databasetest.Open(t)

	files := fstest.MapFS{}
	entries, err := os.ReadDir("migrations")

	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range entries {
		number, _, _ := strings.Cut(entry.Name(), "_")
		version, err := strconv.Atoi(number)

		if err != nil {
			t.Fatal(err)
		}

		if version > latest {
			continue
		}

		content, err := os.ReadFile("migrations/" + entry.Name())

		if err != nil {
			t.Fatal(err)
		}

		files[entry.Name()] = &fstest.MapFile{Data: content}
	}

	connection := stdlib.OpenDBFromPool(pool)

	t.Cleanup(func() { _ = connection.Close() })

	provider, err := goose.NewProvider(goose.DialectPostgres, connection, files)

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

	exec := func(statement string, arguments ...any) {
		t.Helper()

		if _, err := pool.Exec(t.Context(), statement, arguments...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	tables := func() int {
		t.Helper()

		var count int

		const statement = `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'extension_%'`

		if err := pool.QueryRow(t.Context(), statement).Scan(&count); err != nil {
			t.Fatal(err)
		}

		return count
	}

	move(latest, true)

	if tables() != 18 {
		t.Fatalf("found %d extension tables", tables())
	}

	move(before, false)

	if tables() != 0 {
		t.Fatalf("the down step left %d extension tables", tables())
	}

	move(latest, true)

	if tables() != 18 {
		t.Fatalf("reapplying found %d extension tables", tables())
	}

	var enabled bool

	if err := pool.QueryRow(t.Context(), "SELECT enabled FROM extension_settings").Scan(&enabled); err != nil || !enabled {
		t.Fatalf("initial extension_settings enabled = %v, %v", enabled, err)
	}

	first, firstRoot := uuid.New(), uuid.New()
	second, secondRoot := uuid.New(), uuid.New()

	for _, item := range []struct {
		id, root uuid.UUID
		slug     string
	}{{first, firstRoot, "first"}, {second, secondRoot, "second"}} {
		exec(`WITH space AS (INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, $3, $3, $2))
			INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($2, $1, 'root', '', $3, ARRAY[$2::uuid])`,
			item.id, item.root, item.slug)
	}

	version := uuid.New()

	exec(`INSERT INTO extension_packages (id, publisher, name, kind) VALUES ('acme/status', 'acme', 'status', 'plugin')`)
	exec(`INSERT INTO extension_package_versions (id, package_id, version, digest, manifest, size_bytes, expanded_bytes,
		file_count, author_kind, author_name) VALUES ($1, 'acme/status', '1.0.0', $2, '{}', 10, 10, 1, 'user', 'Ada')`,
		version, strings.Repeat("a", 64))

	activation := uuid.New()

	// A scope from another workspace is refused.
	if _, err := pool.Exec(t.Context(), `INSERT INTO extension_activations (id, workspace_id, scope_id, package_id,
		version_id, state, created_by_kind, created_by_name) VALUES ($1, $2, $3, 'acme/status', $4, 'active', 'user', 'Ada')`,
		activation, first, secondRoot, version); err == nil {
		t.Fatal("an activation accepted a scope from another workspace")
	}

	exec(`INSERT INTO extension_activations (id, workspace_id, scope_id, package_id, version_id, state,
		created_by_kind, created_by_name) VALUES ($1, $2, $3, 'acme/status', $4, 'active', 'user', 'Ada')`,
		activation, first, firstRoot, version)
	exec(`INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value, state, requested_version_id,
		decided_by_kind, decided_by_name, decided_at)
		VALUES (gen_random_uuid(), $1, $2, 'permission', 'instance.read', 'approved', $3, 'user', 'Ada', now())`,
		first, activation, version)
	exec(`INSERT INTO extension_storage (workspace_id, package_id, scope_id, key, value, activation_id)
		VALUES ($1, 'acme/status', $2, 'counter', '\x01', $3)`, first, firstRoot, activation)
	schedule := uuid.New()

	exec(`INSERT INTO extension_schedules (id, workspace_id, activation_id, name, cron, time_zone, next_run_at)
		VALUES ($1, $2, $3, 'refresh', '*/5 * * * *', 'UTC', now())`, schedule, first, activation)
	exec(`INSERT INTO extension_schedule_occurrences (id, workspace_id, schedule_id, scheduled_for)
		VALUES (gen_random_uuid(), $1, $2, now())`, first, schedule)
	exec(`INSERT INTO extension_logs (workspace_id, activation_id, level, message) VALUES ($1, $2, 'info', 'ready')`,
		first, activation)
	exec(`INSERT INTO audits (id, actor_kind, actor_id, actor_name, owner_id, owner_name, action, outcome, resource_kind)
		VALUES ($1, 'plugin', $2, 'acme/status', $3, 'Ada', 'extension.requested', 'succeeded', 'extension')`,
		uuid.New(), activation, uuid.New())
	exec(`INSERT INTO audits (id, actor_kind, actor_id, actor_name, action, outcome, resource_kind)
		VALUES ($1, 'plugin', $2, 'acme/status', 'extension.scheduled', 'succeeded', 'extension')`,
		uuid.New(), activation)

	exec("DELETE FROM extension_activations WHERE id = $1", activation)

	var approvals, schedules, occurrences, logs, storage int

	const counts = `SELECT (SELECT count(*) FROM extension_approvals), (SELECT count(*) FROM extension_schedules),
		(SELECT count(*) FROM extension_schedule_occurrences), (SELECT count(*) FROM extension_logs),
		(SELECT count(*) FROM extension_storage WHERE activation_id IS NULL)`

	if err := pool.QueryRow(t.Context(), counts).Scan(&approvals, &schedules, &occurrences, &logs, &storage); err != nil {
		t.Fatal(err)
	}

	if approvals+schedules+occurrences+logs != 0 || storage != 1 {
		t.Fatalf("after removal: %d approvals, %d schedules, %d occurrences, %d logs, %d storage",
			approvals, schedules, occurrences, logs, storage)
	}

	move(before, false)

	if tables() != 0 {
		t.Fatalf("the down step left %d extension tables", tables())
	}

	move(latest, true)
}
