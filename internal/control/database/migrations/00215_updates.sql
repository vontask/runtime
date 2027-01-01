-- +goose Up

-- The installation has one set of update settings. Everything that changes a run locks this row first.
CREATE TABLE update_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    channel text NOT NULL DEFAULT 'stable' CHECK (channel IN ('stable', 'beta', 'alpha')),
    automatic text NOT NULL DEFAULT 'off' CHECK (automatic IN ('off', 'patch', 'minor', 'all')),
    pin_version text,
    pin_until_release boolean NOT NULL DEFAULT false,
    time_zone text NOT NULL DEFAULT 'UTC',
    windows jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(windows) = 'array'),
    batch_size integer NOT NULL DEFAULT 1 CHECK (batch_size BETWEEN 1 AND 100),
    failure_limit integer NOT NULL DEFAULT 1 CHECK (failure_limit BETWEEN 1 AND 1000),
    settle_seconds integer NOT NULL DEFAULT 60 CHECK (settle_seconds BETWEEN 0 AND 3600),
    snapshot_days integer NOT NULL DEFAULT 7 CHECK (snapshot_days BETWEEN 1 AND 90),
    changed_at timestamptz,
    author_kind text,
    author_id uuid,
    author_name text,
    CHECK (pin_version IS NOT NULL OR NOT pin_until_release),
    CHECK ((changed_at IS NULL) = (author_kind IS NULL))
);

INSERT INTO update_settings DEFAULT VALUES;

-- The last check, apart from the settings so that a check never changes their revision.
CREATE TABLE update_checks (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    attempted_at timestamptz,
    succeeded_at timestamptz,
    failure_code text,
    failure_message text,
    -- The highest release that was announced as available.
    announced text
);

INSERT INTO update_checks DEFAULT VALUES;

-- A release without a manifest was refused, and nothing ever installs it.
CREATE TABLE update_releases (
    version text PRIMARY KEY,
    channel text NOT NULL CHECK (channel IN ('stable', 'beta', 'alpha')),
    published_at timestamptz NOT NULL,
    notes_url text NOT NULL,
    manifest jsonb,
    signature jsonb,
    refusal text,
    CHECK ((manifest IS NULL) = (refusal IS NOT NULL)),
    CHECK ((manifest IS NULL) = (signature IS NULL))
);

CREATE TABLE update_runs (
    id uuid PRIMARY KEY,
    state text NOT NULL
        CHECK (state IN ('waiting', 'running', 'paused', 'stopped', 'succeeded', 'failed', 'cancelled')),
    selection text NOT NULL CHECK (selection IN ('all', 'server', 'agents')),
    from_version text NOT NULL,
    to_version text NOT NULL,
    automatic boolean NOT NULL,
    snapshot text NOT NULL CHECK (snapshot IN ('automatic', 'external')),
    -- Replacements of a windowed run begin only inside a maintenance window.
    windowed boolean NOT NULL,
    starts_at timestamptz,
    batch_size integer NOT NULL,
    failure_limit integer NOT NULL,
    settle_seconds integer NOT NULL,
    -- Failures before this time no longer count, because somebody has resumed the run.
    forgiven_at timestamptz,
    -- A cancelled run ends once the replacements that have begun are finished.
    cancelling boolean NOT NULL DEFAULT false,
    code text,
    message text,
    reason text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    idempotency_key text,
    request_digest bytea,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    CHECK ((finished_at IS NULL) = (state IN ('waiting', 'running', 'paused', 'stopped'))),
    CHECK ((idempotency_key IS NULL) = (request_digest IS NULL))
);

CREATE UNIQUE INDEX update_runs_active ON update_runs ((true)) WHERE finished_at IS NULL;
CREATE UNIQUE INDEX update_runs_idempotency ON update_runs (author_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX update_runs_order ON update_runs (created_at DESC, id DESC);

-- One row for each component of a run. The server has no agent.
CREATE TABLE update_results (
    id uuid PRIMARY KEY,
    run_id uuid NOT NULL REFERENCES update_runs ON DELETE CASCADE,
    workspace_id uuid,
    agent_id uuid,
    name text NOT NULL,
    -- Agents are replaced in this order.
    position integer NOT NULL,
    state text NOT NULL
        CHECK (state IN ('pending', 'running', 'succeeded', 'restored', 'failed', 'skipped', 'cancelled')),
    stage text,
    -- What the updater is asked with. A second attempt has another ID, because an updater never repeats one.
    request_id uuid NOT NULL UNIQUE,
    from_version text,
    to_version text NOT NULL,
    code text,
    message text,
    remedy jsonb,
    -- Whether an updated agent was still connected after the settling time.
    settled boolean NOT NULL DEFAULT false,
    -- The copy of the database that this replacement left.
    copy text,
    started_at timestamptz,
    heard_at timestamptz,
    finished_at timestamptz,
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id) ON DELETE CASCADE,
    CHECK ((workspace_id IS NULL) = (agent_id IS NULL))
);

CREATE UNIQUE INDEX update_results_component
    ON update_results (run_id, coalesce(agent_id, '00000000-0000-0000-0000-000000000000'));
CREATE INDEX update_results_agent ON update_results (workspace_id, agent_id, started_at DESC);

-- The journals of the updaters, as they recorded them.
CREATE TABLE update_steps (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    result_id uuid NOT NULL REFERENCES update_results ON DELETE CASCADE,
    request_id uuid NOT NULL,
    sequence integer NOT NULL,
    stage text NOT NULL,
    outcome text NOT NULL CHECK (outcome IN ('started', 'succeeded', 'failed')),
    code text,
    message text NOT NULL,
    at timestamptz NOT NULL,
    UNIQUE (request_id, sequence)
);

CREATE INDEX update_steps_result ON update_steps (result_id, id);

-- What each agent last said about its updater. An agent without a row has none.
CREATE TABLE agent_updaters (
    agent_id uuid PRIMARY KEY REFERENCES agents ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('docker', 'process')),
    version text NOT NULL,
    busy boolean NOT NULL,
    silent boolean NOT NULL,
    heard_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE agent_updaters;
DROP TABLE update_steps;
DROP TABLE update_results;
DROP TABLE update_runs;
DROP TABLE update_releases;
DROP TABLE update_checks;
DROP TABLE update_settings;
