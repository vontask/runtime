package backups

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
)

// BackupFilter narrows a backup list.
type BackupFilter struct {
	InstanceID *uuid.UUID

	ScopeID *uuid.UUID

	State *string

	Protected *bool

	Before *uuid.UUID

	Limit int
}

// ListBackups returns a page of backups the caller may read.
func (handler *Handler) listBackups(
	ctx context.Context,
	workspace uuid.UUID,
	filter BackupFilter,
) ([]*backupRow, *uuid.UUID, error) {
	if err := access.Anywhere(ctx, handler.pool, workspace, access.BackupRead); err != nil {
		return nil, nil, err
	}

	limit := filter.Limit

	if limit <= 0 || limit > 200 {
		limit = 50
	}

	statement := `
		SELECT ` + backupColumns + ` FROM backups b
		JOIN scopes app ON app.workspace_id = b.workspace_id AND app.id = b.application_id
		WHERE b.workspace_id = $3 AND ($4::uuid IS NULL OR b.id < $4)
			AND ($5::uuid IS NULL OR b.instance_id = $5)
			AND ($6::text IS NULL OR b.state = $6)
			AND ($7::boolean IS NULL OR b.protected = $7)
			AND ($8::uuid IS NULL OR EXISTS (
				SELECT 1 FROM scopes target
				WHERE target.workspace_id = b.workspace_id AND target.id = $8
					AND (target.kind = 'root' OR app.id = target.id OR target.id = ANY (app.lineage))))
			AND ` + access.ScopedClause(ctx, "b.application_id", "b.environment_id", 1) + `
		ORDER BY b.id DESC LIMIT $9`

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.BackupRead)

	found, err := collect(
		ctx, handler.pool, scanBackup, statement, subject, roles, workspace, filter.Before, filter.InstanceID,
		filter.State, filter.Protected, filter.ScopeID, limit+1,
	)

	if err != nil {
		return nil, nil, err
	}

	var next *uuid.UUID

	if len(found) > limit {
		found = found[:limit]
		last := found[len(found)-1].ID
		next = &last
	}

	return found, next, nil
}

func (handler *Handler) getBackup(ctx context.Context, workspace, id uuid.UUID) (*backupRow, error) {
	found, err := findBackup(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return nil, err
	}

	if err := requireBackup(ctx, handler.pool, found, access.BackupRead); err != nil {
		return nil, err
	}

	return found, nil
}

// Summary is the overview of a scope, an instance, or the whole workspace.
type Summary struct {
	Instances int64 `json:"instances"`

	Covered int64 `json:"covered"`

	WithoutBackup int64 `json:"withoutBackup"`

	Available int64 `json:"available"`

	Failed int64 `json:"failed"`

	InProgress int64 `json:"inProgress"`

	Protected int64 `json:"protected"`

	StorageBytes int64 `json:"storageBytes"`
}

func (handler *Handler) overview(
	ctx context.Context,
	workspace uuid.UUID,
	instanceID *uuid.UUID,
	scopeID *uuid.UUID,
) (*Summary, error) {
	if err := access.Anywhere(ctx, handler.pool, workspace, access.BackupRead); err != nil {
		return nil, err
	}

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.BackupRead)

	statement := `
		WITH visible_instances AS (
			SELECT i.id, i.application_id, i.environment_id
			FROM instances i
			JOIN scopes app ON app.workspace_id = i.workspace_id AND app.id = i.application_id
			WHERE i.workspace_id = $1 AND i.removed_at IS NULL
				AND ($4::uuid IS NULL OR i.id = $4)
				AND ($5::uuid IS NULL OR EXISTS (
					SELECT 1 FROM scopes target
					WHERE target.workspace_id = i.workspace_id AND target.id = $5
						AND (target.kind = 'root' OR app.id = target.id OR target.id = ANY (app.lineage))))
				AND ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 2) + `
		), visible_backups AS (
			SELECT b.* FROM backups b
			JOIN visible_instances vi ON vi.id = b.instance_id
			WHERE b.workspace_id = $1 AND ` + access.ScopedClause(ctx, "b.application_id", "b.environment_id", 2) + `
		)
		SELECT
			(SELECT count(*) FROM visible_instances),
			(SELECT count(DISTINCT instance_id) FROM visible_backups WHERE state = 'available'),
			(SELECT count(*) FROM visible_backups WHERE state = 'available'),
			(SELECT count(*) FROM visible_backups WHERE state = 'failed'),
			(SELECT count(*) FROM visible_backups WHERE state IN ('creating', 'uploading', 'verifying')),
			(SELECT count(*) FROM visible_backups WHERE protected),
			(SELECT coalesce(sum(coalesce(archive_size, 0) + coalesce(manifest_size, 0)), 0)
				FROM visible_backups WHERE state = 'available')`

	var summary Summary

	err := handler.pool.QueryRow(
		ctx, statement, workspace, subject, roles, instanceID, scopeID,
	).Scan(
		&summary.Instances, &summary.Covered, &summary.Available, &summary.Failed, &summary.InProgress,
		&summary.Protected, &summary.StorageBytes,
	)

	if err != nil {
		return nil, fmt.Errorf("summarise backups: %w", err)
	}

	summary.WithoutBackup = max(summary.Instances-summary.Covered, 0)

	return &summary, nil
}

// EffectivePolicy describes one policy reaching an instance, for the instance's detail view.
type EffectivePolicy struct {
	ID uuid.UUID `json:"id"`

	Name string `json:"name"`

	ScopeID *uuid.UUID `json:"scopeId,omitempty"`

	InstanceID *uuid.UUID `json:"instanceId,omitempty"`

	RetentionDays int `json:"retentionDays"`

	RetentionCount int `json:"retentionCount"`

	Exclude []string `json:"exclude"`

	Protect bool `json:"protect"`
}

func (handler *Handler) effectiveInstancePolicies(
	ctx context.Context,
	workspace, instanceID uuid.UUID,
) ([]EffectivePolicy, bool, error) {
	info, err := loadInstance(ctx, handler.pool, workspace, instanceID)

	if err != nil {
		return nil, false, err
	}

	if err := requireInstance(ctx, handler.pool, workspace, info, access.BackupRead); err != nil {
		return nil, false, err
	}

	now := time.Now()
	policies, err := applicable(ctx, handler.pool, workspace, info, now)

	if err != nil {
		return nil, false, err
	}

	out := make([]EffectivePolicy, 0, len(policies))

	for _, policy := range policies {
		out = append(out, EffectivePolicy{
			ID: policy.ID, Name: policy.Name, ScopeID: policy.Scope, InstanceID: policy.Instance,
			RetentionDays: policy.RetentionDays, RetentionCount: policy.RetentionCount,
			Exclude: policy.Exclude, Protect: policy.Protect,
		})
	}

	// Also report whether an exemption exists so the dashboard can distinguish a policy that does not reach the
	// instance from one excused for it.
	var excused bool

	if err := handler.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM backup_policy_exemptions e
			WHERE e.workspace_id = $1 AND e.instance_id = $2 AND (e.ends_at IS NULL OR e.ends_at > now()))`,
		workspace, instanceID,
	).Scan(&excused); err != nil {
		return nil, false, err
	}

	return out, excused, nil
}

var _ = pgx.ErrNoRows
var _ = fault.Missing
