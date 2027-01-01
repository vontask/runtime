-- +goose Up

-- The mode that a deployment chose for its change hooks. Without one, the configured modes apply.
ALTER TABLE deployments ADD COLUMN change_hooks text CHECK (change_hooks IN ('skip', 'automatic', 'deferred'));

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase', 'run-hooks'));

-- Which change hooks a command runs, and what became of each one that an operation met.
ALTER TABLE operations
    ADD COLUMN hook_selection jsonb CHECK (hook_selection IS NULL OR kind = 'run-hooks'),
    ADD COLUMN change_hooks jsonb NOT NULL DEFAULT '[]';

ALTER TABLE instance_observations ADD COLUMN pending_hooks jsonb NOT NULL DEFAULT '[]';

ALTER TABLE bulk_operations DROP CONSTRAINT bulk_operations_action_check;
ALTER TABLE bulk_operations ADD CONSTRAINT bulk_operations_action_check
    CHECK (action IN ('start', 'stop', 'restart', 'run-hooks'));

ALTER TABLE bulk_operations
    ADD COLUMN hook_selection jsonb CHECK ((action = 'run-hooks') = (hook_selection IS NOT NULL));

-- +goose Down

DELETE FROM bulk_operations WHERE action = 'run-hooks';

ALTER TABLE bulk_operations DROP COLUMN hook_selection;
ALTER TABLE bulk_operations DROP CONSTRAINT bulk_operations_action_check;
ALTER TABLE bulk_operations ADD CONSTRAINT bulk_operations_action_check
    CHECK (action IN ('start', 'stop', 'restart'));

ALTER TABLE instance_observations DROP COLUMN pending_hooks;

DELETE FROM operations WHERE kind = 'run-hooks';

ALTER TABLE operations DROP COLUMN change_hooks, DROP COLUMN hook_selection;
ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase'));

ALTER TABLE deployments DROP COLUMN change_hooks;
