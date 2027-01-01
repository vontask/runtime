package backups

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
)

// CreateBackupInput describes one manual backup.
type CreateBackupInput struct {
	Label *string `json:"label,omitempty"`

	Exclude []string `json:"exclude,omitempty"`

	Volumes []string `json:"volumes,omitempty"`

	Protect bool `json:"protect"`

	Source string `json:"source,omitempty"`

	// The fields below are set by scheduled occurrences and workflow backup steps, never by an API caller.
	policyID *uuid.UUID

	scheduleID *uuid.UUID

	scheduledFor *time.Time

	idempotencyKey *string

	// The batch whose item this backup belongs to. The item records the backup in the same transaction.
	batchID *uuid.UUID
}

func (handler *Handler) createBackup(
	ctx context.Context,
	workspace uuid.UUID,
	instanceID uuid.UUID,
	input CreateBackupInput,
) (*backupRow, error) {
	info, err := loadInstance(ctx, handler.pool, workspace, instanceID)

	if err != nil {
		return nil, err
	}

	if err := requireInstance(ctx, handler.pool, workspace, info, access.BackupCreate); err != nil {
		return nil, err
	}

	if input.idempotencyKey != nil && *input.idempotencyKey != "" {
		existing, err := findBackupByKey(ctx, handler.pool, workspace, *input.idempotencyKey)

		if err != nil {
			return nil, err
		}

		if existing != nil {
			return existing, nil
		}
	}

	if input.policyID != nil && input.scheduledFor != nil {
		existing, err := findBackupByOccurrence(
			ctx, handler.pool, workspace, *input.policyID, instanceID, *input.scheduledFor,
		)

		if err != nil {
			return nil, err
		}

		if existing != nil {
			return existing, nil
		}
	}

	if err := fleet.CheckHeld(ctx, handler.pool, workspace, instanceID, handler.now()); err != nil {
		return nil, err
	}

	if err := handler.backupAllowed(ctx, workspace, instanceID); err != nil {
		return nil, err
	}

	if info.Removed {
		return nil, fault.Conflict("instance_removing", "The instance is being removed.")
	}

	if info.Agent == nil {
		return nil, fault.Conflict("instance_unplaced", "The instance has not been placed on an agent yet.")
	}

	if err := handler.checkOpenBackups(ctx, workspace, instanceID); err != nil {
		return nil, err
	}

	policies, err := applicable(ctx, handler.pool, workspace, info, time.Now())

	if err != nil {
		return nil, err
	}

	if input.policyID != nil {
		found := false

		for _, policy := range policies {
			if policy.ID == *input.policyID {
				found = true

				break
			}
		}

		if !found {
			return nil, fault.Conflict("policy_inactive", "The policy no longer applies to this instance.")
		}
	}

	settings := settingsFor(policies)

	if input.policyID != nil {
		override := *input.policyID
		settings.PolicyID = &override
	}

	excludes := uniqueStrings(append(normaliseExcludes(input.Exclude), settings.Exclude...))
	volumes, err := normaliseVolumes(input.Volumes)

	if err != nil {
		return nil, err
	}

	protect := input.Protect || settings.Protect
	source := input.Source

	if source == "" {
		source = "manual"
	}

	place, err := handler.place(ctx, "")

	if err != nil {
		return nil, err
	}

	if handler.core == nil {
		return nil, fault.Unavailable("transfer_unavailable", "Transfers are not available.", nil)
	}

	author := access.Current(ctx)
	id, err := uuid.NewV7()

	if err != nil {
		return nil, err
	}

	var created *backupRow

	inserted := false

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockInstanceTarget(ctx, tx, instanceID); err != nil {
			return err
		}

		if err := fleet.CheckHeld(ctx, tx, workspace, instanceID, handler.now()); err != nil {
			return err
		}

		if err := quotas.Check(ctx, tx, quotas.Request{
			Workspace: workspace, Resource: quotas.ResourceBackups, Scope: info.Application, Amount: 1,
		}); err != nil {
			return err
		}

		if err := quotas.Check(ctx, tx, quotas.Request{
			Workspace: workspace, Resource: quotas.ResourceBackupBytes, Scope: info.Application, Amount: 1,
		}); err != nil {
			return err
		}

		const insert = `
			INSERT INTO backups (id, workspace_id, instance_id, application_id, environment_id, policy_id, source,
				owner, label, volumes, protected, state, running, author_kind, author_id, author_name,
				idempotency_key, schedule_id, scheduled_for)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'runtime', $8, $9, $10, 'creating', $11, $12, $13, $14, $15, $16,
				$17)
			ON CONFLICT DO NOTHING`

		tag, err := tx.Exec(ctx, insert,
			id, workspace, instanceID, info.Application, info.Environment, settings.PolicyID, source,
			input.Label, volumes, protect, info.Running, author.Kind, author.ID, author.Name,
			input.idempotencyKey, input.scheduleID, input.scheduledFor,
		)

		if err != nil {
			return err
		}

		if tag.RowsAffected() == 0 {
			created, err = findExistingBackup(ctx, tx, workspace, instanceID, input)

			return err
		}

		inserted = true

		if input.batchID != nil {
			if err := linkItem(ctx, tx, workspace, *input.batchID, instanceID, "backup_id", id); err != nil {
				return err
			}
		}

		var archiveKey string

		begun, err := handler.core.Begin(ctx, tx, transfers.Draft{
			Workspace: workspace, Purpose: purpose, Class: 3, Profile: place.Profile,
			Source: transfers.End{
				Kind: transfers.KindAgent, Scope: info.Application, Environment: &info.Environment,
				Permission: access.BackupCreate, Agent: *info.Agent, Instance: info.ID, Placement: info.Placement,
				Details: transfers.Details{Path: ".", Archive: true, Exclude: excludes, Volumes: volumes},
			},
			Target: transfers.End{Kind: transfers.KindObject, Details: transfers.Details{Path: "archive.tar.gz"}},
			Key: func(transfer uuid.UUID) string {
				archiveKey = place.Key(workspace, "archive", transfer.String())

				return archiveKey
			},
		})

		if err != nil {
			return err
		}

		update := `
			UPDATE backups SET archive_transfer_id = $2, archive_profile = $3, archive_key = $4, updated_at = now()
			WHERE workspace_id = $1 AND id = $5`

		if _, err := tx.Exec(ctx, update, workspace, begun.ID, place.Profile, archiveKey, id); err != nil {
			return err
		}

		created, err = findBackup(ctx, tx, workspace, id, false)

		if err != nil {
			return err
		}

		if err := handler.appendChanged(ctx, tx, workspace, "backup.changed", id, info.Application, &info.Environment); err != nil {
			return err
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.created", Kind: "backup", Resource: id, Scope: info.Application,
			Environment: &info.Environment,
			Details: map[string]any{
				"instanceId": instanceID, "source": source, "running": info.Running, "protected": protect,
				"transferId": begun.ID, "exclude": excludes, "volumes": volumes,
			},
		}

		if settings.PolicyID != nil {
			record.Details["policyId"] = *settings.PolicyID
		}

		if input.scheduleID != nil {
			record.Details["scheduleId"] = *input.scheduleID
		}

		if input.scheduledFor != nil {
			record.Details["scheduledFor"] = input.scheduledFor.UTC()
		}

		return audit.Write(ctx, tx, record)
	})

	if err != nil {
		return nil, err
	}

	if inserted {
		handler.wake()
	}

	return created, nil
}

func findBackupByKey(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	key string,
) (*backupRow, error) {
	const statement = "SELECT " + backupColumns + ` FROM backups b
		WHERE b.workspace_id = $1 AND b.idempotency_key = $2`

	found, err := collect(ctx, source, scanBackup, statement, workspace, key)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, nil
	}

	return found[0], nil
}

func findBackupByOccurrence(
	ctx context.Context,
	source database.Source,
	workspace, policy, instance uuid.UUID,
	scheduledFor time.Time,
) (*backupRow, error) {
	const statement = "SELECT " + backupColumns + ` FROM backups b
		WHERE b.workspace_id = $1 AND b.policy_id = $2 AND b.instance_id = $3 AND b.scheduled_for = $4`

	found, err := collect(ctx, source, scanBackup, statement, workspace, policy, instance, scheduledFor)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, nil
	}

	return found[0], nil
}

func findExistingBackup(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
	input CreateBackupInput,
) (*backupRow, error) {
	if input.idempotencyKey != nil && *input.idempotencyKey != "" {
		found, err := findBackupByKey(ctx, source, workspace, *input.idempotencyKey)

		if err != nil {
			return nil, err
		}

		if found != nil {
			return found, nil
		}
	}

	if input.policyID != nil && input.scheduledFor != nil {
		found, err := findBackupByOccurrence(ctx, source, workspace, *input.policyID, instance, *input.scheduledFor)

		if err != nil {
			return nil, err
		}

		if found != nil {
			return found, nil
		}
	}

	return nil, fault.Conflict("backup_duplicate", "The backup occurrence already exists.")
}

func (handler *Handler) backupAllowed(ctx context.Context, workspace, instance uuid.UUID) error {
	// Reserve the right to limit concurrent unfinished backups per workspace.
	const query = "SELECT count(*) FROM backups WHERE workspace_id = $1 AND state IN ('creating', 'uploading', 'verifying')"

	var open int

	if err := handler.pool.QueryRow(ctx, query, workspace).Scan(&open); err != nil {
		return err
	}

	if open >= 100 {
		return fault.New(http.StatusTooManyRequests, "backup_limit", "This workspace has too many unfinished backups.").
			Detailed(map[string]any{"limit": 100})
	}

	return nil
}

func (handler *Handler) checkOpenBackups(ctx context.Context, workspace, instance uuid.UUID) error {
	const query = `SELECT EXISTS (SELECT 1 FROM backups WHERE workspace_id = $1 AND instance_id = $2
		AND state IN ('creating', 'uploading', 'verifying'))`

	var exists bool

	if err := handler.pool.QueryRow(ctx, query, workspace, instance).Scan(&exists); err != nil {
		return err
	}

	if exists {
		return fault.Conflict("backup_in_progress", "This instance already has a backup in progress.")
	}

	return nil
}

func (handler *Handler) deleteBackupAuthorised(ctx context.Context, workspace, id uuid.UUID, reason string) error {
	return handler.removeBackup(ctx, workspace, id, reason, true)
}

func (handler *Handler) removeBackup(
	ctx context.Context,
	workspace, id uuid.UUID,
	reason string,
	authorise bool,
) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		backup, err := findBackup(ctx, tx, workspace, id, true)

		if err != nil {
			return err
		}

		if authorise {
			if err := requireBackup(ctx, tx, backup, access.BackupDelete); err != nil {
				return err
			}
		}

		if backup.Protected {
			return fault.Conflict("backup_protected", "The backup is protected. Remove its protection first.")
		}

		var inUse bool

		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM backup_restores WHERE workspace_id = $1 AND backup_id = $2
				AND state IN ('staging', 'manifest', 'queued', 'restoring', 'restored', 'accepting'))`,
			workspace, id,
		).Scan(&inUse); err != nil {
			return err
		}

		if inUse {
			return fault.Conflict("backup_in_use", "A restore of this backup is still in progress or waiting for acceptance.")
		}

		for _, transfer := range []*uuid.UUID{backup.ArchiveTransfer, backup.ManifestTransfer} {
			if transfer == nil || backup.Owner == "external" {
				continue
			}

			current, err := transfers.Lock(ctx, tx, workspace, *transfer)

			if err != nil {
				if isCode(err, "not_found") {
					continue
				}

				return err
			}

			if !current.Ended() && !current.Succeeded() {
				if err := transfers.Cancel(ctx, tx, current); err != nil {
					return err
				}
			}
		}

		// An external record only refers to the panel's archive. Runtime owns neither the original archive nor a
		// generated manifest until a handover has made its own copies in the backups purpose.
		if backup.Owner != "external" {
			for _, object := range []struct {
				profile *string
				key     *string
			}{
				{backup.ArchiveProfile, backup.ArchiveKey},
				{backup.ManifestProfile, backup.ManifestKey},
			} {
				if object.profile == nil || object.key == nil {
					continue
				}

				place, err := handler.place(ctx, *object.profile)

				if err != nil {
					var failure *fault.Error

					if errors.As(err, &failure) && (failure.Code == "storage_missing" || failure.Status == http.StatusServiceUnavailable) {
						return err
					}

					return err
				}

				if err := place.Discard(ctx, *object.key); err != nil && !errors.Is(err, asset.ErrMissing) {
					return storageUnavailable(err)
				}
			}
		}

		if _, err := tx.Exec(ctx, "DELETE FROM backups WHERE workspace_id = $1 AND id = $2", workspace, id); err != nil {
			return err
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.deleted", Kind: "backup", Resource: id, Scope: backup.Application,
			Environment: &backup.Environment,
			Details:     map[string]any{"instanceId": backup.Instance, "reason": reason, "owner": backup.Owner},
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.changed", id, backup.Application, &backup.Environment)
	})
}

func (handler *Handler) setProtection(
	ctx context.Context,
	workspace, id uuid.UUID,
	protected bool,
) (*backupRow, error) {
	var updated *backupRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		backup, err := findBackup(ctx, tx, workspace, id, true)

		if err != nil {
			return err
		}

		if err := requireBackup(ctx, tx, backup, access.BackupDelete); err != nil {
			return err
		}

		author := access.Current(ctx)
		action := "backup.unprotected"

		if protected {
			action = "backup.protected"
		}

		if backup.Protected == protected {
			updated = backup

			return nil
		}

		_, err = tx.Exec(ctx, `
			UPDATE backups SET protected = $2, protected_at = CASE WHEN $2 THEN now() END,
				protected_by_name = CASE WHEN $2 THEN $3 END, updated_at = now()
			WHERE workspace_id = $1 AND id = $4`,
			workspace, protected, author.Name, id,
		)

		if err != nil {
			return err
		}

		updated, err = findBackup(ctx, tx, workspace, id, false)

		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: action, Kind: "backup", Resource: id, Scope: backup.Application,
			Environment: &backup.Environment, Details: map[string]any{"instanceId": backup.Instance},
		}); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.changed", id, backup.Application, &backup.Environment)
	})

	return updated, err
}

// restoreRow is one restore request.
type restoreRow struct {
	ID uuid.UUID

	Workspace uuid.UUID

	BackupID uuid.UUID

	Instance uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	ArchiveTransfer *uuid.UUID

	ManifestTransfer *uuid.UUID

	Operation *uuid.UUID

	State string

	Code *string

	Running bool

	AuthorKind string

	AuthorID uuid.UUID

	AuthorName string

	CreatedAt time.Time

	UpdatedAt time.Time

	FinishedAt *time.Time

	AcceptedAt *time.Time

	AcceptedBy *string
}

const restoreColumns = `
	r.id, r.workspace_id, r.backup_id, r.instance_id, r.application_id, r.environment_id, r.archive_transfer_id,
	r.manifest_transfer_id, r.operation_id, r.state, r.code, r.running, r.author_kind, r.author_id, r.author_name,
	r.created_at, r.updated_at, r.finished_at, r.accepted_at, r.accepted_by_name`

func scanRestore(row pgx.CollectableRow) (*restoreRow, error) {
	found := &restoreRow{}
	err := row.Scan(
		&found.ID, &found.Workspace, &found.BackupID, &found.Instance, &found.Application, &found.Environment,
		&found.ArchiveTransfer, &found.ManifestTransfer, &found.Operation, &found.State, &found.Code,
		&found.Running, &found.AuthorKind, &found.AuthorID, &found.AuthorName, &found.CreatedAt,
		&found.UpdatedAt, &found.FinishedAt, &found.AcceptedAt, &found.AcceptedBy,
	)

	return found, err
}

func findRestore(
	ctx context.Context,
	source database.Source,
	workspace, id uuid.UUID,
	lock bool,
) (*restoreRow, error) {
	statement := "SELECT " + restoreColumns + " FROM backup_restores r WHERE r.workspace_id = $1 AND r.id = $2"

	if lock {
		statement += " FOR UPDATE OF r"
	}

	found, err := collect(ctx, source, scanRestore, statement, workspace, id)

	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, fault.Missing("restore")
	}

	return found[0], nil
}

// CreateRestore begins staging a backup onto an instance. The server drives the archive and list into the instance's
// transfer staging area; the restore operation is queued after both verify.
func (handler *Handler) createRestore(
	ctx context.Context,
	workspace, backupID uuid.UUID,
	targetInstance *uuid.UUID,
	confirmUnverified bool,
	batch *uuid.UUID,
) (*restoreRow, error) {
	if handler.core == nil {
		return nil, fault.Unavailable("transfer_unavailable", "Transfers are not available.", nil)
	}

	var created *restoreRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		backup, err := findBackup(ctx, tx, workspace, backupID, true)

		if err != nil {
			return err
		}

		if err := requireBackup(ctx, tx, backup, access.BackupRead); err != nil {
			return err
		}

		switch backup.State {
		case "missing":
			return fault.Conflict("backup_missing", "The original archive of this external backup is not available.")
		case "archived":
			return fault.Conflict("backup_archived", "The original archive is in a storage class that has to be requested first.")
		}

		if backup.State != "available" || backup.ArchiveDigest == nil || backup.ArchiveSize == nil ||
			backup.ManifestDigest == nil || backup.ManifestSize == nil ||
			(backup.ManifestProfile == nil && backup.Owner != "external") {
			return fault.Conflict("backup_unavailable", "Only a verified backup can be restored.")
		}

		if backup.Owner == "external" && (backup.ExternalChecksum == nil || *backup.ExternalChecksum == "") &&
			!confirmUnverified {
			return fault.Conflict(
				"backup_unverified",
				"The panel recorded no checksum for this backup. Confirm the restore to use it anyway.",
			)
		}

		instanceID := backup.Instance

		if targetInstance != nil {
			instanceID = *targetInstance
		}

		info, err := loadInstance(ctx, tx, workspace, instanceID)

		if err != nil {
			return err
		}

		if err := requireInstance(ctx, tx, workspace, info, access.BackupRestore); err != nil {
			return err
		}

		if err := lockInstanceTarget(ctx, tx, instanceID); err != nil {
			return err
		}

		if err := fleet.CheckHeld(ctx, tx, workspace, instanceID, handler.now()); err != nil {
			return err
		}

		if info.Removed || info.Agent == nil {
			return fault.Conflict("instance_unplaced", "The instance cannot receive a restore now.")
		}

		var relocating bool

		// The archive is staged on the machine that has the instance now.
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM instance_migrations WHERE instance_id = $1 AND kind = 'relocate'
				AND switched_at IS NULL AND finished_at IS NULL)`, instanceID,
		).Scan(&relocating); err != nil {
			return err
		}

		if relocating {
			return fault.Conflict("instance_moving", "The instance is moving between machines. Try again after the move.")
		}

		var busy bool

		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM backup_restores WHERE workspace_id = $1 AND instance_id = $2
				AND state IN ('staging', 'manifest', 'queued', 'restoring', 'accepting'))`,
			workspace, instanceID,
		).Scan(&busy); err != nil {
			return err
		}

		if busy {
			return fault.Conflict("restore_in_progress", "This instance already has a restore in progress.")
		}

		size := value(backup.ArchiveSize)
		digest := value(backup.ArchiveDigest)
		env := info.Environment

		if err := quotas.Check(ctx, tx, quotas.Request{
			Workspace: workspace, Resource: quotas.ResourceBackupBytes, Scope: info.Application,
			Amount: size + value(backup.ManifestSize),
		}); err != nil {
			return err
		}

		id, err := uuid.NewV7()

		if err != nil {
			return err
		}

		begun, err := handler.core.Begin(ctx, tx, transfers.Draft{
			Workspace: workspace, Purpose: "restore", Class: 3, Size: &size, Digest: digest,
			Source: transfers.End{Kind: transfers.KindClient},
			Target: transfers.End{
				Kind: transfers.KindAgent, Scope: info.Application, Environment: &env,
				Permission: access.BackupRestore, Agent: *info.Agent, Instance: info.ID, Placement: info.Placement,
				Details: transfers.Details{Path: "archive"},
			},
		})

		if err != nil {
			return err
		}

		author := access.Current(ctx)

		_, err = tx.Exec(ctx, `
			INSERT INTO backup_restores (id, workspace_id, backup_id, instance_id, application_id, environment_id,
				archive_transfer_id, state, running, author_kind, author_id, author_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'staging', $8, $9, $10, $11)`,
			id, workspace, backupID, instanceID, info.Application, info.Environment, begun.ID, info.DesiredRunning,
			author.Kind, author.ID, author.Name,
		)

		if err != nil {
			return err
		}

		if batch != nil {
			if err := linkItem(ctx, tx, workspace, *batch, instanceID, "restore_id", id); err != nil {
				return err
			}
		}

		created, err = findRestore(ctx, tx, workspace, id, false)

		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "backup.restore_requested", Kind: "backup", Resource: backupID,
			Scope: info.Application, Environment: &env,
			Details: map[string]any{"restoreId": id, "instanceId": instanceID, "transferId": begun.ID},
		}); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.restore_changed", id, info.Application, &env)
	})

	if err != nil {
		return nil, err
	}

	handler.wake()

	return created, nil
}

func (handler *Handler) listRestores(
	ctx context.Context,
	workspace uuid.UUID,
	instanceID *uuid.UUID,
	backupID *uuid.UUID,
) ([]*restoreRow, error) {
	if err := access.Anywhere(ctx, handler.pool, workspace, access.BackupRead); err != nil {
		return nil, err
	}

	statement := "SELECT " + restoreColumns + ` FROM backup_restores r
		WHERE r.workspace_id = $3 AND ($4::uuid IS NULL OR r.instance_id = $4)
			AND ($5::uuid IS NULL OR r.backup_id = $5)
			AND ` + access.Clause("r.application_id", "r.environment_id", 1) + `
		ORDER BY r.id DESC LIMIT 200`

	subject := access.Current(ctx).ID
	roles := access.Roles(access.BackupRead)

	return collect(ctx, handler.pool, scanRestore, statement, subject, roles, workspace, instanceID, backupID)
}

func (handler *Handler) getRestore(ctx context.Context, workspace, id uuid.UUID) (*restoreRow, error) {
	found, err := findRestore(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return nil, err
	}

	if err := requireRestoreRead(ctx, handler.pool, found); err != nil {
		return nil, err
	}

	return found, nil
}

func requireRestoreRead(ctx context.Context, source database.Source, restore *restoreRow) error {
	return access.Require(ctx, source, access.Request{
		Workspace: restore.Workspace, Permission: access.BackupRead, Scope: restore.Application,
		Environment: &restore.Environment,
	})
}

func (handler *Handler) acceptRestore(ctx context.Context, workspace, id uuid.UUID) (*restoreRow, error) {
	if handler.queueRestore == nil {
		return nil, fault.Unavailable("restore_unavailable", "Restores are not available.", nil)
	}

	var updated *restoreRow

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, err := findRestore(ctx, tx, workspace, id, true)

		if err != nil {
			return err
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspace, Permission: access.BackupRestore, Scope: restore.Application,
			Environment: &restore.Environment,
		}); err != nil {
			return err
		}

		if restore.State == "accepted" {
			updated = restore

			return nil
		}

		// A restore that failed after its swap still keeps the replaced data, which only an acceptance removes.
		if restore.State != "restored" && (restore.State != "failed" || restore.Operation == nil) {
			return fault.Conflict("restore_not_ready", "Only a completed restore can be accepted.")
		}

		payload := protocol.Restore{RestoreID: restore.ID.String(), Accept: true}

		operation, err := handler.queueRestore(ctx, tx, workspace, restore.Instance, payload, false)

		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			UPDATE backup_restores SET state = 'accepting', operation_id = $3, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspace, id, operation)

		if err != nil {
			return err
		}

		updated, err = findRestore(ctx, tx, workspace, id, false)

		return err
	})

	if err != nil {
		return nil, err
	}

	handler.wake()

	return updated, nil
}
