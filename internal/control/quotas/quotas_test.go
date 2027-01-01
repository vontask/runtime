package quotas_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/quotas"
)

type site struct {
	pool        *pgxpool.Pool
	workspace   uuid.UUID
	root        uuid.UUID
	app         uuid.UUID
	environment uuid.UUID
	instance    uuid.UUID
	alice       uuid.UUID
	bob         uuid.UUID
	token       uuid.UUID
	tokenValue  string
}

func seed(t *testing.T) *site {
	t.Helper()

	pool := databasetest.Open(t)
	found := &site{
		pool: pool, workspace: uuid.New(), root: uuid.New(), app: uuid.New(),
		environment: uuid.New(), instance: uuid.New(), alice: uuid.New(), bob: uuid.New(), token: uuid.New(),
		tokenValue: strings.Repeat("t", 24),
	}

	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, "INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, $2, $3, $4)",
		found.workspace, "space", "Space", found.root)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
		VALUES ($1, $2, 'root', '', 'Space', ARRAY[$1::uuid])`,
		found.root, found.workspace)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', 'app', 'App', ARRAY[$3::uuid, $1::uuid])`,
		found.app, found.workspace, found.root)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO environments (id, workspace_id, slug, name) VALUES ($1, $2, 'live', 'Live')`,
		found.environment, found.workspace)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
		VALUES ($1, $2, $3, $4, 1, 'docker')`,
		uuid.New(), found.workspace, found.app, found.environment)
	if err != nil {
		t.Fatal(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
		VALUES ($1, $2, $3, $4, 0, 'app-0', 'docker')`,
		found.instance, found.workspace, found.app, found.environment)
	if err != nil {
		t.Fatal(err)
	}

	for index, id := range []uuid.UUID{found.alice, found.bob} {
		_, err = tx.Exec(ctx, "INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, $3, 'x')",
			id, "user"+string(rune('a'+index))+"@example.com", "User")
		if err != nil {
			t.Fatal(err)
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO tokens (id, workspace_id, name, owner_id, digest) VALUES ($1, $2, 'ci', $3, $4)`,
		found.token, found.workspace, found.alice, []byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	return found
}

func (found *site) quota(t *testing.T, scope uuid.UUID, kind string, principal *uuid.UUID, resource quotas.Resource, limit int64) uuid.UUID {
	t.Helper()

	id := uuid.New()
	var pointer *string
	if kind != "" {
		pointer = &kind
	}

	_, err := found.pool.Exec(t.Context(), `
		INSERT INTO quotas (id, workspace_id, scope_id, principal_kind, principal_id, resource, limit_amount,
			author_kind, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'user', 'Operator')`,
		id, found.workspace, scope, pointer, principal, resource, limit)
	if err != nil {
		t.Fatal(err)
	}

	return id
}

func (found *site) group(t *testing.T, parent uuid.UUID, ownerKind string, owner uuid.UUID, slug string) uuid.UUID {
	t.Helper()

	group := uuid.New()
	_, err := found.pool.Exec(t.Context(), `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage, creator_kind, creator_id)
		SELECT $1::uuid, $2::uuid, $3::uuid, 'group', $4, $4, parent.lineage || ARRAY[$1::uuid], $5, $6
		FROM scopes parent WHERE parent.id = $3`,
		group, found.workspace, parent, slug, ownerKind, owner)
	if err != nil {
		t.Fatal(err)
	}

	return group
}

func user(kind string, id uuid.UUID) context.Context {
	return access.Attach(context.Background(), access.Principal{Kind: kind, ID: id, Name: "Name"})
}

func exceeded(t *testing.T, err error, resource quotas.Resource, limit int64, used int64, scope uuid.UUID) {
	t.Helper()

	if !quotas.IsExceeded(err) {
		t.Fatalf("error = %v, want quota_exceeded", err)
	}

	var failure *fault.Error
	if !errors.As(err, &failure) {
		t.Fatalf("error %v is not a fault", err)
	}

	if failure.Code != "quota_exceeded" || failure.Status != 409 {
		t.Fatalf("failure = %+v", failure)
	}

	details := failure.Details
	if details["resource"] != string(resource) || details["limit"] != limit || details["used"] != used ||
		details["scopeId"] != scope {
		t.Fatalf("details = %#v, want resource %s limit %d used %d scope %s", details, resource, limit, used, scope)
	}
}

func TestCheckCombinesInheritedAndPrincipalQuotas(t *testing.T) {
	found := seed(t)
	group := found.group(t, found.root, "user", found.bob, "team")

	found.quota(t, found.root, "", nil, quotas.ResourceGroups, 6)
	found.quota(t, group, "user", &found.alice, quotas.ResourceGroups, 2)
	found.quota(t, group, "token", &found.token, quotas.ResourceGroups, 1)

	// Bob is not limited by Alice's principal quotas.
	if err := quotas.Check(user(access.KindUser, found.bob), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: group, Amount: 1,
	}); err != nil {
		t.Fatalf("Bob was limited by Alice's quota: %v", err)
	}

	found.group(t, group, "user", found.alice, "one")
	found.group(t, group, "user", found.alice, "two")

	// Three groups now count at the root (team, one, two); 3 + 1 fits the root limit of 6.
	if err := quotas.Check(user(access.KindUser, found.bob), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: group, Amount: 1,
	}); err != nil {
		t.Fatalf("root had room: %v", err)
	}

	// Alice's two groups exhaust her group quota of 2.
	exceeded(t, quotas.Check(user(access.KindUser, found.alice), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: group, Amount: 1,
	}), quotas.ResourceGroups, 2, 2, group)

	// Alice's token counts against Alice's user quota too, and its own quota of 1 is an additional cap.
	exceeded(t, quotas.Check(user(access.KindToken, found.token), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: group, Amount: 1,
	}), quotas.ResourceGroups, 2, 2, group)

	// A token quota applies only to that token. Bob's own token has no token quota and is unaffected.
	second := uuid.New()
	_, err := found.pool.Exec(t.Context(), `
		INSERT INTO tokens (id, workspace_id, name, owner_id, digest) VALUES ($1, $2, 'second', $3, $4)`,
		second, found.workspace, found.alice, []byte(strings.Repeat("m", 32)))
	if err != nil {
		t.Fatal(err)
	}

	// Alice's second token shares the exhausted user quota, but not the first token's stricter cap.
	exceeded(t, quotas.Check(user(access.KindToken, second), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: group, Amount: 1,
	}), quotas.ResourceGroups, 2, 2, group)

	// Usage counts only the scope's own subtree for the group quota.
	other := found.group(t, found.root, "user", found.bob, "other")
	if err := quotas.Check(user(access.KindUser, found.alice), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: other, Amount: 1,
	}); err != nil {
		t.Fatalf("group quota leaked into a sibling scope: %v", err)
	}
}

func TestCheckTokenQuotaOnlyAppliesToItsToken(t *testing.T) {
	found := seed(t)
	found.quota(t, found.root, "token", &found.token, quotas.ResourceGroups, 0)

	// Alice's session is not limited by a quota on her token.
	if err := quotas.Check(user(access.KindUser, found.alice), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}); err != nil {
		t.Fatalf("token quota reached its owner's session: %v", err)
	}

	exceeded(t, quotas.Check(user(access.KindToken, found.token), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}), quotas.ResourceGroups, 0, 0, found.root)
}

func TestCheckConcurrentRequestsTakeOneLastSlot(t *testing.T) {
	found := seed(t)
	found.quota(t, found.root, "", nil, quotas.ResourceGroups, 1)
	ctx := user(access.KindUser, found.bob)

	start := make(chan struct{})
	results := make(chan error, 2)

	var wait sync.WaitGroup

	for index := range 2 {
		wait.Add(1)

		go func() {
			defer wait.Done()

			<-start

			tx, err := found.pool.Begin(ctx)
			if err != nil {
				results <- err
				return
			}

			defer func() { _ = tx.Rollback(ctx) }()

			if err := quotas.Check(ctx, tx, quotas.Request{
				Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
			}); err != nil {
				results <- err
				return
			}

			// Hold the quota row long enough for the other request to wait on it.
			time.Sleep(150 * time.Millisecond)

			id := uuid.New()
			_, err = tx.Exec(ctx, `
				INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage, creator_kind, creator_id)
				VALUES ($1, $2, $3, 'group', $4, $4, ARRAY[$3::uuid, $1::uuid], 'user', $5)`,
				id, found.workspace, found.root, "g"+string(rune('a'+index)), found.bob)
			if err != nil {
				results <- err
				return
			}

			results <- tx.Commit(ctx)
		}()
	}

	close(start)
	wait.Wait()
	close(results)

	succeeded, refused := 0, 0

	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case quotas.IsExceeded(err):
			refused++
		default:
			t.Fatal(err)
		}
	}

	if succeeded != 1 || refused != 1 {
		t.Fatalf("results: %d succeeded, %d refused, want 1 and 1", succeeded, refused)
	}
}

func TestBackupBytesReserveRestoresAndReleaseFailures(t *testing.T) {
	found := seed(t)
	found.quota(t, found.root, "", nil, quotas.ResourceBackupBytes, 100)
	found.quota(t, found.root, "", nil, quotas.ResourceBackups, 1)

	backup := uuid.New()
	digest := strings.Repeat("a", 64)

	_, err := found.pool.Exec(t.Context(), `
		INSERT INTO backups (id, workspace_id, instance_id, application_id, environment_id, state,
			archive_digest, archive_size, archive_profile, archive_key, manifest_digest, manifest_size,
			manifest_profile, manifest_key, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, 'available', $6, 60, 'local', 'archive', $7, 40, 'local', 'manifest',
			'user', $8, 'Alice')`,
		backup, found.workspace, found.instance, found.app, found.environment, digest, strings.Repeat("b", 64),
		found.alice)
	if err != nil {
		t.Fatal(err)
	}

	check := func(ctx context.Context, amount int64) error {
		return quotas.Check(ctx, found.pool, quotas.Request{
			Workspace: found.workspace, Resource: quotas.ResourceBackupBytes, Scope: found.app, Amount: amount,
		})
	}

	alice := user(access.KindUser, found.alice)

	// The available backup already uses all 100 bytes.
	exceeded(t, check(alice, 1), quotas.ResourceBackupBytes, 100, 100, found.root)

	// A backup count of one is full while the backup is not failed.
	exceeded(t, quotas.Check(alice, found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceBackups, Scope: found.app, Amount: 1,
	}), quotas.ResourceBackups, 1, 1, found.root)

	// A restore reserves the archive and manifest bytes until it ends.
	restore := uuid.New()
	_, err = found.pool.Exec(t.Context(), `
		INSERT INTO backup_restores (id, workspace_id, backup_id, instance_id, application_id, environment_id,
			state, author_kind, author_id, author_name, size)
		VALUES ($1, $2, $3, $4, $5, $6, 'staging', 'user', $7, 'Alice', 100)`,
		restore, found.workspace, backup, found.instance, found.app, found.environment, found.alice)
	if err != nil {
		t.Fatal(err)
	}

	exceeded(t, check(alice, 0), quotas.ResourceBackupBytes, 100, 200, found.root)

	// An accepted restore counts until the machine has deleted the replaced data.
	for _, kept := range []bool{true, false} {
		_, err = found.pool.Exec(
			t.Context(), "UPDATE backup_restores SET state = 'accepted', kept = $2 WHERE id = $1", restore, kept,
		)

		if err != nil {
			t.Fatal(err)
		}

		if kept {
			exceeded(t, check(alice, 0), quotas.ResourceBackupBytes, 100, 200, found.root)
		} else if err := check(alice, 0); err != nil {
			t.Fatalf("deleted data still reserved bytes: %v", err)
		}
	}

	// A failed restore releases its reservation.
	_, err = found.pool.Exec(t.Context(), "UPDATE backup_restores SET state = 'failed' WHERE id = $1", restore)
	if err != nil {
		t.Fatal(err)
	}

	if err := check(alice, 0); err != nil {
		t.Fatalf("failed restore still reserved bytes: %v", err)
	}

	// A failed backup releases both its bytes and its count.
	_, err = found.pool.Exec(t.Context(), "UPDATE backups SET state = 'failed', code = 'quota_exceeded' WHERE id = $1", backup)
	if err != nil {
		t.Fatal(err)
	}

	if err := check(alice, 100); err != nil {
		t.Fatalf("failed backup still consumed bytes: %v", err)
	}

	if err := quotas.Check(alice, found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceBackups, Scope: found.app, Amount: 1,
	}); err != nil {
		t.Fatalf("failed backup still consumed its count: %v", err)
	}

	// Deleting the record releases its bytes.
	_, err = found.pool.Exec(t.Context(), "DELETE FROM backups WHERE id = $1", backup)
	if err != nil {
		t.Fatal(err)
	}

	if err := check(alice, 100); err != nil {
		t.Fatalf("deleted backup still consumed bytes: %v", err)
	}
}

func TestPluginCreationCountsAgainstCallerQuota(t *testing.T) {
	found := seed(t)
	found.quota(t, found.root, "user", &found.alice, quotas.ResourceGroups, 1)
	caller := access.Principal{Kind: access.KindUser, ID: found.alice, Name: "Alice"}
	plugin := access.NewPluginPrincipal(uuid.New(), "acme/status", "1.0.0", found.workspace, caller)
	ctx := access.Attach(t.Context(), plugin)
	author := access.Author(ctx)

	if author.Kind != access.KindUser || author.ID != found.alice {
		t.Fatalf("plugin author = %+v, want caller", author)
	}

	_, err := found.pool.Exec(t.Context(), `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage, creator_kind, creator_id)
		SELECT $1::uuid, $2::uuid, $3::uuid, 'group', 'made', 'made', parent.lineage || ARRAY[$1::uuid], $4, $5
		FROM scopes parent WHERE parent.id = $3`,
		uuid.New(), found.workspace, found.root, author.Kind, author.ID)

	if err != nil {
		t.Fatal(err)
	}

	exceeded(t, quotas.Check(user(access.KindUser, found.alice), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}), quotas.ResourceGroups, 1, 1, found.root)
}

func TestSystemPrincipalIsExemptFromQuotas(t *testing.T) {
	found := seed(t)
	found.quota(t, found.root, "", nil, quotas.ResourceGroups, 0)

	system := access.Attach(context.Background(), access.System)
	if err := quotas.Check(system, found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}); err != nil {
		t.Fatalf("system actor was limited: %v", err)
	}

	agent := access.Attach(context.Background(), access.Principal{Kind: access.KindAgent, Name: "agent"})
	if err := quotas.Check(agent, found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}); err != nil {
		t.Fatalf("agent was limited: %v", err)
	}

	exceeded(t, quotas.Check(user(access.KindUser, found.alice), found.pool, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}), quotas.ResourceGroups, 0, 0, found.root)
}

func TestCheckUsesTransactionVisibility(t *testing.T) {
	found := seed(t)
	found.quota(t, found.root, "", nil, quotas.ResourceGroups, 1)
	ctx := user(access.KindUser, found.bob)

	tx, err := found.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(ctx) }()

	if err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
	}); err != nil {
		t.Fatalf("first slot should fit: %v", err)
	}

	// Without inserting a row, the same transaction still sees the slot as free; the second request in another
	// transaction waits on the row lock.
	other, err := found.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = other.Rollback(ctx) }()

	done := make(chan error, 1)

	go func() {
		done <- quotas.Check(ctx, other, quotas.Request{
			Workspace: found.workspace, Resource: quotas.ResourceGroups, Scope: found.root, Amount: 1,
		})
	}()

	select {
	case err := <-done:
		t.Fatalf("second transaction did not wait for the quota lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	id := uuid.New()
	_, err = tx.Exec(ctx, `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage, creator_kind, creator_id)
		VALUES ($1, $2, $3, 'group', 'one', 'one', ARRAY[$3::uuid, $1::uuid], 'user', $4)`,
		id, found.workspace, found.root, found.bob)
	if err != nil {
		t.Fatal(err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := <-done; !quotas.IsExceeded(err) {
		t.Fatalf("second transaction error = %v, want quota_exceeded", err)
	}
}
