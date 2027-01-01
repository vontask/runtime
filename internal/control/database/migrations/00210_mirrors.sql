-- +goose Up

-- The Git repository that a workspace copies its published configuration to. Publication never reads or writes this
-- table, so nothing that happens to a repository can hold it back.
CREATE TABLE mirrors (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL UNIQUE REFERENCES workspaces ON DELETE CASCADE,
    url text NOT NULL CHECK (length(url) BETWEEN 1 AND 2048),
    branch text NOT NULL CHECK (length(branch) BETWEEN 1 AND 200),
    enabled boolean NOT NULL DEFAULT false,
    include_allowed boolean NOT NULL DEFAULT false,
    host_keys text[] NOT NULL DEFAULT '{}' CHECK (cardinality(host_keys) <= 10),

    -- Empty after a token lost the address that it was meant for, until somebody enters another credential.
    credential_kind text CHECK (credential_kind IN ('token', 'ssh_key')),
    username text,
    public_key text,
    generated boolean NOT NULL DEFAULT false,
    credential_at timestamptz NOT NULL DEFAULT now(),
    -- Each replacement of the credential seals a new version of the envelope.
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,

    -- What the repository has confirmed. The fingerprint covers everything that the newest commit was made from, and is
    -- empty while that is unknown.
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    commit text,
    fingerprint text NOT NULL DEFAULT '',
    omissions jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(omissions) = 'array'),
    mirrored_at timestamptz,
    checked_at timestamptz,
    -- The commit that is about to be pushed, with the values that the columns above take once it is there.
    pending jsonb,
    -- A commit of somebody else that a person decided to continue from.
    accepted text,
    divergence jsonb,

    -- One server at a time works on a mirror. Any change to the settings takes the lease away from it.
    lease_id uuid,
    leased_until timestamptz,
    next_at timestamptz NOT NULL DEFAULT now(),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    failing_since timestamptz,
    code text,

    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CHECK (num_nulls(credential_kind, ciphertext, nonce, wrapped_key, key_nonce) IN (0, 5))
);

CREATE INDEX mirrors_due ON mirrors (next_at) WHERE enabled;

-- +goose Down

DROP TABLE mirrors;
