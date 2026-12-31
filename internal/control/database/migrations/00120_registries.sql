-- +goose Up

-- Access to image registries, one for each host of a workspace. The password is encrypted like any other secret.
CREATE TABLE registries (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    host text NOT NULL,
    username text NOT NULL,
    -- Grows with every change, so that an older password cannot be put back unnoticed.
    version integer NOT NULL CHECK (version > 0),
    ciphertext bytea NOT NULL,
    nonce bytea NOT NULL,
    wrapped_key bytea NOT NULL,
    key_nonce bytea NOT NULL,
    key_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, host)
);

-- +goose Down

DROP TABLE registries;
