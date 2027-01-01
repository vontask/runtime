-- +goose Up

-- Results of bulk access changes, kept so that a repeated idempotency key returns the original result.
CREATE TABLE access_bulk_operations (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    principal_id uuid NOT NULL,
    result jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX access_bulk_operations_workspace ON access_bulk_operations (workspace_id, created_at);

-- +goose Down

DROP TABLE access_bulk_operations;
