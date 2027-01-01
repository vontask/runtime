-- +goose Up

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase', 'restore'));

-- What a restore operation puts in place of an instance's data, in the form that the agent receives.
ALTER TABLE operations ADD COLUMN restore jsonb,
    ADD CONSTRAINT operations_restore_check CHECK ((kind = 'restore') = (restore IS NOT NULL));

-- Shared backup policies. A policy targets one scope or one instance.
CREATE TABLE backup_policies (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    scope_id uuid,
    instance_id uuid,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    enabled boolean NOT NULL DEFAULT true,
    retention_days integer NOT NULL DEFAULT 30 CHECK (retention_days BETWEEN 1 AND 3650),
    retention_count integer NOT NULL DEFAULT 10 CHECK (retention_count BETWEEN 1 AND 1000),
    exclude text[] NOT NULL DEFAULT '{}',
    protect boolean NOT NULL DEFAULT false,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CHECK (num_nonnulls(scope_id, instance_id) = 1),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id)
);

CREATE INDEX backup_policies_scope ON backup_policies (workspace_id, scope_id);
CREATE INDEX backup_policies_instance ON backup_policies (workspace_id, instance_id);

-- One instance excused from one policy, with who asked, why, and until when.
CREATE TABLE backup_policy_exemptions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    policy_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    reason text NOT NULL CHECK (length(reason) BETWEEN 1 AND 500),
    ends_at timestamptz,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (policy_id, instance_id),
    FOREIGN KEY (workspace_id, policy_id) REFERENCES backup_policies (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id)
);

CREATE INDEX backup_policy_exemptions_policy ON backup_policy_exemptions (policy_id);

-- One backup of one instance. Archives and lists live in storage; this row is the source of truth for retention.
CREATE TABLE backups (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    instance_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    policy_id uuid,
    source text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'policy')),
    owner text NOT NULL DEFAULT 'runtime' CHECK (owner IN ('runtime', 'external')),
    label text,
    protected boolean NOT NULL DEFAULT false,
    protected_at timestamptz,
    protected_by_name text,
    state text NOT NULL DEFAULT 'creating' CHECK (state IN (
        'creating', 'uploading', 'verifying', 'available', 'failed', 'deleting'
    )),
    code text,
    running boolean NOT NULL DEFAULT false,
    archive_transfer_id uuid,
    manifest_transfer_id uuid,
    archive_digest text CHECK (archive_digest ~ '^[0-9a-f]{64}$'),
    archive_size bigint CHECK (archive_size >= 0),
    archive_profile text,
    archive_key text,
    manifest_digest text CHECK (manifest_digest ~ '^[0-9a-f]{64}$'),
    manifest_size bigint CHECK (manifest_size >= 0),
    manifest_profile text,
    manifest_key text,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, application_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, policy_id) REFERENCES backup_policies (workspace_id, id) ON DELETE SET NULL,
    CHECK (state <> 'available' OR (
        archive_profile IS NOT NULL AND archive_key IS NOT NULL AND archive_digest IS NOT NULL
        AND archive_size IS NOT NULL AND manifest_profile IS NOT NULL AND manifest_key IS NOT NULL
        AND manifest_digest IS NOT NULL AND manifest_size IS NOT NULL))
);

CREATE INDEX backups_instance ON backups (workspace_id, instance_id, id DESC);
CREATE INDEX backups_state ON backups (workspace_id, state, created_at);
CREATE INDEX backups_policy ON backups (policy_id) WHERE policy_id IS NOT NULL;
CREATE INDEX backups_objects ON backups (archive_profile, archive_key) WHERE archive_key IS NOT NULL;
CREATE INDEX backups_manifest_objects ON backups (manifest_profile, manifest_key) WHERE manifest_key IS NOT NULL;

-- One request to restore a backup onto an instance.
CREATE TABLE backup_restores (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    backup_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    archive_transfer_id uuid,
    manifest_transfer_id uuid,
    operation_id uuid,
    state text NOT NULL DEFAULT 'staging' CHECK (state IN (
        'staging', 'manifest', 'queued', 'restoring', 'restored', 'accepting', 'accepted', 'failed', 'cancelled'
    )),
    code text,
    running boolean NOT NULL DEFAULT false,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    claimed_until timestamptz,
    finished_at timestamptz,
    accepted_at timestamptz,
    accepted_by_name text,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, application_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE INDEX backup_restores_instance ON backup_restores (workspace_id, instance_id, id DESC);
CREATE INDEX backup_restores_open ON backup_restores (workspace_id, state) WHERE state IN ('staging', 'manifest', 'queued', 'restoring');

-- A batch fixes the instances it acts on. Each item has its own result.
CREATE TABLE backup_batches (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    action text NOT NULL CHECK (action IN ('backup', 'restore')),
    backup_id uuid,
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'succeeded', 'failed', 'cancelled')),
    all_or_nothing boolean NOT NULL DEFAULT false,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    claimed_until timestamptz,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, backup_id) REFERENCES backups (workspace_id, id) ON DELETE SET NULL
);

CREATE TABLE backup_batch_items (
    batch_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    position integer NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN (
        'pending', 'running', 'succeeded', 'failed', 'refused', 'skipped', 'cancelled'
    )),
    code text,
    message text,
    backup_id uuid,
    restore_id uuid,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (batch_id, instance_id),
    FOREIGN KEY (workspace_id, batch_id) REFERENCES backup_batches (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id)
);

CREATE INDEX backup_batch_items_pending ON backup_batch_items (batch_id, position) WHERE state IN ('pending', 'running');

-- +goose Down

DROP TABLE backup_batch_items, backup_batches, backup_restores, backups, backup_policy_exemptions, backup_policies;

ALTER TABLE operations DROP CONSTRAINT operations_restore_check;
ALTER TABLE operations DROP COLUMN restore;
UPDATE operations SET kind = 'stop' WHERE kind = 'restore';
ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase'));
