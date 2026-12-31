-- +goose Up

-- Every master key that has written to this database. A key is named by the audit signing key derived from it. The
-- public key is null when Runtime saw only signatures by a key that its servers do not hold.
CREATE TABLE master_keys (
    id text PRIMARY KEY,
    public_key bytea CHECK (octet_length(public_key) = 32),
    state text NOT NULL CHECK (state IN ('active', 'retiring', 'retired', 'abandoned')),
    activated_at timestamptz NOT NULL DEFAULT now(),
    retired_at timestamptz
);

-- Writers share a lock on the active row, so a change of key waits for them and they never use the wrong one.
CREATE UNIQUE INDEX master_keys_active ON master_keys (state) WHERE state = 'active';

-- Signed statements by which one key vouches for another.
CREATE TABLE master_key_statements (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    purpose text NOT NULL CHECK (purpose IN ('endorse', 'succeed')),
    hash bytea NOT NULL CHECK (octet_length(hash) = 32),
    at timestamptz NOT NULL,
    key_id text NOT NULL,
    signature bytea NOT NULL
);

-- The keys that each running server can read. A key becomes active only when every recent server holds it.
CREATE TABLE server_replicas (
    id uuid PRIMARY KEY,
    keys text[] NOT NULL,
    seen_at timestamptz NOT NULL DEFAULT now()
);

-- Null means that the version was written before keys were tracked.
ALTER TABLE secret_versions ADD COLUMN key_id text;

CREATE INDEX secret_versions_key ON secret_versions (key_id, id);

-- Finds the applications that a rotated secret affects.
CREATE INDEX release_secrets_secret ON release_secrets (secret_id, release_id);

-- The incarnation identifies the database that last sealed the chain. The witness is a link that some server remembers
-- sealing and that is missing now.
ALTER TABLE audit_chains
    ADD COLUMN incarnation text,
    ADD COLUMN witness_sequence bigint,
    ADD COLUMN witness_hash bytea CHECK (octet_length(witness_hash) = 32),
    ADD CHECK (num_nulls(witness_sequence, witness_hash) <> 1);

-- A pruning can be signed again with a new key.
ALTER TABLE audit_checkpoints DROP CONSTRAINT audit_checkpoints_pkey;
ALTER TABLE audit_checkpoints ADD PRIMARY KEY (chain, purpose, sequence, key_id);

-- A record moved to another chain by a direct change must not stop that chain from being sealed.
ALTER TABLE audit_seals DROP CONSTRAINT audit_seals_audit_id_key;
ALTER TABLE audit_seals ADD UNIQUE (audit_id, chain);

-- Each row starts a new segment of a chain. The document accounts for every earlier segment and break. It is kept as
-- bytes because its digest is the link that the segment starts from.
CREATE TABLE audit_breaks (
    chain uuid NOT NULL,
    after bigint NOT NULL CHECK (after > 0),
    hash bytea NOT NULL CHECK (octet_length(hash) = 32),
    document bytea NOT NULL,
    at timestamptz NOT NULL,
    key_id text NOT NULL,
    signature bytea NOT NULL,
    PRIMARY KEY (chain, after)
);

-- +goose StatementBegin
CREATE FUNCTION protect_breaks() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit breaks cannot be changed' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_breaks_rows BEFORE UPDATE OR DELETE ON audit_breaks
    FOR EACH ROW EXECUTE FUNCTION protect_breaks();
CREATE TRIGGER audit_breaks_table BEFORE TRUNCATE ON audit_breaks
    FOR EACH STATEMENT EXECUTE FUNCTION protect_breaks();

-- +goose Down

DROP TABLE audit_breaks;
DROP FUNCTION protect_breaks;

ALTER TABLE audit_seals DROP CONSTRAINT audit_seals_audit_id_chain_key;
ALTER TABLE audit_seals ADD UNIQUE (audit_id);

ALTER TABLE audit_checkpoints DISABLE TRIGGER USER;
DELETE FROM audit_checkpoints c USING audit_checkpoints newer
WHERE newer.chain = c.chain AND newer.purpose = c.purpose AND newer.sequence = c.sequence
    AND (newer.at, newer.key_id) > (c.at, c.key_id);
ALTER TABLE audit_checkpoints ENABLE TRIGGER USER;
ALTER TABLE audit_checkpoints DROP CONSTRAINT audit_checkpoints_pkey;
ALTER TABLE audit_checkpoints ADD PRIMARY KEY (chain, purpose, sequence);

ALTER TABLE audit_chains DROP COLUMN incarnation, DROP COLUMN witness_sequence, DROP COLUMN witness_hash;
ALTER TABLE secret_versions DROP COLUMN key_id;
DROP INDEX release_secrets_secret;

DROP TABLE server_replicas, master_key_statements, master_keys;
