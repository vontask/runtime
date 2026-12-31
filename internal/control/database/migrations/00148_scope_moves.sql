-- +goose Up

-- One row per move, under the revision that the move published. The home of a scope at a revision is the former home of
-- the earliest later move, or its present home when nothing moved it since. Moves made before this table existed were
-- never recorded, so every revision older than the first row uses the tree of the upgrade.
CREATE TABLE scope_moves (
    workspace_id uuid NOT NULL,
    revision bigint NOT NULL,
    scope_id uuid NOT NULL,
    former_id uuid NOT NULL,
    parent_id uuid NOT NULL,
    PRIMARY KEY (workspace_id, revision),
    CHECK (former_id <> parent_id),
    FOREIGN KEY (workspace_id, revision) REFERENCES revisions (workspace_id, number) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, former_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, parent_id) REFERENCES scopes (workspace_id, id)
);

-- +goose Down

-- The revisions stay, because later ones and the audit log refer to their numbers.
DROP TABLE scope_moves;