-- +goose Up

-- The identity that the application sees in place of the instance's own. An imported server keeps its UUID this way.
-- The time of a change stays until a deployment that began afterwards has succeeded.
ALTER TABLE instances
    ADD COLUMN server_uuid uuid,
    ADD COLUMN server_uuid_changed_at timestamptz;

-- Two instances of a workspace never claim one identity. A removed instance gives its own up.
CREATE UNIQUE INDEX instances_server_uuid ON instances (workspace_id, server_uuid)
    WHERE server_uuid IS NOT NULL AND removed_at IS NULL;

-- How a person prefers to search files, as the API describes it. The limits are checked again whenever it is read,
-- because the operator may have lowered a maximum.
ALTER TABLE users ADD COLUMN file_search jsonb;

-- +goose Down

ALTER TABLE users DROP COLUMN file_search;

DROP INDEX instances_server_uuid;

ALTER TABLE instances DROP COLUMN server_uuid_changed_at, DROP COLUMN server_uuid;
