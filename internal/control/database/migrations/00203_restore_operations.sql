-- +goose Up

-- The migration for change hooks replaced the list without the kind that restores had added, so none could be queued.
ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check CHECK (kind IN (
    'deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase', 'restore', 'run-hooks'
));

-- +goose Down

-- The wider list stays, because recorded restores would violate the previous one.
SELECT 1;
