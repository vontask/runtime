-- +goose Up

-- Import profiles hold the encrypted credentials of S3-compatible storage that one workspace may read. Imports and
-- external backups refer to a profile as 'workspace:' and its ID, which no profile of the operator can be called.
CREATE TABLE import_profiles (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    -- Empty for Amazon S3.
    endpoint text NOT NULL CHECK (length(endpoint) <= 2048),
    region text NOT NULL CHECK (length(region) BETWEEN 1 AND 50),
    bucket text NOT NULL CHECK (length(bucket) BETWEEN 2 AND 63),
    prefix text NOT NULL CHECK (length(prefix) <= 512),
    path_style boolean NOT NULL,
    -- Each replacement of the credentials seals a new version of the envelope.
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    ciphertext bytea NOT NULL,
    nonce bytea NOT NULL,
    wrapped_key bytea NOT NULL,
    key_nonce bytea NOT NULL,
    key_id text,
    -- The last test of the current version.
    tested_at timestamptz,
    passed boolean,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    CHECK ((tested_at IS NULL) = (passed IS NULL)),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, name)
);

-- +goose Down

DROP TABLE import_profiles;
