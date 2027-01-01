-- +goose Up

-- A relocation copies while the source runs, stops it, and finishes with an incremental pass in settling.
ALTER TABLE instance_migrations DROP CONSTRAINT instance_migrations_state_check;

ALTER TABLE instance_migrations ADD CONSTRAINT instance_migrations_state_check CHECK (state IN (
    'reserving', 'stopping', 'copying', 'switching', 'settling', 'starting', 'started', 'accepted', 'failed',
    'cancelled'
));

ALTER TABLE instance_migrations
    ADD COLUMN final_transfer_id uuid,
    ADD COLUMN settle_deadline timestamptz,
    ADD COLUMN list_digest text,
    ADD COLUMN entries bigint CHECK (entries >= 0),
    ADD COLUMN bytes bigint CHECK (bytes >= 0),
    ADD CONSTRAINT instance_migrations_final_transfer_fkey
        FOREIGN KEY (workspace_id, final_transfer_id) REFERENCES transfers (workspace_id, id);

CREATE INDEX instance_migrations_final_transfer ON instance_migrations (final_transfer_id)
    WHERE final_transfer_id IS NOT NULL;

-- The verified list digest, entry count, and total bytes of a tree pass.
ALTER TABLE transfers
    ADD COLUMN tree_list_digest text,
    ADD COLUMN tree_entries bigint,
    ADD COLUMN tree_bytes bigint;

-- A relocation stop records that the source must stay stopped until a later operation or generation starts it.
ALTER TABLE operations
    ADD COLUMN quiesce boolean NOT NULL DEFAULT false;

-- +goose Down

ALTER TABLE operations DROP COLUMN quiesce;

ALTER TABLE transfers
    DROP COLUMN tree_bytes,
    DROP COLUMN tree_entries,
    DROP COLUMN tree_list_digest;

DROP INDEX instance_migrations_final_transfer;

ALTER TABLE instance_migrations
    DROP CONSTRAINT instance_migrations_final_transfer_fkey,
    DROP COLUMN bytes,
    DROP COLUMN entries,
    DROP COLUMN list_digest,
    DROP COLUMN settle_deadline,
    DROP COLUMN final_transfer_id;

ALTER TABLE instance_migrations DROP CONSTRAINT instance_migrations_state_check;

ALTER TABLE instance_migrations ADD CONSTRAINT instance_migrations_state_check CHECK (state IN (
    'reserving', 'stopping', 'copying', 'switching', 'starting', 'started', 'accepted', 'failed', 'cancelled'
));
