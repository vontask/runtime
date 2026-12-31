-- +goose Up

-- A backup policy may carry one schedule. The schedule uses the same cron, time-zone, missed-run and overlap rules
-- as workflow schedules. Occurrences are recorded per policy, instance and scheduled time so two servers can never
-- create the same scheduled backup twice.
CREATE TABLE backup_schedules (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    policy_id uuid NOT NULL,
    cron text NOT NULL CHECK (length(cron) BETWEEN 1 AND 200),
    time_zone text NOT NULL CHECK (length(time_zone) BETWEEN 1 AND 100),
    enabled boolean NOT NULL DEFAULT true,
    missed_run text NOT NULL DEFAULT 'skip' CHECK (missed_run IN ('skip', 'run_once')),
    overlap text NOT NULL DEFAULT 'skip' CHECK (overlap IN ('skip', 'cancel')),
    next_run_at timestamptz,
    last_run_at timestamptz,
    last_backup_id uuid,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, policy_id),
    FOREIGN KEY (workspace_id, policy_id) REFERENCES backup_policies (workspace_id, id) ON DELETE CASCADE,
    CHECK (NOT enabled OR next_run_at IS NOT NULL)
);

CREATE INDEX backup_schedules_due ON backup_schedules (next_run_at) WHERE enabled;

CREATE TABLE backup_schedule_runs (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    schedule_id uuid NOT NULL,
    policy_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    scheduled_for timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'skipped', 'cancelled')),
    code text,
    message text,
    backup_id uuid,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    claimed_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    UNIQUE (schedule_id, instance_id, scheduled_for),
    FOREIGN KEY (workspace_id, schedule_id) REFERENCES backup_schedules (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, application_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'skipped', 'cancelled')))
);

CREATE INDEX backup_schedule_runs_claim ON backup_schedule_runs (state, created_at, id)
    WHERE state IN ('pending', 'running');
CREATE INDEX backup_schedule_runs_schedule ON backup_schedule_runs (schedule_id, scheduled_for DESC);

-- A workflow backup step uses a deterministic idempotency key, and a scheduled backup records the policy occurrence
-- that produced it. Both prevent a resumed server or a second server from creating a duplicate backup.
ALTER TABLE backups DROP CONSTRAINT backups_source_check;
ALTER TABLE backups ADD CONSTRAINT backups_source_check CHECK (source IN ('manual', 'policy', 'workflow'));
ALTER TABLE backups ADD COLUMN idempotency_key text,
    ADD COLUMN scheduled_for timestamptz,
    ADD COLUMN schedule_id uuid,
    ADD CONSTRAINT backups_workspace_schedule_id_fkey FOREIGN KEY (workspace_id, schedule_id)
        REFERENCES backup_schedules (workspace_id, id) ON DELETE SET NULL (schedule_id);

CREATE UNIQUE INDEX backups_idempotency ON backups (workspace_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX backups_policy_occurrence ON backups (policy_id, instance_id, scheduled_for)
    WHERE policy_id IS NOT NULL AND scheduled_for IS NOT NULL;
CREATE INDEX backups_policy_active ON backups (policy_id, instance_id, state)
    WHERE policy_id IS NOT NULL AND state IN ('creating', 'uploading', 'verifying');

-- +goose Down

DROP INDEX backups_policy_active, backups_policy_occurrence, backups_idempotency;

ALTER TABLE backups DROP CONSTRAINT backups_workspace_schedule_id_fkey, DROP COLUMN schedule_id, DROP COLUMN scheduled_for,
    DROP COLUMN idempotency_key;
ALTER TABLE backups DROP CONSTRAINT backups_source_check;
ALTER TABLE backups ADD CONSTRAINT backups_source_check CHECK (source IN ('manual', 'policy'));

DROP TABLE backup_schedule_runs, backup_schedules;
