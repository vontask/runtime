package backups

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/storage"
)

// ImportInput describes one Pterodactyl or Pelican backup found by reference in an import profile.
type ImportInput struct {
	InstanceID uuid.UUID

	Panel string

	PanelBackupID uuid.UUID

	ServerID uuid.UUID

	Name string

	Size int64

	Checksum string

	CompletedAt time.Time

	Locked bool

	IgnoredFiles []string

	Profile string

	Key string
}

func safeImportKey(key string) bool {
	if key == "" || strings.HasPrefix(key, "/") || strings.HasPrefix(key, "..") ||
		strings.Contains(key, "\\") {
		return false
	}

	for _, segment := range strings.Split(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}

	return true
}

func validateImport(input ImportInput) error {
	if input.Panel != "pterodactyl" && input.Panel != "pelican" {
		return fault.Invalid("The panel must be pterodactyl or pelican.").
			Detailed(map[string]any{"field": "panel"})
	}

	if input.PanelBackupID == uuid.Nil {
		return fault.Invalid("A panel backup identifier is required.").
			Detailed(map[string]any{"field": "panelBackupId"})
	}

	if input.ServerID == uuid.Nil {
		return fault.Invalid("A panel server identifier is required.").
			Detailed(map[string]any{"field": "serverId"})
	}

	name := strings.TrimSpace(input.Name)

	if name == "" || len(name) > 255 {
		return fault.Invalid("A backup name must have between 1 and 255 characters.").
			Detailed(map[string]any{"field": "name"})
	}

	if input.Size < 0 {
		return fault.Invalid("The recorded size cannot be negative.").
			Detailed(map[string]any{"field": "size"})
	}

	if input.CompletedAt.IsZero() {
		return fault.Invalid("A completed time is required.").
			Detailed(map[string]any{"field": "completedAt"})
	}

	if strings.TrimSpace(input.Profile) == "" {
		return fault.Invalid("An import profile is required.").
			Detailed(map[string]any{"field": "profile"})
	}

	if !safeImportKey(input.Key) {
		return fault.Invalid("The archive key must be a safe relative path.").
			Detailed(map[string]any{"field": "key"})
	}

	if _, _, err := parsePanelChecksum(input.Checksum); err != nil {
		return err
	}

	return nil
}

func checksumPointer(checksum string) *string {
	trimmed := strings.TrimSpace(checksum)

	if trimmed == "" {
		return nil
	}

	return &trimmed
}

func (handler *Handler) importBackup(
	ctx context.Context,
	workspace uuid.UUID,
	input ImportInput,
) (*backupRow, bool, error) {
	if err := validateImport(input); err != nil {
		return nil, false, err
	}

	info, err := loadInstance(ctx, handler.pool, workspace, input.InstanceID)

	if err != nil {
		return nil, false, err
	}

	if err := requireInstance(ctx, handler.pool, workspace, info, access.BackupCreate); err != nil {
		return nil, false, err
	}

	if handler.sources == nil {
		return nil, false, fault.Unavailable(
			"storage_missing", "This installation has no storage configured for imports.", nil,
		)
	}

	place, err := handler.sources.Find(ctx, workspace, input.Profile)

	if err != nil {
		return nil, false, err
	}

	var scan *archiveScan
	var missing bool

	measured, err := place.Measure(ctx, input.Key)

	if errors.Is(err, asset.ErrMissing) {
		missing = true
	} else if err != nil {
		return nil, false, storage.Unavailable("storage_unavailable", "The import storage could not complete the request. Try again.", err)
	} else if measured != input.Size {
		return nil, false, fault.Unprocessable(
			"size_mismatch", "The archive size differs from the size recorded by the panel.",
		)
	}

	if !missing {
		content, err := place.Open(ctx, input.Key, 0)

		if errors.Is(err, asset.ErrMissing) {
			missing = true
		} else if err != nil {
			return nil, false, storage.Unavailable("storage_unavailable", "The import storage could not complete the request. Try again.", err)
		} else {
			scan, err = scanPanelArchive(ctx, content, input.Checksum, archiveLimits{Entries: handler.entries, Bytes: handler.bytes})
			closeErr := content.Close()

			if err == nil {
				err = closeErr
			}

			if err != nil {
				var failure *fault.Error

				if errors.As(err, &failure) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return nil, false, err
				}

				return nil, false, storage.Unavailable("storage_unavailable", "The import storage could not complete the request. Try again.", err)
			}

			if scan.Size != input.Size {
				return nil, false, fault.Unprocessable(
					"size_mismatch", "The archive size differs from the size recorded by the panel.",
				)
			}
		}
	}

	author := access.Current(ctx)
	checksum := checksumPointer(input.Checksum)
	ignored := input.IgnoredFiles

	if ignored == nil {
		ignored = []string{}
	}

	state := "available"
	var code *string
	var archiveDigest, manifestDigest *string
	var archiveSize, manifestSize *int64
	verifiedAt := new(time.Time)
	*verifiedAt = time.Now()

	if missing {
		state = "missing"
		missingCode := "backup_missing"
		code = &missingCode
		archiveDigest, archiveSize, manifestDigest, manifestSize = nil, nil, nil, nil
		verifiedAt = nil
	} else {
		archiveDigest = &scan.Digest
		archiveSize = &scan.Size
		manifestDigest = &scan.ManifestDigest
		manifestSize = &scan.ManifestSize
	}

	var imported *backupRow
	created := false

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		const serialise = "SELECT pg_advisory_xact_lock(hashtextextended('backup-import' || $1::text, 0))"

		key := workspace.String() + "/" + input.InstanceID.String() + "/" + input.Panel + "/" + input.PanelBackupID.String()

		if _, err := tx.Exec(ctx, serialise, key); err != nil {
			return err
		}

		if err := storage.Retain(ctx, tx, workspace, input.Profile); err != nil {
			return err
		}

		existing, err := collect(ctx, tx, scanBackup,
			"SELECT "+backupColumns+` FROM backups b
			WHERE b.workspace_id = $1 AND b.instance_id = $2 AND b.external_panel = $3 AND b.external_uuid = $4
			FOR UPDATE OF b`,
			workspace, input.InstanceID, input.Panel, input.PanelBackupID,
		)

		if err != nil {
			return err
		}

		if len(existing) > 0 {
			current := existing[0]

			if current.Owner == "external" {
				_, err = tx.Exec(ctx, `
					UPDATE backups SET source = 'import', owner = 'external', label = $3, protected = protected OR $4,
						state = $5, code = $6, archive_profile = $7, archive_key = $8,
						archive_digest = coalesce($9, archive_digest), archive_size = coalesce($10, archive_size),
						manifest_digest = coalesce($11, manifest_digest), manifest_size = coalesce($12, manifest_size),
						external_panel = $13, external_uuid = $14, external_server = $15, external_name = $16,
						external_checksum = $17, external_size = $18, external_locked = $19,
						external_completed_at = $20, external_ignored_files = $21, external_verified_at = $22,
						completed_at = CASE WHEN $5 = 'available' THEN now() ELSE completed_at END, updated_at = now()
					WHERE workspace_id = $1 AND id = $2`,
					workspace, current.ID, input.Name, input.Locked, state, code, input.Profile, input.Key,
					archiveDigest, archiveSize, manifestDigest, manifestSize, input.Panel, input.PanelBackupID,
					input.ServerID, input.Name, checksum, input.Size, input.Locked, input.CompletedAt, ignored,
					verifiedAt,
				)

				if err != nil {
					return err
				}
			} else {
				// A handed-over backup keeps its Runtime archive and ownership. A repeated import only refreshes the
				// panel metadata and keeps a locked backup protected.
				_, err = tx.Exec(ctx, `
					UPDATE backups SET label = coalesce(label, $3), protected = protected OR $4,
						external_panel = $5, external_uuid = $6, external_server = $7, external_name = $8,
						external_checksum = $9, external_size = $10, external_locked = $11,
						external_completed_at = $12, external_ignored_files = $13, external_verified_at = $14,
						updated_at = now()
					WHERE workspace_id = $1 AND id = $2`,
					workspace, current.ID, input.Name, input.Locked, input.Panel, input.PanelBackupID,
					input.ServerID, input.Name, checksum, input.Size, input.Locked, input.CompletedAt, ignored,
					verifiedAt,
				)

				if err != nil {
					return err
				}
			}

			imported, err = findBackup(ctx, tx, workspace, current.ID, false)

			if err != nil {
				return err
			}
		} else {
			if err := quotas.Check(ctx, tx, quotas.Request{
				Workspace: workspace, Resource: quotas.ResourceBackups, Scope: info.Application, Amount: 1,
			}); err != nil {
				return err
			}

			if err := quotas.Check(ctx, tx, quotas.Request{
				Workspace: workspace, Resource: quotas.ResourceBackupBytes, Scope: info.Application,
				Amount: value(archiveSize) + value(manifestSize),
			}); err != nil {
				return err
			}

			id, err := uuid.NewV7()

			if err != nil {
				return err
			}

			var completedAt *time.Time

			if state == "available" {
				now := time.Now()
				completedAt = &now
			}

			_, err = tx.Exec(ctx, `
				INSERT INTO backups (id, workspace_id, instance_id, application_id, environment_id, source, owner, label,
					protected, state, code, running, archive_profile, archive_key, archive_digest, archive_size,
					manifest_digest, manifest_size, external_panel, external_uuid, external_server, external_name,
					external_checksum, external_size, external_locked, external_completed_at, external_ignored_files,
					external_verified_at, author_kind, author_id, author_name, completed_at)
				VALUES ($1, $2, $3, $4, $5, 'import', 'external', $6, $7, $8, $9, false, $10, $11, $12, $13, $14, $15,
					$16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29)`,
				id, workspace, input.InstanceID, info.Application, info.Environment, input.Name, input.Locked, state,
				code, input.Profile, input.Key, archiveDigest, archiveSize, manifestDigest, manifestSize, input.Panel,
				input.PanelBackupID, input.ServerID, input.Name, checksum, input.Size, input.Locked,
				input.CompletedAt, ignored, verifiedAt, author.Kind, author.ID, author.Name, completedAt,
			)

			if err != nil {
				return err
			}

			created = true
			imported, err = findBackup(ctx, tx, workspace, id, false)

			if err != nil {
				return err
			}
		}

		record := audit.Record{
			Workspace: workspace, Action: "backup.imported", Kind: "backup", Resource: imported.ID,
			Scope: info.Application, Environment: &info.Environment,
			Details: map[string]any{
				"instanceId": input.InstanceID, "panel": input.Panel, "panelBackupId": input.PanelBackupID,
				"serverId": input.ServerID, "profile": input.Profile, "state": state,
				"checksumVerified": scan != nil && scan.ChecksumVerified, "locked": input.Locked,
				"created": created,
			},
		}

		if code != nil {
			record.Outcome = audit.Failed
			record.Code = *code
		}

		if err := audit.Write(ctx, tx, record); err != nil {
			return err
		}

		return handler.appendChanged(ctx, tx, workspace, "backup.changed", imported.ID, info.Application, &info.Environment)
	})

	if err != nil {
		return nil, false, err
	}

	return imported, created, nil
}
