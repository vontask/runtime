-- +goose Up

ALTER TABLE backup_restores DROP CONSTRAINT backup_restores_state_check;
ALTER TABLE backup_restores ADD CONSTRAINT backup_restores_state_check CHECK (state IN (
    'staging', 'manifest', 'queued', 'restoring', 'restored', 'accepting', 'accepted', 'undoing', 'undone', 'failed',
    'cancelled'
));

ALTER TABLE backup_restores
    -- The size of the backup outlives its record, because an accepted restore does not keep the backup.
    ADD COLUMN size bigint NOT NULL DEFAULT 0,
    -- When the agent was last permitted to replace data. Without it, the restore never touched the instance.
    ADD COLUMN permitted_at timestamptz,
    -- When the operation ended that replaced the data. Later changes to the same places forbid an undo.
    ADD COLUMN swapped_at timestamptz,
    -- The machine and placement that hold the data put aside. It does not follow the instance elsewhere.
    ADD COLUMN agent_id uuid,
    ADD COLUMN placement bigint,
    ADD COLUMN kept boolean NOT NULL DEFAULT false,
    ADD COLUMN undoable boolean NOT NULL DEFAULT false,
    ADD COLUMN kept_until timestamptz,
    ADD COLUMN undo_from text CHECK (undo_from IN ('restored', 'accepted', 'failed')),
    ADD COLUMN undo_reason text,
    ADD COLUMN undone_by_name text,
    ADD COLUMN undone_at timestamptz,
    ADD COLUMN deletion_id uuid,
    ADD COLUMN deletion_reason text CHECK (deletion_reason IN ('requested', 'expired')),
    ADD COLUMN deletion_after timestamptz,
    ADD COLUMN deleted_at timestamptz;

UPDATE backup_restores r SET size = coalesce(b.archive_size, 0) + coalesce(b.manifest_size, 0)
FROM backups b WHERE b.workspace_id = r.workspace_id AND b.id = r.backup_id;

-- Agents did not yet record how to undo a restore, so these can only be accepted.
UPDATE backup_restores r SET kept = true, agent_id = i.agent_id, placement = i.placement, swapped_at = r.finished_at
FROM instances i WHERE i.id = r.instance_id AND r.state IN ('restored', 'accepting');

CREATE INDEX backup_restores_kept ON backup_restores (kept_until) WHERE kept;

-- +goose Down

UPDATE backup_restores SET state = 'accepted' WHERE state IN ('undoing', 'undone');

DROP INDEX backup_restores_kept;

ALTER TABLE backup_restores
    DROP COLUMN size, DROP COLUMN permitted_at, DROP COLUMN swapped_at, DROP COLUMN agent_id, DROP COLUMN placement,
    DROP COLUMN kept, DROP COLUMN undoable, DROP COLUMN kept_until, DROP COLUMN undo_from, DROP COLUMN undo_reason,
    DROP COLUMN undone_by_name, DROP COLUMN undone_at, DROP COLUMN deletion_id, DROP COLUMN deletion_reason,
    DROP COLUMN deletion_after, DROP COLUMN deleted_at;

ALTER TABLE backup_restores DROP CONSTRAINT backup_restores_state_check;
ALTER TABLE backup_restores ADD CONSTRAINT backup_restores_state_check CHECK (state IN (
    'staging', 'manifest', 'queued', 'restoring', 'restored', 'accepting', 'accepted', 'failed', 'cancelled'
));
