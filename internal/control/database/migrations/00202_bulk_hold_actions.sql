-- +goose Up

-- The migration for change hooks replaced the list without the actions that holds had added.
ALTER TABLE bulk_operations DROP CONSTRAINT bulk_operations_action_check;
ALTER TABLE bulk_operations ADD CONSTRAINT bulk_operations_action_check
    CHECK (action IN ('start', 'stop', 'restart', 'hold', 'release', 'run-hooks'));

-- +goose Down

DELETE FROM bulk_operations WHERE action IN ('hold', 'release');

ALTER TABLE bulk_operations DROP CONSTRAINT bulk_operations_action_check;
ALTER TABLE bulk_operations ADD CONSTRAINT bulk_operations_action_check
    CHECK (action IN ('start', 'stop', 'restart', 'run-hooks'));
