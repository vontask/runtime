-- +goose Up

-- Storage survives updates, deactivation and removal without deletion, so it belongs to a package at a scope rather
-- than to one activation row. activation_id names the activation that last used it while that row exists.
CREATE TABLE extension_storage (
    workspace_id uuid NOT NULL,
    package_id text NOT NULL REFERENCES extension_packages (id),
    scope_id uuid NOT NULL,
    key text NOT NULL CHECK (length(key) BETWEEN 1 AND 512),
    value bytea NOT NULL,
    size_bytes integer GENERATED ALWAYS AS (octet_length(value)) STORED,
    activation_id uuid,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, package_id, scope_id, key),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id)
        ON DELETE SET NULL (activation_id),
    CHECK (size_bytes BETWEEN 0 AND 1048576)
);

CREATE INDEX extension_storage_activation ON extension_storage (workspace_id, activation_id)
    WHERE activation_id IS NOT NULL;

-- +goose Down

DROP TABLE extension_storage;
