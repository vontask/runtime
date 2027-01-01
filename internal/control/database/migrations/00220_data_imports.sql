-- +goose Up

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check CHECK (kind IN (
    'deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase', 'restore', 'run-hooks', 'import'
));

-- What one pass of an import asks of the agent.
ALTER TABLE operations ADD COLUMN import jsonb CHECK ((kind = 'import') = (import IS NOT NULL));

-- An import brings a directory that already lies on an instance's machine into the instance. While it is unfinished, the
-- instance cannot start, because a copy may be incomplete.
CREATE TABLE data_imports (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    instance_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    -- The copy stays on the machine of this placement. It does not follow the instance elsewhere.
    placement bigint NOT NULL CHECK (placement >= 0),
    path text NOT NULL,
    volume text,
    exclude text[] NOT NULL DEFAULT '{}',
    owner text,
    replace boolean NOT NULL DEFAULT false,
    state text NOT NULL CHECK (state IN (
        'copying', 'waiting', 'finishing', 'completed', 'cancelling', 'cancelled'
    )),
    -- The latest pass.
    operation_id uuid,
    passes integer NOT NULL DEFAULT 0,
    entries bigint,
    bytes bigint,
    copied bigint,
    unsettled bigint,
    -- The digest of the verified tree. Only a completed import has one.
    list_digest text,
    code text,
    message text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id),
    CHECK ((state IN ('completed', 'cancelled')) = (finished_at IS NOT NULL))
);

CREATE UNIQUE INDEX data_imports_open ON data_imports (instance_id) WHERE finished_at IS NULL;
CREATE INDEX data_imports_workspace ON data_imports (workspace_id, id);
CREATE INDEX data_imports_operation ON data_imports (operation_id) WHERE finished_at IS NULL;

-- +goose Down

DROP TABLE data_imports;

-- The wider list of kinds stays, because recorded imports would violate the previous one.
ALTER TABLE operations DROP COLUMN import;
