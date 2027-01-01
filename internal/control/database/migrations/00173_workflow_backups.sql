-- +goose Up

-- 00163 rebuilt this constraint without the source that 00158 had added, so every workflow backup step was refused.
ALTER TABLE backups DROP CONSTRAINT backups_source_check;
ALTER TABLE backups ADD CONSTRAINT backups_source_check CHECK (source IN ('manual', 'policy', 'workflow', 'import'));

-- +goose Down

UPDATE backups SET source = 'manual' WHERE source = 'workflow';
ALTER TABLE backups DROP CONSTRAINT backups_source_check;
ALTER TABLE backups ADD CONSTRAINT backups_source_check CHECK (source IN ('manual', 'policy', 'import'));
