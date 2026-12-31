-- +goose Up

-- Somebody who signs in only through a provider has no password.
ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;

CREATE TABLE identity_providers (
    id uuid PRIMARY KEY,
    name text NOT NULL UNIQUE,
    issuer text NOT NULL,
    client_id text NOT NULL,
    scopes text[] NOT NULL DEFAULT '{}',
    groups_claim text NOT NULL,
    provision boolean NOT NULL DEFAULT false,
    enabled boolean NOT NULL DEFAULT true,
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,
    secret_version integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(ciphertext, nonce, wrapped_key, key_nonce) IN (0, 4))
);

-- The provider's own identifier for a person. An email address never identifies anybody here.
CREATE TABLE identities (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    provider_id uuid NOT NULL REFERENCES identity_providers ON DELETE CASCADE,
    subject text NOT NULL,
    email text,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    CONSTRAINT identities_subject UNIQUE (provider_id, subject),
    CONSTRAINT identities_user UNIQUE (user_id, provider_id)
);

ALTER TABLE sessions ADD COLUMN provider_id uuid REFERENCES identity_providers ON DELETE CASCADE;

CREATE TABLE sign_in_flows (
    state bytea PRIMARY KEY CHECK (octet_length(state) = 32),
    -- The digest of a cookie, so a flow can only finish in the browser that began it.
    browser bytea NOT NULL CHECK (octet_length(browser) = 32),
    provider_id uuid NOT NULL REFERENCES identity_providers ON DELETE CASCADE,
    -- Set when a signed-in user is linking an identity to their account.
    session_id uuid REFERENCES sessions ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

CREATE INDEX sign_in_flows_expiry ON sign_in_flows (expires_at);

CREATE TABLE second_factors (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('totp', 'passkey')),
    name text NOT NULL,
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,
    -- The newest accepted time step. A code from it or an earlier one is a replay.
    step bigint NOT NULL DEFAULT 0,
    credential_id bytea UNIQUE,
    credential jsonb,
    ceremony jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    confirmed_at timestamptz,
    last_used_at timestamptz,
    CHECK (num_nonnulls(ciphertext, nonce, wrapped_key, key_nonce) = CASE WHEN kind = 'totp' THEN 4 ELSE 0 END),
    CHECK ((credential IS NOT NULL) = (kind = 'passkey' AND confirmed_at IS NOT NULL)),
    CHECK ((credential IS NULL) = (credential_id IS NULL))
);

CREATE INDEX second_factors_user ON second_factors (user_id);

CREATE TABLE recovery_codes (
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    digest bytea NOT NULL CHECK (octet_length(digest) = 32),
    used_at timestamptz,
    PRIMARY KEY (user_id, digest)
);

-- A sign-in that proved its first factor and still owes the second.
CREATE TABLE sign_in_challenges (
    digest bytea PRIMARY KEY CHECK (octet_length(digest) = 32),
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    provider_id uuid REFERENCES identity_providers ON DELETE CASCADE,
    ceremony jsonb,
    failures integer NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL
);

CREATE INDEX sign_in_challenges_user ON sign_in_challenges (user_id);

CREATE TABLE account_resets (
    user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    clears_factors boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

-- Browsers in which somebody has completed a sign-in. Guessing from elsewhere never locks these out.
CREATE TABLE known_browsers (
    digest bytea PRIMARY KEY CHECK (octet_length(digest) = 32),
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    seen_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX known_browsers_user ON known_browsers (user_id, seen_at);

DROP TABLE sign_in_failures;

-- Counters shared by every server. Losing them in a crash only starts new windows.
CREATE UNLOGGED TABLE usage_windows (
    key bytea PRIMARY KEY,
    uses integer NOT NULL,
    ends_at timestamptz NOT NULL
);

CREATE INDEX usage_windows_end ON usage_windows (ends_at);

CREATE TABLE group_mappings (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    provider_id uuid NOT NULL,
    group_name text NOT NULL,
    role text NOT NULL CHECK (role IN ('viewer', 'developer', 'operator', 'admin', 'auditor', 'custom')),
    role_id uuid,
    scope_id uuid NOT NULL,
    environment_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CONSTRAINT group_mappings_unique
        UNIQUE NULLS NOT DISTINCT (workspace_id, provider_id, group_name, role, role_id, scope_id, environment_id),
    CHECK ((role = 'custom') = (role_id IS NOT NULL)),
    -- Deleting a provider must not take access away from a workspace without its knowledge.
    CONSTRAINT group_mappings_provider FOREIGN KEY (provider_id) REFERENCES identity_providers,
    CONSTRAINT group_mappings_role FOREIGN KEY (workspace_id, role_id) REFERENCES roles (workspace_id, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE INDEX group_mappings_provider ON group_mappings (provider_id, group_name);

ALTER TABLE grants
    ADD COLUMN mapping_id uuid,
    ADD CONSTRAINT grants_mapping
        FOREIGN KEY (workspace_id, mapping_id) REFERENCES group_mappings (workspace_id, id) ON DELETE CASCADE,
    DROP CONSTRAINT grants_unique,
    ADD CONSTRAINT grants_unique UNIQUE NULLS NOT DISTINCT
        (workspace_id, subject_id, role, role_id, scope_id, environment_id, mapping_id);

CREATE INDEX grants_mapping ON grants (mapping_id) WHERE mapping_id IS NOT NULL;

-- Set while a membership exists only because of the provider's groups. It ends with the last of them.
ALTER TABLE members ADD COLUMN provider_id uuid REFERENCES identity_providers ON DELETE SET NULL;

-- +goose Down

DELETE FROM grants WHERE mapping_id IS NOT NULL;

ALTER TABLE members DROP COLUMN provider_id;

ALTER TABLE grants
    DROP CONSTRAINT grants_unique,
    DROP COLUMN mapping_id,
    ADD CONSTRAINT grants_unique
        UNIQUE NULLS NOT DISTINCT (workspace_id, subject_id, role, scope_id, environment_id);

DROP TABLE group_mappings, usage_windows, known_browsers, account_resets, sign_in_challenges, recovery_codes,
    second_factors, sign_in_flows;

ALTER TABLE sessions DROP COLUMN provider_id;

DROP TABLE identities, identity_providers;

CREATE TABLE sign_in_failures (
    key bytea PRIMARY KEY,
    failures integer NOT NULL,
    window_start timestamptz NOT NULL
);

UPDATE users SET password_hash = '' WHERE password_hash IS NULL;

ALTER TABLE users ALTER COLUMN password_hash SET NOT NULL;
