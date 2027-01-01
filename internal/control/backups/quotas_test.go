package backups

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/databasetest"
)

func TestBackupCompletionFailsWhenBytesExceedQuota(t *testing.T) {
	pool := databasetest.Open(t)
	ctx := t.Context()
	workspace, root, app, env, instance := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, 'space', 'Space', $2)", []any{workspace, root}},
		{"INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($1, $2, 'root', '', 'Space', ARRAY[$1::uuid])", []any{root, workspace}},
		{"INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage) VALUES ($1, $2, $3, 'application', 'app', 'App', ARRAY[$3::uuid, $1::uuid])", []any{app, workspace, root}},
		{"INSERT INTO environments (id, workspace_id, slug, name) VALUES ($1, $2, 'live', 'Live')", []any{env, workspace}},
		{"INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider) VALUES ($1, $2, $3, $4, 1, 'docker')", []any{uuid.New(), workspace, app, env}},
		{"INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider) VALUES ($1, $2, $3, $4, 0, 'app-0', 'docker')", []any{instance, workspace, app, env}},
		{"INSERT INTO quotas (id, workspace_id, scope_id, resource, limit_amount, author_kind, author_name) VALUES ($1, $2, $3, 'backup_bytes', 50, 'user', 'Operator')", []any{uuid.New(), workspace, root}},
	} {
		if _, err := tx.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("%s: %v", statement.sql, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	backup := uuid.New()
	author := uuid.New()
	_, err = pool.Exec(ctx, `
		INSERT INTO backups (id, workspace_id, instance_id, application_id, environment_id, state, archive_digest,
			archive_size, archive_profile, archive_key, manifest_digest, manifest_size, manifest_profile, manifest_key,
			author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, 'available', $6, 30, 'local', 'archive', $7, 30, 'local', 'manifest',
			'user', $8, 'Alice')`,
		backup, workspace, instance, app, env, strings.Repeat("a", 64), strings.Repeat("b", 64), author)
	if err != nil {
		t.Fatal(err)
	}

	// Only an available backup of Runtime must have its objects when somebody moves the storage.
	required := func() (count int) {
		t.Helper()

		err := pool.QueryRow(
			ctx, "SELECT count(key) + 0 * coalesce(sum(size), 0)::bigint FROM ("+Holding.Live+") AS held", "local",
		).Scan(&count)
		if err != nil {
			t.Fatal(err)
		}

		return count
	}

	if count := required(); count != 2 {
		t.Errorf("an available backup requires %d objects, want its archive and its list", count)
	}

	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	err = recordBackupCompletion(ctx, tx, backupCompletion{
		workspace: workspace, id: backup, instance: instance, application: app, environment: env,
		archiveSize: pointer(int64(30)), manifestSize: pointer(int64(30)), digest: strings.Repeat("b", 64),
		author: access.Principal{Kind: "user", ID: author, Name: "Alice", Workspace: workspace},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if count := required(); count != 0 {
		t.Errorf("a failed backup still requires %d objects", count)
	}

	var state, code string
	if err := pool.QueryRow(ctx, "SELECT state, code FROM backups WHERE id = $1", backup).Scan(&state, &code); err != nil {
		t.Fatal(err)
	}

	if state != "failed" || code != "quota_exceeded" {
		t.Fatalf("backup is %s %q, want failed quota_exceeded", state, code)
	}

	var auditCode string
	if err := pool.QueryRow(ctx, `
		SELECT code FROM audits
		WHERE workspace_id = $1 AND action = 'backup.failed' AND resource_id = $2`, workspace, backup,
	).Scan(&auditCode); err != nil {
		t.Fatal(err)
	}

	if auditCode != "quota_exceeded" {
		t.Fatalf("audit code = %q", auditCode)
	}
}

func pointer[Value any](value Value) *Value {
	return &value
}
