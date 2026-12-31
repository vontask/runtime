-- +goose Up

CREATE TABLE protected_paths (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid,
    instance_id uuid,
    volume text NOT NULL DEFAULT '' CHECK (
        volume = '' OR volume = '*' OR volume ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'
    ),
    path text NOT NULL CHECK (length(path) <= 1024),
    note text CHECK (note IS NULL OR length(note) BETWEEN 1 AND 500),
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL,
    UNIQUE (workspace_id, id),
    CHECK (num_nonnulls(scope_id, instance_id) = 1),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX protected_paths_scope_pattern
    ON protected_paths (workspace_id, scope_id, volume, path) WHERE scope_id IS NOT NULL;
CREATE UNIQUE INDEX protected_paths_instance_pattern
    ON protected_paths (workspace_id, instance_id, volume, path) WHERE instance_id IS NOT NULL;
CREATE INDEX protected_paths_workspace ON protected_paths (workspace_id, id DESC);
CREATE INDEX protected_paths_scope ON protected_paths (workspace_id, scope_id) WHERE scope_id IS NOT NULL;
CREATE INDEX protected_paths_instance ON protected_paths (workspace_id, instance_id) WHERE instance_id IS NOT NULL;

-- +goose Down

DROP TABLE protected_paths;
