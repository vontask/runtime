-- +goose Up

CREATE TABLE administrative_holds (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid,
    instance_id uuid,
    reason text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    expires_at timestamptz,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL,
    released_at timestamptz,
    released_by_kind text,
    released_by_id uuid,
    released_by_name text,
    release_reason text CHECK (release_reason IS NULL OR length(release_reason) BETWEEN 1 AND 500),
    UNIQUE (workspace_id, id),
    CHECK (num_nonnulls(scope_id, instance_id) = 1),
    CHECK ((released_at IS NULL) = (released_by_kind IS NULL)),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX administrative_holds_active_scope ON administrative_holds (workspace_id, scope_id)
    WHERE released_at IS NULL AND scope_id IS NOT NULL;
CREATE UNIQUE INDEX administrative_holds_active_instance ON administrative_holds (workspace_id, instance_id)
    WHERE released_at IS NULL AND instance_id IS NOT NULL;
CREATE INDEX administrative_holds_workspace ON administrative_holds (workspace_id, id DESC);
CREATE INDEX administrative_holds_instance ON administrative_holds (workspace_id, instance_id)
    WHERE instance_id IS NOT NULL;
CREATE INDEX administrative_holds_scope ON administrative_holds (workspace_id, scope_id)
    WHERE scope_id IS NOT NULL;

ALTER TABLE bulk_operations DROP CONSTRAINT bulk_operations_action_check;
ALTER TABLE bulk_operations ADD CONSTRAINT bulk_operations_action_check
    CHECK (action IN ('start', 'stop', 'restart', 'hold', 'release'));
ALTER TABLE bulk_operations ADD COLUMN reason text CHECK (reason IS NULL OR length(reason) BETWEEN 1 AND 500),
    ADD COLUMN expires_at timestamptz;

-- +goose Down

ALTER TABLE bulk_operations DROP COLUMN expires_at, DROP COLUMN reason;
ALTER TABLE bulk_operations DROP CONSTRAINT bulk_operations_action_check;
DELETE FROM bulk_operations WHERE action IN ('hold', 'release');
UPDATE bulk_operations SET action = 'stop' WHERE action NOT IN ('start', 'stop', 'restart');
ALTER TABLE bulk_operations ADD CONSTRAINT bulk_operations_action_check
    CHECK (action IN ('start', 'stop', 'restart'));

DROP TABLE administrative_holds;
