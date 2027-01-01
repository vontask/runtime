-- +goose Up

ALTER TABLE datastore_operations DROP CONSTRAINT datastore_operations_action_check;
ALTER TABLE datastore_operations ADD CONSTRAINT datastore_operations_action_check
    CHECK (action IN ('create', 'adopt', 'archive', 'remove', 'rotate_credential', 'retire_credential'));

-- +goose Down

DELETE FROM datastore_operations WHERE action IN ('rotate_credential', 'retire_credential');
ALTER TABLE datastore_operations DROP CONSTRAINT datastore_operations_action_check;
ALTER TABLE datastore_operations ADD CONSTRAINT datastore_operations_action_check
    CHECK (action IN ('create', 'adopt', 'archive', 'remove'));
