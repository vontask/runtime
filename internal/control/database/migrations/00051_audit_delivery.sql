-- +goose Up

-- Places outside Runtime that receive sealed audit records. A null workspace means that the installation owns it.
CREATE TABLE audit_destinations (
    id uuid PRIMARY KEY,
    workspace_id uuid REFERENCES workspaces ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('https', 'stream')),
    name text NOT NULL,
    url text,
    enabled boolean NOT NULL DEFAULT true,
    -- The credential is encrypted like a secret. Its number changes with its value.
    credential_version integer NOT NULL DEFAULT 0,
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,
    -- When a server that is configured to write the stream last ran.
    seen_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'https') = (url IS NOT NULL)),
    CHECK (kind = 'https' OR workspace_id IS NULL),
    CHECK (num_nulls(ciphertext, nonce, wrapped_key, key_nonce, key_id) IN (0, 5))
);

CREATE UNIQUE INDEX audit_destinations_stream ON audit_destinations (kind) WHERE kind = 'stream';
CREATE UNIQUE INDEX audit_destinations_name ON audit_destinations (workspace_id, lower(name)) NULLS NOT DISTINCT;

-- How far each destination has every record of a chain. The lease lets only one server deliver at a time, and its ID
-- stops a server that lost the lease from moving the position.
CREATE TABLE audit_positions (
    destination_id uuid NOT NULL REFERENCES audit_destinations ON DELETE CASCADE,
    chain uuid NOT NULL,
    sequence bigint NOT NULL DEFAULT 0,
    delivered_at timestamptz,
    lease_id uuid,
    leased_until timestamptz,
    attempts integer NOT NULL DEFAULT 0,
    next_at timestamptz NOT NULL DEFAULT now(),
    failing_since timestamptz,
    code text,
    status integer,
    PRIMARY KEY (destination_id, chain)
);

CREATE INDEX audit_positions_next ON audit_positions (next_at);
CREATE INDEX audit_positions_chain ON audit_positions (chain);

-- +goose Down

DROP TABLE audit_positions, audit_destinations;
