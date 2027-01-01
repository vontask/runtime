-- +goose Up

-- A change that converts a published variable holds the intention and never a value. One that turns a secret into
-- plaintext names the exact version, which is read when the draft is published.
ALTER TABLE draft_changes ADD COLUMN conversion text CHECK (conversion IN ('secret', 'plaintext'));
ALTER TABLE draft_changes DROP CONSTRAINT draft_changes_check5;
ALTER TABLE draft_changes ADD CONSTRAINT draft_changes_source CHECK (
    num_nonnulls(literal, secret_id) = CASE
        WHEN kind = 'variable' AND NOT deleted AND conversion IS DISTINCT FROM 'secret' THEN 1 ELSE 0 END
);
ALTER TABLE draft_changes ADD CONSTRAINT draft_changes_conversion CHECK (
    conversion IS NULL OR (kind = 'variable' AND NOT deleted AND (conversion = 'secret' OR secret_version IS NOT NULL))
);

-- Set on secrets that a conversion created or left behind. Converting the variable again may add a version to them.
ALTER TABLE secrets ADD COLUMN converted boolean NOT NULL DEFAULT false;

CREATE INDEX entry_versions_secret ON entry_versions (secret_id) WHERE secret_id IS NOT NULL;
CREATE INDEX draft_changes_secret ON draft_changes (secret_id) WHERE secret_id IS NOT NULL;

-- What a person has been shown before secrets become plaintext. A row works once.
CREATE TABLE conversion_confirmations (
    -- The SHA-256 of the token that the caller holds.
    token bytea PRIMARY KEY CHECK (length(token) = 32),
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    principal_id uuid NOT NULL,
    -- The digest of the variables, secret versions, revision, and draft that it covers.
    coverage text NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX conversion_confirmations_expiry ON conversion_confirmations (workspace_id, expires_at);

-- +goose Down

DROP TABLE conversion_confirmations;

DROP INDEX draft_changes_secret;
DROP INDEX entry_versions_secret;

ALTER TABLE secrets DROP COLUMN converted;

-- The older version cannot represent these changes.
DELETE FROM draft_changes WHERE conversion IS NOT NULL;

ALTER TABLE draft_changes DROP CONSTRAINT draft_changes_conversion;
ALTER TABLE draft_changes DROP CONSTRAINT draft_changes_source;
ALTER TABLE draft_changes ADD CONSTRAINT draft_changes_check5
    CHECK (num_nonnulls(literal, secret_id) = CASE WHEN kind = 'variable' AND NOT deleted THEN 1 ELSE 0 END);
ALTER TABLE draft_changes DROP COLUMN conversion;
