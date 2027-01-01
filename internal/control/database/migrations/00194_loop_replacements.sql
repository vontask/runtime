-- +goose Up

-- The unmanaged file that took the place of a missing asset under another name, with its path, digest, and size.
ALTER TABLE loop_changes ADD COLUMN successor jsonb
    CHECK (successor IS NULL OR (form = 'missing' AND jsonb_typeof(successor) = 'object'));

-- +goose Down

ALTER TABLE loop_changes DROP COLUMN successor;
