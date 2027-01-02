-- +goose Up

-- The secret from which the keys are derived that sign backups of the control plane and name their objects.
CREATE TABLE recovery_signers (
    id uuid PRIMARY KEY,
    singleton boolean NOT NULL DEFAULT true UNIQUE CHECK (singleton),
    -- The public key. Whoever restores a backup compares it.
    signer text NOT NULL,
    ciphertext bytea NOT NULL,
    nonce bytea NOT NULL,
    wrapped_key bytea NOT NULL,
    key_nonce bytea NOT NULL,
    key_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- The installation has one set of these settings. Recipients and destinations are not among them, because only the
-- operator of the server may decide who can read a backup.
CREATE TABLE recovery_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    mode text NOT NULL DEFAULT 'disabled' CHECK (mode IN ('disabled', 'managed', 'external')),
    schedule text NOT NULL DEFAULT '0 3 * * 0',
    time_zone text NOT NULL DEFAULT 'UTC',
    keep_count integer NOT NULL DEFAULT 3 CHECK (keep_count BETWEEN 1 AND 365),
    overdue_hours integer NOT NULL DEFAULT 192 CHECK (overdue_hours BETWEEN 1 AND 8784),
    next_run_at timestamptz,
    -- A destination without a successful backup is overdue from this time on.
    enabled_at timestamptz,
    overdue_since timestamptz,
    -- When this database was restored from a backup. Changing the settings clears it.
    restored_at timestamptz,
    changed_at timestamptz,
    author_kind text,
    author_id uuid,
    author_name text,
    CHECK ((mode = 'disabled') = (enabled_at IS NULL)),
    CHECK (next_run_at IS NULL OR mode = 'managed')
);

INSERT INTO recovery_settings DEFAULT VALUES;

CREATE TABLE recovery_runs (
    id uuid PRIMARY KEY,
    -- A managed destination, a command that wrote somewhere else, or a backup that other tools made.
    destination text NOT NULL CHECK (destination IN ('local', 's3', 'command', 'external')),
    cause text NOT NULL CHECK (cause IN ('schedule', 'manual', 'command', 'report')),
    state text NOT NULL CHECK (state IN ('queued', 'running', 'succeeded', 'failed')),
    attempt integer NOT NULL DEFAULT 0,
    -- Every attempt makes a backup of its own.
    backup_id uuid,
    -- While a run has a lease, no asset is deleted that its copy of the database could refer to.
    lease_id uuid,
    leased_until timestamptz,
    -- A run that succeeded has a code when an old backup could not be removed.
    code text,
    message text,
    reference text,
    version text,
    total_bytes bigint,
    sent_bytes bigint,
    asset_count integer,
    sent_count integer,
    repaired_count integer,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    CHECK ((finished_at IS NULL) = (state IN ('queued', 'running'))),
    CHECK ((lease_id IS NOT NULL) = (state = 'running')),
    CHECK ((lease_id IS NULL) = (leased_until IS NULL))
);

CREATE UNIQUE INDEX recovery_runs_active ON recovery_runs (destination) WHERE finished_at IS NULL;
CREATE UNIQUE INDEX recovery_runs_running ON recovery_runs ((true)) WHERE state = 'running';
CREATE INDEX recovery_runs_order ON recovery_runs (created_at DESC, id DESC);
CREATE INDEX recovery_runs_success ON recovery_runs (destination, finished_at DESC) WHERE state = 'succeeded';

-- Assets that reached a destination in a run that has not succeeded. The next attempt does not send them again.
CREATE TABLE recovery_objects (
    destination text NOT NULL,
    key text NOT NULL,
    size bigint NOT NULL,
    digest text NOT NULL,
    PRIMARY KEY (destination, key)
);

-- +goose Down

DROP TABLE recovery_objects, recovery_runs, recovery_settings, recovery_signers;
