package dispatch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

func (state *callState) storageLimit(ctx context.Context) (int64, error) {
	approved, err := state.approvalsFor(ctx)
	if err != nil {
		return 0, coded(abi.CodeUnavailable, "storage approvals could not be read")
	}

	if !approved.HasStorage || approved.Storage <= 0 {
		return 0, coded(abi.CodePermissionDenied, "storage is not approved for this activation")
	}

	return approved.Storage, nil
}

func validStorageKey(key string) bool {
	return len(key) > 0 && len(key) <= maxStorageKeyBytes
}

func storageLock(workspace, packageID, scope string) int64 {
	sum := sha256.Sum256([]byte(workspace + "|" + packageID + "|" + scope))

	return int64(binary.BigEndian.Uint64(sum[:8]))
}

func (state *callState) storageGet(ctx context.Context, key string) ([]byte, bool, error) {
	if _, err := state.storageLimit(ctx); err != nil {
		return nil, false, err
	}

	if !validStorageKey(key) {
		return nil, false, coded(abi.CodeInvalidRequest, "storage key is not valid")
	}

	const query = `
		SELECT value FROM extension_storage
		WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3 AND key = $4`

	var value []byte
	err := state.service.pool.QueryRow(
		ctx, query, state.act.Workspace, state.act.PackageID, state.act.Scope, key,
	).Scan(&value)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("read extension storage: %w", err)
	}

	return append([]byte(nil), value...), true, nil
}

func (state *callState) storagePut(
	ctx context.Context,
	key string,
	value []byte,
	condition host.StorageCondition,
) error {
	limit, err := state.storageLimit(ctx)
	if err != nil {
		return err
	}

	if !validStorageKey(key) {
		return coded(abi.CodeInvalidRequest, "storage key is not valid")
	}

	if condition.IfAbsent && condition.HasMatch {
		return coded(abi.CodeInvalidRequest, "a conditional write cannot require both absence and a matching value")
	}

	if len(value) > maxStoredValueBytes {
		return coded(abi.CodeLimitExceeded, "the stored value exceeds the per-key limit")
	}

	tx, err := state.service.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin storage write: %w", err)
	}

	defer func() { _ = tx.Rollback(ctx) }()

	lock := storageLock(state.act.Workspace.String(), state.act.PackageID, state.act.Scope.String())

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lock); err != nil {
		return fmt.Errorf("lock extension storage: %w", err)
	}

	const read = `
		SELECT value FROM extension_storage
		WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3 AND key = $4`

	var existing []byte
	err = tx.QueryRow(ctx, read, state.act.Workspace, state.act.PackageID, state.act.Scope, key).Scan(&existing)
	found := err == nil

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read extension storage: %w", err)
	}

	if condition.IfAbsent && found {
		return coded(abi.CodeConflict, "storage key already exists")
	}

	if condition.HasMatch && (!found || !bytes.Equal(existing, condition.IfMatch)) {
		return coded(abi.CodeConflict, "storage value does not match the expected value")
	}

	const total = `
		SELECT coalesce(sum(size_bytes), 0) FROM extension_storage
		WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3 AND key <> $4`

	var used int64
	if err := tx.QueryRow(
		ctx, total, state.act.Workspace, state.act.PackageID, state.act.Scope, key,
	).Scan(&used); err != nil {
		return fmt.Errorf("count extension storage: %w", err)
	}

	if used+int64(len(value)) > limit {
		return coded(abi.CodeLimitExceeded, "the activation storage limit would be exceeded")
	}

	const upsert = `
		INSERT INTO extension_storage (workspace_id, package_id, scope_id, key, value, activation_id, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, now())
		ON CONFLICT (workspace_id, package_id, scope_id, key) DO UPDATE
		SET value = EXCLUDED.value, activation_id = EXCLUDED.activation_id, updated_at = now()`

	if _, err := tx.Exec(
		ctx, upsert, state.act.Workspace, state.act.PackageID, state.act.Scope, key, value, state.act.ID,
	); err != nil {
		return fmt.Errorf("write extension storage: %w", err)
	}

	return tx.Commit(ctx)
}

func (state *callState) storageDelete(ctx context.Context, key string) error {
	if _, err := state.storageLimit(ctx); err != nil {
		return err
	}

	if !validStorageKey(key) {
		return coded(abi.CodeInvalidRequest, "storage key is not valid")
	}

	const statement = `
		DELETE FROM extension_storage
		WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3 AND key = $4`

	if _, err := state.service.pool.Exec(
		ctx, statement, state.act.Workspace, state.act.PackageID, state.act.Scope, key,
	); err != nil {
		return fmt.Errorf("delete extension storage: %w", err)
	}

	return nil
}

func (state *callState) storageListPage(
	ctx context.Context,
	prefix string,
	after string,
	limit int,
) ([]string, string, error) {
	if _, err := state.storageLimit(ctx); err != nil {
		return nil, "", err
	}

	if len(prefix) > maxStorageKeyBytes || len(after) > maxStorageKeyBytes {
		return nil, "", coded(abi.CodeInvalidRequest, "storage prefix or cursor is too long")
	}

	if limit <= 0 {
		limit = defaultStorageLimit
	}

	if limit > maxStorageListLimit {
		limit = maxStorageListLimit
	}

	const query = `
		SELECT key FROM extension_storage
		WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3
			AND key > $4 AND left(key, length($5)) = $5
		ORDER BY key LIMIT $6`

	rows, err := state.service.pool.Query(
		ctx, query, state.act.Workspace, state.act.PackageID, state.act.Scope, after, prefix, limit+1,
	)
	if err != nil {
		return nil, "", fmt.Errorf("list extension storage: %w", err)
	}

	defer rows.Close()

	keys := make([]string, 0, limit)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, "", fmt.Errorf("list extension storage: %w", err)
		}

		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("list extension storage: %w", err)
	}

	if len(keys) <= limit {
		return keys, "", nil
	}

	next := keys[limit-1]

	return keys[:limit], next, nil
}
