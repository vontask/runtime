package backups

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/storage"
)

const copyChunk = 16 << 20

// HandoverInput names where a handover puts its copy. Empty uses the profile assigned to backups.
type HandoverInput struct {
	Profile string
}

func (handler *Handler) handoverBackup(
	ctx context.Context,
	workspace, backupID uuid.UUID,
	input HandoverInput,
) (*backupRow, error) {
	backup, err := findBackup(ctx, handler.pool, workspace, backupID, false)

	if err != nil {
		return nil, err
	}

	if err := requireBackup(ctx, handler.pool, backup, access.BackupDelete); err != nil {
		return nil, err
	}

	if backup.Owner != "external" {
		return nil, fault.Conflict("backup_not_external", "Only an external backup can be handed over to Runtime.")
	}

	switch backup.State {
	case "missing":
		return nil, fault.Conflict("backup_missing", "The original archive of this external backup is not available.")
	case "archived":
		return nil, fault.Conflict("backup_archived", "The original archive is in a storage class that has to be requested first.")
	}

	if backup.State != "available" || backup.ArchiveProfile == nil || backup.ArchiveKey == nil ||
		backup.ArchiveDigest == nil || backup.ArchiveSize == nil || backup.ManifestDigest == nil ||
		backup.ManifestSize == nil {
		return nil, fault.Conflict("backup_unavailable", "Only a verified backup can be handed over.")
	}

	if handler.sources == nil {
		return nil, fault.Unavailable(
			"storage_missing", "This installation has no storage configured for imports.", nil,
		)
	}

	source, err := handler.sources.Find(ctx, workspace, *backup.ArchiveProfile)

	if err != nil {
		return nil, err
	}

	target, err := handler.place(ctx, input.Profile)

	if err != nil {
		return nil, err
	}

	expectedDigest := *backup.ArchiveDigest
	expectedSize := *backup.ArchiveSize
	expectedManifestDigest := *backup.ManifestDigest
	expectedManifestSize := *backup.ManifestSize

	archiveKey := target.Key(workspace, "archive", uuid.NewString())
	manifestKey := target.Key(workspace, "manifest", uuid.NewString())

	removeCopies := func() {
		_ = target.Discard(ctx, archiveKey)
		_ = target.Discard(ctx, manifestKey)
	}

	copied := false

	defer func() {
		if !copied {
			removeCopies()
		}
	}()

	if err := copyStored(ctx, source, *backup.ArchiveKey, target, archiveKey, expectedDigest, expectedSize); err != nil {
		return nil, err
	}

	scan, err := rescanPanelArchive(ctx, source, *backup.ArchiveKey, archiveLimits{Entries: handler.entries, Bytes: handler.bytes})

	if err != nil {
		return nil, err
	}

	if scan.Digest != expectedDigest || scan.Size != expectedSize ||
		scan.ManifestDigest != expectedManifestDigest || scan.ManifestSize != expectedManifestSize {
		return nil, fault.Conflict(
			"backup_changed", "The archive changed while it was being copied. Import it again.",
		)
	}

	if err := copyBytes(ctx, target, manifestKey, scan.Manifest, expectedManifestDigest, expectedManifestSize); err != nil {
		return nil, err
	}

	author := access.Current(ctx)
	var handed *backupRow

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := findBackup(ctx, tx, workspace, backupID, true)

		if err != nil {
			return err
		}

		if current.Owner != "external" || current.State != "available" ||
			current.ArchiveProfile == nil || current.ArchiveKey == nil ||
			current.ArchiveDigest == nil || current.ArchiveSize == nil ||
			*current.ArchiveProfile != *backup.ArchiveProfile || *current.ArchiveKey != *backup.ArchiveKey ||
			*current.ArchiveDigest != expectedDigest || *current.ArchiveSize != expectedSize ||
			value(current.ExternalChecksum) != value(backup.ExternalChecksum) {
			return fault.Conflict("backup_changed", "The backup changed while it was being handed over.")
		}

		_, err = tx.Exec(ctx, `
			UPDATE backups SET owner = 'runtime', original_profile = archive_profile, original_key = archive_key,
				archive_profile = $3, archive_key = $4, archive_digest = $5, archive_size = $6,
				manifest_profile = $3, manifest_key = $7, manifest_digest = $8, manifest_size = $9,
				protected = protected OR external_locked, handover_at = now(), handover_by_name = $10,
				code = NULL, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`,
			workspace, backupID, target.Profile, archiveKey, expectedDigest, expectedSize, manifestKey,
			expectedManifestDigest, expectedManifestSize, author.Name,
		)

		if err != nil {
			return err
		}

		handed, err = findBackup(ctx, tx, workspace, backupID, false)

		if err != nil {
			return err
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "backup.handed_over", Kind: "backup", Resource: backupID,
			Scope: backup.Application, Environment: &backup.Environment,
			Details: map[string]any{
				"instanceId": backup.Instance, "fromProfile": *backup.ArchiveProfile, "toProfile": target.Profile,
				"size": expectedSize, "digest": expectedDigest, "manifestDigest": expectedManifestDigest,
				"locked": backup.ExternalLocked,
			},
		}); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.changed", backupID, backup.Application, &backup.Environment)
	})

	if err != nil {
		return nil, err
	}

	copied = true

	return handed, nil
}

func rescanPanelArchive(
	ctx context.Context,
	source asset.Store,
	key string,
	limits archiveLimits,
) (*archiveScan, error) {
	content, err := source.Open(ctx, key, 0)

	if errors.Is(err, asset.ErrMissing) {
		return nil, fault.Conflict("backup_missing", "The original archive of this external backup is not available.")
	}

	if err != nil {
		return nil, storage.Unavailable("storage_unavailable", "The import storage could not complete the request. Try again.", err)
	}

	scan, scanErr := scanPanelArchive(ctx, content, "", limits)
	closeErr := content.Close()

	if scanErr != nil {
		var failure *fault.Error

		if errors.As(scanErr, &failure) || errors.Is(scanErr, context.Canceled) || errors.Is(scanErr, context.DeadlineExceeded) {
			return nil, scanErr
		}

		return nil, storage.Unavailable("storage_unavailable", "The import storage could not complete the request. Try again.", scanErr)
	}

	if closeErr != nil {
		return nil, closeErr
	}

	return scan, nil
}

func copyStored(
	ctx context.Context,
	source asset.Store,
	sourceKey string,
	target asset.Store,
	targetKey, expectedDigest string,
	expectedSize int64,
) error {
	content, err := source.Open(ctx, sourceKey, 0)

	if errors.Is(err, asset.ErrMissing) {
		return fault.Conflict("backup_missing", "The original archive of this external backup is not available.")
	}

	if err != nil {
		return storage.Unavailable("storage_unavailable", "The import storage could not complete the request. Try again.", err)
	}

	defer content.Close()

	return copyStream(ctx, target, targetKey, content, expectedDigest, expectedSize)
}

func copyBytes(
	ctx context.Context,
	target asset.Store,
	targetKey string,
	content []byte,
	expectedDigest string,
	expectedSize int64,
) error {
	return copyStream(ctx, target, targetKey, bytes.NewReader(content), expectedDigest, expectedSize)
}

func copyStream(
	ctx context.Context,
	target asset.Store,
	targetKey string,
	source io.Reader,
	expectedDigest string,
	expectedSize int64,
) error {
	session, err := target.Begin(ctx, targetKey)

	if err != nil {
		return storage.Unavailable("storage_unavailable", "The backup storage could not complete the request. Try again.", err)
	}

	whole := sha256.New()
	tags := make([]string, 0, (expectedSize+copyChunk-1)/copyChunk)
	buffer := make([]byte, copyChunk)
	written := int64(0)
	number := 1

	for written < expectedSize {
		want := int(min(int64(copyChunk), expectedSize-written))
		count, readErr := io.ReadFull(source, buffer[:want])

		if readErr != nil {
			_ = target.Discard(ctx, targetKey)

			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				return fault.Unprocessable("digest_mismatch", "The archive is shorter than its record.")
			}

			return storage.Unavailable("storage_unavailable", "The storage could not complete the request. Try again.", readErr)
		}

		content := buffer[:count]
		_, _ = whole.Write(content)
		sum := sha256.Sum256(content)
		tag, err := target.Stream(
			ctx,
			asset.Part{Key: targetKey, Session: session, Number: number, Offset: written},
			int64(count), hex.EncodeToString(sum[:]), bytes.NewReader(content),
		)

		if err != nil {
			_ = target.Discard(ctx, targetKey)

			return storage.Unavailable("storage_unavailable", "The backup storage could not complete the request. Try again.", err)
		}

		tags = append(tags, tag)
		written += int64(count)
		number++
	}

	var extra [1]byte

	if count, _ := source.Read(extra[:]); count > 0 {
		_ = target.Discard(ctx, targetKey)

		return fault.Unprocessable("digest_mismatch", "The archive is longer than its record.")
	}

	if written != expectedSize || hex.EncodeToString(whole.Sum(nil)) != expectedDigest {
		_ = target.Discard(ctx, targetKey)

		return fault.Unprocessable("digest_mismatch", "The archive does not match its verified digest.")
	}

	if err := target.Finish(ctx, asset.Whole{Key: targetKey, Session: session, Tags: tags, Size: written}); err != nil {
		_ = target.Discard(ctx, targetKey)

		return storage.Unavailable("storage_unavailable", "The backup storage could not complete the request. Try again.", err)
	}

	return nil
}
