-- +goose Up

-- Deleting a backup policy must clear only the backup's policy reference. A composite foreign key with an
-- unqualified ON DELETE SET NULL also clears workspace_id, which is not nullable.
ALTER TABLE backups DROP CONSTRAINT backups_workspace_id_policy_id_fkey;
ALTER TABLE backups ADD CONSTRAINT backups_workspace_id_policy_id_fkey
    FOREIGN KEY (workspace_id, policy_id) REFERENCES backup_policies (workspace_id, id)
    ON DELETE SET NULL (policy_id);

-- +goose Down

ALTER TABLE backups DROP CONSTRAINT backups_workspace_id_policy_id_fkey;
ALTER TABLE backups ADD CONSTRAINT backups_workspace_id_policy_id_fkey
    FOREIGN KEY (workspace_id, policy_id) REFERENCES backup_policies (workspace_id, id)
    ON DELETE SET NULL;
