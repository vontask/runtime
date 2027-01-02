package backups

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	workerCapacity = 4

	restoreClaim = 30 * time.Second

	batchClaim = 30 * time.Second

	failedRetention = 30 * 24 * time.Hour

	stalledBackup = 24 * time.Hour
)

func (handler *Handler) wake() {
	// The loop polls every second; a woke channel keeps requests responsive without coordinating goroutines.
}

// Run advances backups, restores, batches, and retention until the context ends. Several servers may run it.
func (handler *Handler) Run(ctx context.Context) {
	ticker := time.NewTicker(handler.pollInterval)

	defer ticker.Stop()

	lastRetention := time.Time{}

	for {
		if err := handler.progressBackups(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Backups could not be advanced.", "error", err)
		}

		if err := handler.progressRestoreStates(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Restores could not be advanced.", "error", err)
		}

		if err := handler.settleKept(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Replaced data could not be settled.", "error", err)
		}

		if err := handler.startRestorePumps(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Restores could not be staged.", "error", err)
		}

		if err := handler.processBackupSchedules(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Backup schedules could not be processed.", "error", err)
		}

		if err := handler.progressBatches(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Backup batches could not be advanced.", "error", err)
		}

		if time.Since(lastRetention) >= retentionInterval || lastRetention.IsZero() {
			lastRetention = time.Now()

			if err := handler.retentionSweep(ctx); err != nil && ctx.Err() == nil {
				handler.logger.WarnContext(ctx, "Expired backups could not be deleted.", "error", err)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (handler *Handler) progressBackups(ctx context.Context) error {
	const statement = `
		SELECT ` + backupColumns + ` FROM backups b
		LEFT JOIN transfers a ON a.id = b.archive_transfer_id
		LEFT JOIN transfers m ON m.id = b.manifest_transfer_id
		WHERE b.state IN ('creating', 'uploading', 'verifying') AND b.owner = 'runtime'
			AND b.archive_transfer_id IS NOT NULL
			AND (a.id IS NULL OR a.state IN ('succeeded', 'failed', 'cancelled', 'expired'))
			AND (b.manifest_transfer_id IS NULL OR m.id IS NULL
				OR m.state IN ('succeeded', 'failed', 'cancelled', 'expired'))
		ORDER BY b.updated_at, b.id LIMIT 30`

	rows, err := collect(ctx, handler.pool, scanBackup, statement)

	if err != nil {
		return err
	}

	for _, backup := range rows {
		if err := handler.progressBackup(ctx, backup); err != nil {
			handler.logger.WarnContext(ctx, "A backup waits.", "backup", backup.ID, "error", err)

			if err := handler.postponeBackup(ctx, backup); err != nil {
				return err
			}
		}
	}

	return nil
}

// postponeBackup lets other backups go first, and fails one that has been unable to continue for too long.
func (handler *Handler) postponeBackup(ctx context.Context, backup *backupRow) error {
	if time.Since(backup.CreatedAt) > stalledBackup {
		return handler.failBackup(ctx, backup.Workspace, backup.ID, "backup_stalled")
	}

	_, err := handler.pool.Exec(
		ctx, "UPDATE backups SET updated_at = now() WHERE workspace_id = $1 AND id = $2", backup.Workspace, backup.ID,
	)

	return err
}

func (handler *Handler) progressBackup(ctx context.Context, backup *backupRow) error {
	if backup.ArchiveTransfer == nil || handler.core == nil {
		return nil
	}

	archive, err := handler.core.Find(ctx, handler.pool, backup.Workspace, *backup.ArchiveTransfer)

	if err != nil {
		if isCode(err, "not_found") {
			return handler.failBackup(ctx, backup.Workspace, backup.ID, "transfer_missing")
		}

		return err
	}

	if archive.State != "succeeded" {
		if archive.State == "failed" || archive.State == "cancelled" || archive.State == "expired" {
			code := value(archive.Code)

			if code == "" {
				code = "transfer_" + archive.State
			}

			return handler.failBackup(ctx, backup.Workspace, backup.ID, code)
		}

		return nil
	}

	if backup.ManifestTransfer == nil {
		return handler.beginManifest(ctx, backup.Workspace, backup.ID, *backup.ArchiveTransfer)
	}

	manifest, err := handler.core.Find(ctx, handler.pool, backup.Workspace, *backup.ManifestTransfer)

	if err != nil {
		if isCode(err, "not_found") {
			return handler.failBackup(ctx, backup.Workspace, backup.ID, "transfer_missing")
		}

		return err
	}

	if manifest.State == "failed" || manifest.State == "cancelled" || manifest.State == "expired" {
		code := value(manifest.Code)

		if code == "" {
			code = "transfer_" + manifest.State
		}

		return handler.failBackup(ctx, backup.Workspace, backup.ID, code)
	}

	if manifest.State == "succeeded" {
		return handler.finishBackup(ctx, backup.Workspace, backup.ID, manifest)
	}

	return nil
}

func (handler *Handler) beginManifest(ctx context.Context, workspace, backupID, archiveID uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		backup, err := findBackup(ctx, tx, workspace, backupID, true)

		if err != nil {
			return err
		}

		if backup.ManifestTransfer != nil || backup.State == "available" || backup.State == "failed" {
			return nil
		}

		info, err := loadInstance(ctx, tx, workspace, backup.Instance)

		if err != nil {
			return err
		}

		if info.Agent == nil || backup.ArchiveProfile == nil {
			return fault.Conflict("instance_unplaced", "The instance is not on a machine yet.")
		}

		place, err := handler.place(ctx, *backup.ArchiveProfile)

		if err != nil {
			return err
		}

		env := info.Environment
		var manifestKey string
		authorCtx := access.Attach(ctx, access.Principal{
			Kind: backup.AuthorKind, ID: backup.AuthorID, Name: backup.AuthorName, Workspace: workspace,
		})

		begun, err := handler.core.Begin(authorCtx, tx, transfers.Draft{
			Workspace: workspace, Purpose: purpose, Class: 3, Profile: place.Profile,
			Source: transfers.End{
				Kind: transfers.KindAgent, Scope: info.Application, Environment: &env,
				Permission: access.BackupCreate, Agent: *info.Agent, Instance: info.ID, Placement: info.Placement,
				Details: transfers.Details{Path: ".", ManifestOf: archiveID.String()},
			},
			Target: transfers.End{Kind: transfers.KindObject, Details: transfers.Details{Path: "list.jsonl"}},
			Key: func(transfer uuid.UUID) string {
				manifestKey = place.Key(workspace, "manifest", transfer.String())

				return manifestKey
			},
		})

		if err != nil {
			return err
		}

		// The manifest transfer runs in the backup author's name, so a withdrawn permission stops it as well.
		if _, err := tx.Exec(ctx, `
			UPDATE backups SET manifest_transfer_id = $2, manifest_profile = $3, manifest_key = $4,
				state = 'uploading', updated_at = now()
			WHERE workspace_id = $1 AND id = $5`,
			workspace, begun.ID, place.Profile, manifestKey, backupID,
		); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.changed", backupID, info.Application, &env)
	})
}

func (handler *Handler) finishBackup(ctx context.Context, workspace, backupID uuid.UUID, manifest *transfers.Transfer) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		backup, err := findBackup(ctx, tx, workspace, backupID, true)

		if err != nil {
			return err
		}

		if backup.State == "available" || backup.State == "failed" {
			return nil
		}

		_, err = tx.Exec(ctx, `
			UPDATE backups SET manifest_digest = $3, manifest_size = $4, state = 'available',
				completed_at = now(), updated_at = now()
			WHERE workspace_id = $1 AND id = $2`,
			workspace, backupID, value(manifest.Digest), value(manifest.Size),
		)

		if err != nil {
			return err
		}

		return recordBackupCompletion(ctx, tx, backupCompletion{
			workspace: workspace, id: backupID, instance: backup.Instance, application: backup.Application,
			environment: backup.Environment, archiveSize: backup.ArchiveSize, manifestSize: manifest.Size,
			protected: backup.Protected, digest: value(manifest.Digest),
			author: access.Principal{
				Kind: backup.AuthorKind, ID: backup.AuthorID, Name: backup.AuthorName, Workspace: workspace,
			},
		})
	})
}

func (handler *Handler) failBackup(ctx context.Context, workspace, backupID uuid.UUID, code string) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		backup, err := findBackup(ctx, tx, workspace, backupID, true)

		if err != nil {
			return err
		}

		if backup.State == "available" || backup.State == "failed" {
			return nil
		}

		_, err = tx.Exec(ctx, `
			UPDATE backups SET state = 'failed', code = $3, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspace, backupID, code)

		if err != nil {
			return err
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.failed", Kind: "backup", Resource: backupID,
			Scope: backup.Application, Environment: &backup.Environment, Outcome: audit.Failed, Code: code,
			Details: map[string]any{"instanceId": backup.Instance},
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.changed", backupID, backup.Application, &backup.Environment)
	})
}

func (handler *Handler) progressRestoreStates(ctx context.Context) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const statement = `
			SELECT ` + restoreColumns + ` FROM backup_restores r
			WHERE r.state IN ('queued', 'restoring', 'accepting', 'undoing') AND r.operation_id IS NOT NULL
			ORDER BY r.id LIMIT 50 FOR UPDATE OF r`

		restores, err := collect(ctx, tx, scanRestore, statement)

		if err != nil {
			return err
		}

		for _, restore := range restores {
			var state string
			var code *string

			err := tx.QueryRow(ctx, `
				SELECT state, code FROM operations WHERE workspace_id = $1 AND id = $2`,
				restore.Workspace, *restore.Operation,
			).Scan(&state, &code)

			if errors.Is(err, pgx.ErrNoRows) {
				if err := handler.failRestoreTx(ctx, tx, restore, "operation_missing"); err != nil {
					return err
				}

				continue
			}

			if err != nil {
				return err
			}

			if restore.State == stateUndoing {
				if err := handler.settleUndo(ctx, tx, restore, state, value(code)); err != nil {
					return err
				}

				continue
			}

			switch state {
			case "leased":
				if restore.State == "queued" {
					if _, err := tx.Exec(ctx, `
						UPDATE backup_restores SET state = 'restoring', updated_at = now()
						WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID); err != nil {
						return err
					}

					if err := handler.restoreEvent(ctx, tx, restore, "backup.restoring", audit.Succeeded, ""); err != nil {
						return err
					}
				}
			case "succeeded":
				if restore.State == "accepting" {
					_, err := tx.Exec(ctx, `
						UPDATE backup_restores SET state = 'accepted', accepted_at = now(), accepted_by_name = $3,
							operation_id = NULL, kept = false, deleted_at = now(), updated_at = now()
						WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID, restore.AuthorName)

					if err != nil {
						return err
					}

					if err := handler.restoreEvent(ctx, tx, restore, "backup.restore_accepted", audit.Succeeded, ""); err != nil {
						return err
					}

					continue
				}

				_, err := tx.Exec(ctx, `
					UPDATE backup_restores SET state = 'restored', finished_at = now(), code = NULL, updated_at = now(),
						swapped_at = coalesce((SELECT o.finished_at FROM operations o WHERE o.id = operation_id), now())
					WHERE workspace_id = $1 AND id = $2`, restore.Workspace, restore.ID)

				if err != nil {
					return err
				}

				if err := handler.restoreEvent(ctx, tx, restore, "backup.restored", audit.Succeeded, ""); err != nil {
					return err
				}
			case "failed", "cancelled":
				if err := handler.failRestoreTx(ctx, tx, restore, value(code)); err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func (handler *Handler) failRestoreTx(ctx context.Context, tx pgx.Tx, restore *restoreRow, code string) error {
	if code == "" {
		code = "restore_failed"
	}

	if _, err := tx.Exec(ctx, `
		UPDATE backup_restores SET state = 'failed', code = $3, finished_at = now(), operation_id = NULL,
			updated_at = now(), swapped_at = CASE WHEN permitted_at IS NULL THEN swapped_at
				ELSE coalesce((SELECT o.finished_at FROM operations o WHERE o.id = operation_id), now()) END
		WHERE workspace_id = $1 AND id = $2 AND state NOT IN ('accepted', 'failed', 'cancelled')`,
		restore.Workspace, restore.ID, code,
	); err != nil {
		return err
	}

	return handler.restoreEvent(ctx, tx, restore, "backup.restore_failed", refusalOutcome(code), code)
}

func (handler *Handler) restoreEvent(
	ctx context.Context,
	tx pgx.Tx,
	restore *restoreRow,
	action string,
	outcome audit.Outcome,
	code string,
) error {
	record := audit.Record{
		Workspace: restore.Workspace, Action: action, Kind: "backup", Resource: restore.BackupID,
		Scope: restore.Application, Environment: &restore.Environment, Outcome: outcome, Code: code,
		Details: map[string]any{"restoreId": restore.ID, "instanceId": restore.Instance},
	}

	if err := audit.Write(access.Attach(ctx, access.System), tx, record); err != nil {
		return err
	}

	return handler.appendChanged(ctx, tx, restore.Workspace, "backup.restore_changed", restore.ID, restore.Application, &restore.Environment)
}

func (handler *Handler) startRestorePumps(ctx context.Context) error {
	const claim = `
		UPDATE backup_restores r SET claimed_until = clock_timestamp() + $1::interval, updated_at = now()
		WHERE r.id = (
			SELECT id FROM backup_restores
			WHERE state IN ('staging', 'manifest') AND (claimed_until IS NULL OR claimed_until < clock_timestamp())
			ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING ` + restoreColumns

	for range workerCapacity {
		var claimed *restoreRow

		err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			found, err := collect(ctx, tx, scanRestore, claim, restoreClaim)

			if err != nil {
				return err
			}

			if len(found) > 0 {
				claimed = found[0]
			}

			return nil
		})

		if err != nil {
			return err
		}

		if claimed == nil {
			return nil
		}

		go handler.pumpRestore(access.Attach(ctx, access.Principal{
			Kind: claimed.AuthorKind, ID: claimed.AuthorID, Name: claimed.AuthorName, Workspace: claimed.Workspace,
		}), claimed.Workspace, claimed.ID)
	}

	return nil
}

// pumpRestore stages one restore's archive and list, then queues the restore operation.
func (handler *Handler) pumpRestore(ctx context.Context, workspace, restoreID uuid.UUID) {
	logger := handler.logger.With("restore", restoreID)

	for {
		if ctx.Err() != nil {
			return
		}

		restore, err := findRestore(ctx, handler.pool, workspace, restoreID, false)

		if err != nil {
			logger.WarnContext(ctx, "A restore could not be read while staging.", "error", err)

			return
		}

		if restore.State != "staging" && restore.State != "manifest" {
			return
		}

		if err := handler.renewRestoreClaim(ctx, workspace, restoreID); err != nil {
			return
		}

		backup, err := findBackup(ctx, handler.pool, workspace, restore.BackupID, false)

		if err != nil {
			handler.failRestore(ctx, workspace, restoreID, "backup_missing")

			return
		}

		if restore.State == "manifest" && backup.Owner == "external" && backup.ManifestProfile == nil {
			handler.pumpDerivedManifest(ctx, workspace, restore, backup, logger)

			return
		}

		var transferID uuid.UUID
		var store asset.Store
		var key string
		var digest string
		var size int64

		if restore.State == "staging" {
			if restore.ArchiveTransfer == nil {
				handler.failRestore(ctx, workspace, restoreID, "transfer_missing")

				return
			}

			transferID = *restore.ArchiveTransfer
			key = value(backup.ArchiveKey)
			digest, size = value(backup.ArchiveDigest), value(backup.ArchiveSize)

			store, err = handler.archiveStore(ctx, backup)

			if err != nil {
				handler.failRestore(ctx, workspace, restoreID, codeOf(err))

				return
			}
		} else {
			if restore.ManifestTransfer == nil {
				handler.failRestore(ctx, workspace, restoreID, "transfer_missing")

				return
			}

			transferID = *restore.ManifestTransfer
			key = value(backup.ManifestKey)
			digest, size = value(backup.ManifestDigest), value(backup.ManifestSize)

			store, err = handler.place(ctx, value(backup.ManifestProfile))

			if err != nil {
				handler.failRestore(ctx, workspace, restoreID, codeOf(err))

				return
			}
		}

		release := handler.holdRestoreClaim(ctx, workspace, restoreID)
		err = handler.verifyObject(ctx, store, key, digest, size)

		release()

		if err != nil {
			handler.cancelTransfer(ctx, workspace, transferID)
			handler.failRestore(ctx, workspace, restoreID, restoreCode(err))

			return
		}

		state, code, err := handler.stageTransfer(ctx, workspace, restoreID, transferID, store, key)

		if err != nil {
			logger.WarnContext(ctx, "A restore could not stage its content.", "error", err)

			return
		}

		switch state {
		case "failed", "cancelled", "expired":
			if code == "" {
				code = "transfer_" + state
			}

			handler.failRestore(ctx, workspace, restoreID, code)

			return
		case "succeeded":
			if restore.State == "staging" {
				if err := handler.beginManifestTransfer(ctx, workspace, restoreID); err != nil {
					logger.WarnContext(ctx, "A restore could not begin its list.", "error", err)
					handler.failRestore(ctx, workspace, restoreID, codeOf(err))

					return
				}

				continue
			}

			if err := handler.queueRestoreOperation(ctx, workspace, restoreID); err != nil {
				logger.WarnContext(ctx, "A restore could not be queued.", "error", err)
				handler.failRestore(ctx, workspace, restoreID, codeOf(err))

				return
			}

			return
		}

		time.Sleep(150 * time.Millisecond)
	}
}

func (handler *Handler) archiveStore(ctx context.Context, backup *backupRow) (asset.Store, error) {
	if backup.Owner != "external" {
		return handler.place(ctx, value(backup.ArchiveProfile))
	}

	if handler.sources == nil {
		return nil, fault.Unavailable("storage_missing", "This installation has no storage configured for imports.", nil)
	}

	if backup.ArchiveProfile == nil {
		return nil, fault.Conflict("backup_missing", "The original archive of this external backup is not available.")
	}

	return handler.sources.Find(ctx, backup.Workspace, *backup.ArchiveProfile)
}

func restoreCode(err error) string {
	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code != "" {
		return failure.Code
	}

	if errors.Is(err, asset.ErrMissing) {
		return "backup_missing"
	}

	return "digest_mismatch"
}

func (handler *Handler) pumpDerivedManifest(
	ctx context.Context,
	workspace uuid.UUID,
	restore *restoreRow,
	backup *backupRow,
	logger *slog.Logger,
) {
	if restore.ManifestTransfer == nil {
		handler.failRestore(ctx, workspace, restore.ID, "transfer_missing")

		return
	}

	store, err := handler.archiveStore(ctx, backup)

	if err != nil {
		handler.failRestore(ctx, workspace, restore.ID, codeOf(err))

		return
	}

	release := handler.holdRestoreClaim(ctx, workspace, restore.ID)
	scan, err := rescanPanelArchive(ctx, store, value(backup.ArchiveKey), archiveLimits{Entries: handler.entries, Bytes: handler.bytes})

	release()

	if err != nil {
		handler.failRestore(ctx, workspace, restore.ID, restoreCode(err))

		return
	}

	if backup.ManifestDigest == nil || backup.ManifestSize == nil ||
		scan.ManifestDigest != *backup.ManifestDigest || scan.ManifestSize != *backup.ManifestSize {
		handler.failRestore(ctx, workspace, restore.ID, "digest_mismatch")

		return
	}

	state, code, err := handler.stageBytes(
		ctx, workspace, restore.ID, *restore.ManifestTransfer, scan.Manifest,
	)

	if err != nil {
		logger.WarnContext(ctx, "A restore could not stage its derived list.", "error", err)

		return
	}

	switch state {
	case "failed", "cancelled", "expired":
		if code == "" {
			code = "transfer_" + state
		}

		handler.failRestore(ctx, workspace, restore.ID, code)
	case "succeeded":
		if err := handler.queueRestoreOperation(ctx, workspace, restore.ID); err != nil {
			logger.WarnContext(ctx, "A restore could not be queued.", "error", err)
			handler.failRestore(ctx, workspace, restore.ID, codeOf(err))
		}
	}
}

func (handler *Handler) renewRestoreClaim(ctx context.Context, workspace, id uuid.UUID) error {
	_, err := handler.pool.Exec(ctx, `
		UPDATE backup_restores SET claimed_until = clock_timestamp() + $3::interval
		WHERE workspace_id = $1 AND id = $2 AND state IN ('staging', 'manifest')`,
		workspace, id, restoreClaim)

	return err
}

// holdRestoreClaim keeps a restore claimed while a long read makes no other progress, until the returned
// function is called.
func (handler *Handler) holdRestoreClaim(ctx context.Context, workspace, id uuid.UUID) func() {
	held, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)

		ticker := time.NewTicker(restoreClaim / 3)
		defer ticker.Stop()

		for {
			select {
			case <-held.Done():
				return
			case <-ticker.C:
				_ = handler.renewRestoreClaim(held, workspace, id)
			}
		}
	}()

	return func() {
		cancel()

		<-done
	}
}

func (handler *Handler) verifyObject(ctx context.Context, store asset.Store, key, digest string, size int64) error {
	body, err := store.Open(ctx, key, 0)

	if err != nil {
		return err
	}

	defer body.Close()

	whole := sha256.New()
	read, err := io.Copy(whole, body)

	if err != nil {
		return err
	}

	if (size > 0 && read != size) || (digest != "" && hex.EncodeToString(whole.Sum(nil)) != digest) {
		return errors.New("the stored backup object differs from its record")
	}

	return nil
}

func (handler *Handler) cancelTransfer(ctx context.Context, workspace, id uuid.UUID) {
	_ = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		transfer, err := transfers.Lock(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if transfer.Ended() {
			return nil
		}

		return transfers.Cancel(ctx, tx, transfer)
	})
}

func (handler *Handler) failRestore(ctx context.Context, workspace, id uuid.UUID, code string) {
	_ = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, err := findRestore(ctx, tx, workspace, id, true)

		if err != nil {
			return err
		}

		if restore.State == "failed" || restore.State == "cancelled" || restore.State == "accepted" {
			return nil
		}

		return handler.failRestoreTx(ctx, tx, restore, code)
	})
}

func codeOf(err error) string {
	var failure *fault.Error

	if errors.As(err, &failure) && failure.Code != "" {
		return failure.Code
	}

	return "restore_failed"
}

// stageTransfer pushes the missing parts of a transfer from its backup object to the agent target.
func (handler *Handler) stageTransfer(
	ctx context.Context,
	workspace, restoreID, transferID uuid.UUID,
	store asset.Store,
	key string,
) (string, string, error) {
	return handler.stageContent(ctx, workspace, restoreID, transferID, func(offset, size int64) ([]byte, error) {
		body, err := store.Open(ctx, key, offset)

		if err != nil {
			return nil, err
		}

		content := make([]byte, size)
		_, readErr := io.ReadFull(body, content)
		closeErr := body.Close()

		if err := errors.Join(readErr, closeErr); err != nil {
			return nil, err
		}

		return content, nil
	})
}

func (handler *Handler) stageBytes(
	ctx context.Context,
	workspace, restoreID, transferID uuid.UUID,
	content []byte,
) (string, string, error) {
	return handler.stageContent(ctx, workspace, restoreID, transferID, func(offset, size int64) ([]byte, error) {
		if offset < 0 || size < 0 || offset+size > int64(len(content)) {
			return nil, io.ErrUnexpectedEOF
		}

		return content[offset : offset+size], nil
	})
}

func (handler *Handler) stageContent(
	ctx context.Context,
	workspace, restoreID, transferID uuid.UUID,
	read func(offset, size int64) ([]byte, error),
) (string, string, error) {
	for {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}

		current, err := handler.core.Find(ctx, handler.pool, workspace, transferID)

		if err != nil {
			return "", "", err
		}

		if current.State == "failed" || current.State == "cancelled" || current.State == "expired" || current.State == "succeeded" {
			return current.State, value(current.Code), nil
		}

		if current.Size == nil || current.PartSize == nil {
			time.Sleep(100 * time.Millisecond)

			continue
		}

		spans, err := handler.core.Parts(ctx, workspace, transferID)

		if err != nil {
			return "", "", err
		}

		partSize := *current.PartSize
		total := *current.Size

		for offset := int64(0); offset < total; offset += partSize {
			size := min(partSize, total-offset)

			if covered(offset, size, spans) {
				continue
			}

			content, err := read(offset, size)

			if err != nil {
				return "", "", err
			}

			sum := sha256.Sum256(content)
			_ = handler.renewRestoreClaim(ctx, workspace, restoreID)

			if _, err := handler.core.Push(ctx, workspace, transferID, offset, hex.EncodeToString(sum[:]), size, bytes.NewReader(content)); err != nil {
				var failure *fault.Error

				if errors.As(err, &failure) && (failure.Code == "forbidden" || failure.Status == http.StatusNotFound) {
					return "", failure.Code, nil
				}

				if errors.As(err, &failure) && failure.Code == "transfer_ended" {
					break
				}

				return "", "", err
			}

			if err := handler.awaitCovered(ctx, workspace, transferID, offset, size); err != nil {
				return "", "", err
			}
		}

		time.Sleep(150 * time.Millisecond)
	}
}

func (handler *Handler) awaitCovered(
	ctx context.Context,
	workspace, transferID uuid.UUID,
	offset, size int64,
) error {
	deadline := time.Now().Add(15 * time.Second)

	for time.Now().Before(deadline) {
		current, err := handler.core.Find(ctx, handler.pool, workspace, transferID)

		if err != nil {
			return err
		}

		if current.State == "succeeded" || current.State == "failed" || current.State == "cancelled" ||
			current.State == "expired" {
			return nil
		}

		spans, err := handler.core.Parts(ctx, workspace, transferID)

		if err != nil {
			return err
		}

		if covered(offset, size, spans) {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}

	return nil
}

func covered(offset, size int64, spans []protocol.TransferSpan) bool {
	for _, span := range spans {
		if span.Offset <= offset && offset+size <= span.Offset+span.Size {
			return true
		}
	}

	return false
}

func (handler *Handler) beginManifestTransfer(ctx context.Context, workspace, restoreID uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, err := findRestore(ctx, tx, workspace, restoreID, true)

		if err != nil {
			return err
		}

		if restore.State != "staging" {
			return nil
		}

		backup, err := findBackup(ctx, tx, workspace, restore.BackupID, false)

		if err != nil {
			return err
		}

		if backup.ManifestDigest == nil || backup.ManifestSize == nil {
			return fault.Conflict("backup_unavailable", "The backup has no list.")
		}

		info, err := loadInstance(ctx, tx, workspace, restore.Instance)

		if err != nil {
			return err
		}

		if info.Agent == nil {
			return fault.Conflict("instance_unplaced", "The instance is not on a machine yet.")
		}

		size := *backup.ManifestSize
		digest := *backup.ManifestDigest
		env := info.Environment

		begun, err := handler.core.Begin(ctx, tx, transfers.Draft{
			Workspace: workspace, Purpose: "restore", Class: 3, Size: &size, Digest: digest,
			Source: transfers.End{Kind: transfers.KindClient},
			Target: transfers.End{
				Kind: transfers.KindAgent, Scope: info.Application, Environment: &env,
				Permission: access.BackupRestore, Agent: *info.Agent, Instance: info.ID, Placement: info.Placement,
				Details: transfers.Details{Path: "manifest"},
			},
		})

		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			UPDATE backup_restores SET manifest_transfer_id = $3, state = 'manifest', updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspace, restoreID, begun.ID)

		if err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.restore_changed", restoreID, restore.Application, &restore.Environment)
	})
}

func (handler *Handler) queueRestoreOperation(ctx context.Context, workspace, restoreID uuid.UUID) error {
	if handler.queueRestore == nil {
		return fault.Unavailable("restore_unavailable", "Restores are not available.", nil)
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		restore, err := findRestore(ctx, tx, workspace, restoreID, true)

		if err != nil {
			return err
		}

		if restore.State != "manifest" {
			return nil
		}

		backup, err := findBackup(ctx, tx, workspace, restore.BackupID, false)

		if err != nil {
			return err
		}

		if restore.ArchiveTransfer == nil || restore.ManifestTransfer == nil || backup.ArchiveDigest == nil ||
			backup.ArchiveSize == nil || backup.ManifestDigest == nil || backup.ManifestSize == nil {
			return fault.Conflict("backup_unavailable", "The restore is missing its verified content.")
		}

		payload := protocol.Restore{
			RestoreID: restore.ID.String(), BackupID: backup.ID.String(),
			ArchiveTransferID: restore.ArchiveTransfer.String(), ArchiveDigest: *backup.ArchiveDigest,
			ArchiveSize: *backup.ArchiveSize, ManifestTransferID: restore.ManifestTransfer.String(),
			ManifestDigest: *backup.ManifestDigest, ManifestSize: *backup.ManifestSize, Volumes: backup.Volumes,
		}

		operation, err := handler.queueRestore(ctx, tx, workspace, restore.Instance, payload, restore.Running)

		if err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `
			UPDATE backup_restores SET operation_id = $3, state = 'queued', claimed_until = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspace, restoreID, operation)

		return err
	})
}

// retentionSweep deletes runtime-owned expired backups that no policy or protection keeps.
func (handler *Handler) retentionSweep(ctx context.Context) error {
	const workspaces = "SELECT id FROM workspaces"

	ids, err := collect(ctx, handler.pool, pgx.RowTo[uuid.UUID], workspaces)

	if err != nil {
		return err
	}

	for _, workspace := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		const instances = `
			SELECT DISTINCT instance_id FROM backups
			WHERE workspace_id = $1 AND owner = 'runtime' AND state IN ('available', 'failed')`

		found, err := collect(ctx, handler.pool, pgx.RowTo[uuid.UUID], instances, workspace)

		if err != nil {
			return err
		}

		for _, instanceID := range found {
			info, err := loadInstance(ctx, handler.pool, workspace, instanceID)

			if err != nil {
				continue
			}

			policies, err := applicable(ctx, handler.pool, workspace, info, time.Now())

			if err != nil {
				return err
			}

			settings := settingsFor(policies)

			if err := handler.retainInstance(ctx, workspace, instanceID, settings); err != nil {
				handler.logger.WarnContext(ctx, "Backups of an instance could not be pruned.", "error", err)
			}
		}

		if err := handler.removeFailedBackups(ctx, workspace); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) retainInstance(
	ctx context.Context,
	workspace, instance uuid.UUID,
	settings effectiveSettings,
) error {
	const query = `
		SELECT ` + backupColumns + ` FROM backups b
		WHERE b.workspace_id = $1 AND b.instance_id = $2 AND b.owner = 'runtime' AND b.state = 'available'
		ORDER BY b.created_at DESC, b.id DESC`

	backups, err := collect(ctx, handler.pool, scanBackup, query, workspace, instance)

	if err != nil {
		return err
	}

	cutoff := time.Now().Add(-time.Duration(settings.RetentionDays) * 24 * time.Hour)

	for index, backup := range backups {
		if backup.Protected {
			continue
		}

		if index < settings.RetentionCount || backup.CreatedAt.After(cutoff) {
			continue
		}

		var inUse bool

		if err := handler.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM backup_restores WHERE workspace_id = $1 AND backup_id = $2
				AND state IN ('staging', 'manifest', 'queued', 'restoring', 'restored', 'accepting', 'undoing'))`,
			workspace, backup.ID,
		).Scan(&inUse); err != nil {
			return err
		}

		if inUse {
			continue
		}

		if err := handler.removeBackup(ctx, workspace, backup.ID, "retention", false); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) removeFailedBackups(ctx context.Context, workspace uuid.UUID) error {
	const query = `
		SELECT ` + backupColumns + ` FROM backups b
		WHERE b.workspace_id = $1 AND b.owner = 'runtime' AND b.state = 'failed'
			AND b.created_at < now() - $2::interval LIMIT 100`

	old, err := collect(ctx, handler.pool, scanBackup, query, workspace, failedRetention)

	if err != nil {
		return err
	}

	for _, backup := range old {
		if backup.Protected {
			continue
		}

		if err := handler.removeBackup(ctx, workspace, backup.ID, "failed_expired", false); err != nil {
			return err
		}
	}

	return nil
}
