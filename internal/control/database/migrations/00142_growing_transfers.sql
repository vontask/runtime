-- +goose Up

-- The size of an archive is known only once all of it is written, but its parts have a size from the beginning.
ALTER TABLE transfers
    DROP CONSTRAINT transfers_check3,
    DROP CONSTRAINT transfers_check4,
    ADD CONSTRAINT transfers_part_size CHECK (size IS NULL OR part_size IS NOT NULL),
    ADD CONSTRAINT transfers_received CHECK (received = 0 OR part_size IS NOT NULL AND (size IS NULL OR received <= size));

-- Identical uploads continue each other, and an instance shows the transfers of its files.
CREATE INDEX transfer_ends_instance ON transfer_ends (instance_id) WHERE instance_id IS NOT NULL;

-- +goose Down

DELETE FROM transfers WHERE size IS NULL AND part_size IS NOT NULL;

DROP INDEX transfer_ends_instance;

ALTER TABLE transfers
    DROP CONSTRAINT transfers_part_size,
    DROP CONSTRAINT transfers_received,
    ADD CONSTRAINT transfers_check3 CHECK (num_nonnulls(size, part_size) IN (0, 2)),
    ADD CONSTRAINT transfers_check4 CHECK (received <= coalesce(size, 0));
