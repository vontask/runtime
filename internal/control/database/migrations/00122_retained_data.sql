-- +goose Up

-- What removed instances left on their machines, as the agent that held them reported it last.
CREATE TABLE retained_data (
    instance_id uuid PRIMARY KEY REFERENCES instances ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    agent_id uuid NOT NULL REFERENCES agents ON DELETE CASCADE,
    volumes jsonb NOT NULL,
    files boolean NOT NULL,
    reported_at timestamptz NOT NULL
);

CREATE INDEX retained_data_agent ON retained_data (agent_id);
CREATE INDEX retained_data_workspace ON retained_data (workspace_id, instance_id);

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'remove', 'erase'));

-- +goose Down

DELETE FROM operations WHERE kind = 'erase';

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'remove'));

DROP TABLE retained_data;
