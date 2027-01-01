-- +goose Up

-- One row for every long change to live files. Its ID is also the session that the audit log and the agent's evidence
-- name. The address of a fetch never gets here, only its scheme and host.
CREATE TABLE file_jobs (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    placement bigint NOT NULL,
    action text NOT NULL CHECK (action IN ('delete', 'copy', 'compress', 'extract', 'fetch')),
    volume text NOT NULL DEFAULT '',
    path text NOT NULL DEFAULT '',
    paths text[] NOT NULL DEFAULT '{}',
    target text NOT NULL DEFAULT '',
    source text NOT NULL DEFAULT '',
    replace boolean NOT NULL DEFAULT false,
    managed boolean NOT NULL DEFAULT false,
    -- What the author was admitted with. The job ends when either changes to the author's disadvantage.
    reveal boolean NOT NULL DEFAULT false,
    protected jsonb NOT NULL DEFAULT '[]',
    -- True when a rule covers a named path for somebody, who must then not read it here.
    sensitive boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    phase text CHECK (phase IN ('preparing', 'placing', 'erasing', 'restoring')),
    items bigint NOT NULL DEFAULT 0 CHECK (items >= 0),
    bytes bigint NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    total_items bigint CHECK (total_items >= 0),
    total_bytes bigint CHECK (total_bytes >= 0),
    changed integer NOT NULL DEFAULT 0 CHECK (changed >= 0),
    skipped integer NOT NULL DEFAULT 0 CHECK (skipped >= 0),
    partial boolean NOT NULL DEFAULT false,
    digest text,
    result text,
    code text,
    message text,
    -- The code that the agent is told to stop with. It stays until the job has ended.
    cancel_code text,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    author jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    -- When the agent confirmed that it holds the job, and when it last reported on it.
    accepted_at timestamptz,
    contact_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    expires_at timestamptz NOT NULL,
    finished_at timestamptz,
    -- True once the agent was told to delete its record of the finished job.
    released boolean NOT NULL DEFAULT false,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'cancelled')))
);

CREATE INDEX file_jobs_workspace ON file_jobs (workspace_id, id);
CREATE INDEX file_jobs_instance ON file_jobs (instance_id, id);
CREATE INDEX file_jobs_held ON file_jobs (agent_id) WHERE NOT released;
CREATE INDEX file_jobs_finished ON file_jobs (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down

DROP TABLE file_jobs;
