-- +goose Up

-- The volume names a backup request selected. An empty array means every persistent volume of the instance at the
-- time of creation. The manifest records the volumes that were actually archived, including empty ones.
ALTER TABLE backups ADD COLUMN volumes text[] NOT NULL DEFAULT '{}';

-- +goose Down

ALTER TABLE backups DROP COLUMN volumes;
