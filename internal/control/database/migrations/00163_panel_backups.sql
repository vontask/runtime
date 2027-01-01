-- +goose Up

-- Panel backups imported by reference. The panel owns the original archive until a handover copies it into the
-- backups purpose, so its metadata and original location stay beside the record.
ALTER TABLE backups
    ADD COLUMN external_panel text CHECK (external_panel IN ('pterodactyl', 'pelican')),
    ADD COLUMN external_uuid uuid,
    ADD COLUMN external_server uuid,
    ADD COLUMN external_name text,
    ADD COLUMN external_checksum text,
    ADD COLUMN external_size bigint CHECK (external_size >= 0),
    ADD COLUMN external_locked boolean NOT NULL DEFAULT false,
    ADD COLUMN external_completed_at timestamptz,
    ADD COLUMN external_ignored_files text[] NOT NULL DEFAULT '{}',
    ADD COLUMN external_verified_at timestamptz,
    ADD COLUMN original_profile text,
    ADD COLUMN original_key text,
    ADD COLUMN handover_at timestamptz,
    ADD COLUMN handover_by_name text,
    ADD CONSTRAINT backups_external_fields CHECK (
        external_uuid IS NULL OR (
            external_panel IS NOT NULL AND external_server IS NOT NULL AND external_name IS NOT NULL
            AND external_size IS NOT NULL AND external_completed_at IS NOT NULL
        ));

ALTER TABLE backups DROP CONSTRAINT backups_state_check;
ALTER TABLE backups DROP CONSTRAINT backups_source_check;
ALTER TABLE backups DROP CONSTRAINT backups_check;

ALTER TABLE backups ADD CONSTRAINT backups_state_check CHECK (state IN (
    'creating', 'uploading', 'verifying', 'available', 'failed', 'deleting', 'missing', 'archived'
));

ALTER TABLE backups ADD CONSTRAINT backups_source_check CHECK (source IN ('manual', 'policy', 'import'));

-- An external record keeps verified archive metadata and the digest of its derived manifest. Only Runtime owns the
-- manifest object, so the manifest location is required once the archive has been handed over.
ALTER TABLE backups ADD CONSTRAINT backups_available_check CHECK (
    state <> 'available' OR (
        archive_profile IS NOT NULL AND archive_key IS NOT NULL AND archive_digest IS NOT NULL
        AND archive_size IS NOT NULL AND manifest_digest IS NOT NULL AND manifest_size IS NOT NULL
        AND (owner = 'external' OR (
            manifest_profile IS NOT NULL AND manifest_key IS NOT NULL
        ))
    ));

CREATE UNIQUE INDEX backups_external ON backups (workspace_id, instance_id, external_panel, external_uuid)
    WHERE external_uuid IS NOT NULL;

-- +goose Down

DROP INDEX backups_external;

ALTER TABLE backups DROP CONSTRAINT backups_available_check;
ALTER TABLE backups DROP CONSTRAINT backups_source_check;
ALTER TABLE backups DROP CONSTRAINT backups_state_check;
ALTER TABLE backups DROP CONSTRAINT backups_external_fields;

UPDATE backups SET source = 'manual' WHERE source = 'import';
UPDATE backups SET state = 'failed', code = coalesce(code, 'external_unsupported') WHERE state IN ('missing', 'archived');
UPDATE backups SET state = 'failed', code = coalesce(code, 'external_manifest_unsupported')
    WHERE state = 'available' AND (manifest_profile IS NULL OR manifest_key IS NULL);

ALTER TABLE backups ADD CONSTRAINT backups_state_check CHECK (state IN (
    'creating', 'uploading', 'verifying', 'available', 'failed', 'deleting'
));
ALTER TABLE backups ADD CONSTRAINT backups_source_check CHECK (source IN ('manual', 'policy'));
ALTER TABLE backups ADD CONSTRAINT backups_check CHECK (state <> 'available' OR (
    archive_profile IS NOT NULL AND archive_key IS NOT NULL AND archive_digest IS NOT NULL
    AND archive_size IS NOT NULL AND manifest_profile IS NOT NULL AND manifest_key IS NOT NULL
    AND manifest_digest IS NOT NULL AND manifest_size IS NOT NULL));

ALTER TABLE backups
    DROP COLUMN handover_by_name,
    DROP COLUMN handover_at,
    DROP COLUMN original_key,
    DROP COLUMN original_profile,
    DROP COLUMN external_verified_at,
    DROP COLUMN external_ignored_files,
    DROP COLUMN external_completed_at,
    DROP COLUMN external_locked,
    DROP COLUMN external_size,
    DROP COLUMN external_checksum,
    DROP COLUMN external_name,
    DROP COLUMN external_server,
    DROP COLUMN external_uuid,
    DROP COLUMN external_panel;
