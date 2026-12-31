-- +goose Up

-- One hash chain for each workspace, and one under the zero ID for records that belong to no workspace. Only the sealer
-- locks these rows, so writers never wait for each other.
CREATE TABLE audit_chains (
    id uuid PRIMARY KEY,
    -- The newest sealed record. Every batch signs it again, so a chain rebuilt without the key is refused.
    sequence bigint NOT NULL DEFAULT 0 CHECK (sequence >= 0),
    hash bytea NOT NULL DEFAULT decode(repeat('00', 32), 'hex') CHECK (octet_length(hash) = 32),
    signed_at timestamptz,
    key_id text,
    signature bytea,
    -- Null keeps every record. The signature stops a direct database change from making the server prune.
    retention_days integer CHECK (retention_days >= 30),
    retention_at timestamptz,
    retention_key text,
    retention_signature bytea,
    -- The code and place of the latest problem, until a complete verification passes.
    fault text,
    fault_sequence bigint,
    checked_at timestamptz NOT NULL DEFAULT now(),
    CHECK (retention_days IS NULL OR num_nulls(retention_at, retention_key, retention_signature) = 0)
);

CREATE INDEX audit_chains_fault ON audit_chains (id) WHERE fault IS NOT NULL;
CREATE INDEX audit_chains_checked ON audit_chains (checked_at);

CREATE TABLE audit_seals (
    chain uuid NOT NULL,
    sequence bigint NOT NULL CHECK (sequence > 0),
    audit_id uuid NOT NULL UNIQUE,
    hash bytea NOT NULL CHECK (octet_length(hash) = 32),
    PRIMARY KEY (chain, sequence)
);

CREATE TABLE audit_checkpoints (
    chain uuid NOT NULL,
    purpose text NOT NULL CHECK (purpose IN ('head', 'prune')),
    sequence bigint NOT NULL CHECK (sequence > 0),
    hash bytea NOT NULL CHECK (octet_length(hash) = 32),
    at timestamptz NOT NULL,
    key_id text NOT NULL,
    signature bytea NOT NULL,
    PRIMARY KEY (chain, purpose, sequence)
);

-- Records waiting to be sealed. A row becomes visible when its record commits, however late that is, so the sealer cannot
-- pass over it and an old transaction cannot hold back the others.
CREATE TABLE audit_queue (
    chain uuid NOT NULL,
    transaction xid8 NOT NULL,
    audit_id uuid NOT NULL,
    queued_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (chain, transaction, audit_id)
);

CREATE INDEX audit_queue_age ON audit_queue (queued_at);

INSERT INTO audit_queue (chain, transaction, audit_id)
SELECT coalesce(workspace_id, '00000000-0000-0000-0000-000000000000'), transaction, id FROM audits;

-- +goose StatementBegin
CREATE FUNCTION queue_audit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO audit_queue (chain, transaction, audit_id)
    VALUES (coalesce(NEW.workspace_id, '00000000-0000-0000-0000-000000000000'), NEW.transaction, NEW.id);

    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audits_queue AFTER INSERT ON audits FOR EACH ROW EXECUTE FUNCTION queue_audit();

-- The setting runtime.audit_prune names one workspace, or "installation" for records that belong to none.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION protect_audits() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF coalesce(OLD.workspace_id::text, 'installation') = current_setting('runtime.audit_prune', true) THEN
            RETURN OLD;
        END IF;
    END IF;

    RAISE EXCEPTION 'audit records cannot be changed' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION protect_seals() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        -- PL/pgSQL would end the condition at the first THEN outside parentheses.
        IF current_setting('runtime.audit_prune', true) = (
            CASE OLD.chain WHEN '00000000-0000-0000-0000-000000000000' THEN 'installation' ELSE OLD.chain::text END
        ) THEN
            RETURN OLD;
        END IF;
    END IF;

    RAISE EXCEPTION 'audit seals cannot be changed' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_seals_rows BEFORE UPDATE OR DELETE ON audit_seals
    FOR EACH ROW EXECUTE FUNCTION protect_seals();
CREATE TRIGGER audit_seals_table BEFORE TRUNCATE ON audit_seals
    FOR EACH STATEMENT EXECUTE FUNCTION protect_seals();
CREATE TRIGGER audit_checkpoints_rows BEFORE UPDATE OR DELETE ON audit_checkpoints
    FOR EACH ROW EXECUTE FUNCTION protect_seals();
CREATE TRIGGER audit_checkpoints_table BEFORE TRUNCATE ON audit_checkpoints
    FOR EACH STATEMENT EXECUTE FUNCTION protect_seals();

-- +goose Down

DROP TRIGGER audits_queue ON audits;
DROP TABLE audit_queue, audit_checkpoints, audit_seals, audit_chains;
DROP FUNCTION queue_audit, protect_seals;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION protect_audits() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.workspace_id::text = current_setting('runtime.audit_prune', true) THEN
            RETURN OLD;
        END IF;
    END IF;

    RAISE EXCEPTION 'audit records cannot be changed' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd
