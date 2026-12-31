-- +goose Up

-- Workflows are reusable definitions of ordered steps that act on the instances of their targets. A run resolves
-- its targets once, records them with provenance, and works through each step in turn. Server replicas claim runs
-- and schedules through the database, so no process holds authority in memory.

CREATE TABLE workflows (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 2000),
    enabled boolean NOT NULL DEFAULT true,
    batch_size integer NOT NULL DEFAULT 50 CHECK (batch_size BETWEEN 1 AND 1000),
    -- Zero means no limit on failed instances. Any greater value stops the run once that many have failed.
    failure_limit integer NOT NULL DEFAULT 1 CHECK (failure_limit >= 0),
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    author_owner_id uuid,
    author_owner_name text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id)
);

CREATE INDEX workflows_workspace ON workflows (workspace_id, id DESC);
CREATE INDEX workflows_scope ON workflows (workspace_id, scope_id, id);

CREATE TABLE workflow_steps (
    workflow_id uuid NOT NULL,
    position integer NOT NULL CHECK (position >= 0),
    kind text NOT NULL CHECK (kind IN ('power', 'command', 'backup', 'deploy', 'wait')),
    action text CHECK (action IN ('start', 'stop', 'restart')),
    command text CHECK (command IS NULL OR length(command) <= 4096),
    label text CHECK (label IS NULL OR length(label) <= 200),
    release_id uuid,
    seconds integer CHECK (seconds BETWEEN 1 AND 86400),
    timeout_seconds integer NOT NULL CHECK (timeout_seconds BETWEEN 1 AND 86400),
    retries integer NOT NULL CHECK (retries BETWEEN 0 AND 10),
    PRIMARY KEY (workflow_id, position),
    FOREIGN KEY (workflow_id) REFERENCES workflows (id) ON DELETE CASCADE,
    CHECK (kind <> 'power' OR action IS NOT NULL),
    CHECK (kind <> 'command' OR command IS NOT NULL),
    CHECK (kind <> 'deploy' OR release_id IS NOT NULL),
    CHECK (kind <> 'wait' OR seconds IS NOT NULL)
);

CREATE TABLE workflow_targets (
    workflow_id uuid NOT NULL,
    position integer NOT NULL CHECK (position >= 0),
    kind text NOT NULL CHECK (kind IN ('scope', 'instance')),
    target_id uuid NOT NULL,
    PRIMARY KEY (workflow_id, position),
    UNIQUE (workflow_id, kind, target_id),
    FOREIGN KEY (workflow_id) REFERENCES workflows (id) ON DELETE CASCADE
);

CREATE TABLE workflow_schedules (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    workflow_id uuid NOT NULL,
    cron text NOT NULL CHECK (length(cron) BETWEEN 1 AND 200),
    time_zone text NOT NULL CHECK (length(time_zone) BETWEEN 1 AND 100),
    enabled boolean NOT NULL DEFAULT true,
    missed_run text NOT NULL DEFAULT 'skip' CHECK (missed_run IN ('skip', 'run_once')),
    overlap text NOT NULL DEFAULT 'skip' CHECK (overlap IN ('skip', 'cancel')),
    next_run_at timestamptz,
    last_run_at timestamptz,
    last_run_id uuid,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    author_owner_id uuid,
    author_owner_name text,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, workflow_id) REFERENCES workflows (workspace_id, id) ON DELETE CASCADE,
    CHECK (NOT enabled OR next_run_at IS NOT NULL)
);

CREATE INDEX workflow_schedules_due ON workflow_schedules (next_run_at) WHERE enabled;
CREATE INDEX workflow_schedules_workflow ON workflow_schedules (workspace_id, workflow_id, id);

CREATE TABLE workflow_runs (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    workflow_id uuid NOT NULL,
    trigger text NOT NULL CHECK (trigger IN ('manual', 'schedule', 'retry')),
    state text NOT NULL DEFAULT 'queued'
        CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'cancelled', 'skipped')),
    cancelling boolean NOT NULL DEFAULT false,
    code text,
    message text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    author_owner_id uuid,
    author_owner_name text,
    batch_size integer NOT NULL CHECK (batch_size BETWEEN 1 AND 1000),
    failure_limit integer NOT NULL CHECK (failure_limit >= 0),
    total integer NOT NULL DEFAULT 0 CHECK (total >= 0),
    schedule_id uuid,
    scheduled_for timestamptz,
    retry_of uuid,
    attempt bigint NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    claimed_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, workflow_id) REFERENCES workflows (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, schedule_id) REFERENCES workflow_schedules (workspace_id, id)
        ON DELETE SET NULL (schedule_id),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'cancelled', 'skipped'))),
    CHECK (state <> 'running' OR claimed_until IS NOT NULL)
);

CREATE UNIQUE INDEX workflow_runs_occurrence ON workflow_runs (schedule_id, scheduled_for)
    WHERE schedule_id IS NOT NULL;
CREATE INDEX workflow_runs_claim ON workflow_runs (state, created_at, id) WHERE state IN ('queued', 'running');
CREATE INDEX workflow_runs_workflow ON workflow_runs (workspace_id, workflow_id, id DESC);
CREATE INDEX workflow_runs_workspace ON workflow_runs (workspace_id, id DESC);

CREATE TABLE workflow_run_targets (
    run_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    ordinal integer NOT NULL CHECK (ordinal >= 0),
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    instance_name text NOT NULL,
    provenance jsonb NOT NULL CHECK (jsonb_typeof(provenance) = 'array'),
    PRIMARY KEY (run_id, instance_id),
    FOREIGN KEY (workspace_id, run_id) REFERENCES workflow_runs (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX workflow_run_targets_instance ON workflow_run_targets (instance_id, run_id);

CREATE TABLE workflow_run_steps (
    run_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    position integer NOT NULL CHECK (position >= 0),
    kind text NOT NULL CHECK (kind IN ('power', 'command', 'backup', 'deploy', 'wait')),
    action text CHECK (action IN ('start', 'stop', 'restart')),
    command text CHECK (command IS NULL OR length(command) <= 4096),
    label text CHECK (label IS NULL OR length(label) <= 200),
    release_id uuid,
    seconds integer CHECK (seconds BETWEEN 1 AND 86400),
    timeout_seconds integer NOT NULL CHECK (timeout_seconds BETWEEN 1 AND 86400),
    retries integer NOT NULL CHECK (retries BETWEEN 0 AND 10),
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'cancelled', 'skipped')),
    attempt integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    code text,
    message text,
    started_at timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (run_id, position),
    FOREIGN KEY (workspace_id, run_id) REFERENCES workflow_runs (workspace_id, id) ON DELETE CASCADE,
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'cancelled', 'skipped')))
);

CREATE TABLE workflow_instance_results (
    run_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    position integer NOT NULL CHECK (position >= 0),
    instance_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'refused', 'skipped', 'cancelled')),
    attempt integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    code text,
    message text,
    operation_id uuid,
    deployment_id uuid,
    backup_id uuid,
    started_at timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (run_id, position, instance_id),
    FOREIGN KEY (run_id, position) REFERENCES workflow_run_steps (run_id, position) ON DELETE CASCADE,
    FOREIGN KEY (run_id, instance_id) REFERENCES workflow_run_targets (run_id, instance_id) ON DELETE CASCADE,
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'refused', 'skipped', 'cancelled')))
);

CREATE INDEX workflow_instance_results_run ON workflow_instance_results (run_id, state);
CREATE INDEX workflow_instance_results_instance ON workflow_instance_results (instance_id, run_id);

-- +goose Down

DROP TABLE workflow_instance_results, workflow_run_steps, workflow_run_targets, workflow_runs, workflow_schedules,
    workflow_targets, workflow_steps, workflows;
