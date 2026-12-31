-- +goose Up

-- A relocation moves an existing instance to another agent. A clone creates a new instance with a copy of the data.
-- The record is the one place that decides which step may follow, so a restart of a server continues where it was.
CREATE TABLE instance_migrations (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('relocate', 'clone')),
    state text NOT NULL CHECK (state IN (
        'reserving', 'stopping', 'copying', 'switching', 'starting', 'started', 'accepted', 'failed', 'cancelled'
    )),
    -- The instance whose data is read. For a relocation it is also the instance that moves.
    instance_id uuid NOT NULL,
    -- The instance that receives the data. For a relocation it equals instance_id.
    target_instance_id uuid NOT NULL,
    source_agent_id uuid NOT NULL,
    source_placement bigint NOT NULL CHECK (source_placement >= 0),
    target_agent_id uuid NOT NULL,
    source_scope_id uuid NOT NULL,
    source_environment_id uuid NOT NULL,
    release_id uuid,
    transfer_id uuid,
    stop_operation_id uuid,
    deploy_operation_id uuid,
    -- Whether the application ran before the move, so that a failure before the switch starts it again.
    source_running boolean NOT NULL DEFAULT false,
    -- Whether a clone starts at its destination.
    target_running boolean NOT NULL DEFAULT false,
    cancelling boolean NOT NULL DEFAULT false,
    code text,
    message text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    switched_at timestamptz,
    accepted_at timestamptz,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, target_instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, source_agent_id) REFERENCES agents (workspace_id, id),
    FOREIGN KEY (workspace_id, target_agent_id) REFERENCES agents (workspace_id, id),
    FOREIGN KEY (workspace_id, source_scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, source_environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, transfer_id) REFERENCES transfers (workspace_id, id),
    CHECK ((state IN ('accepted', 'failed', 'cancelled')) = (finished_at IS NOT NULL)),
    CHECK (kind = 'relocate' OR target_instance_id <> instance_id),
    CHECK (kind <> 'relocate' OR target_instance_id = instance_id),
    CHECK ((accepted_at IS NOT NULL) = (state = 'accepted'))
);

-- One unfinished migration claims an instance as its source, and one claims an instance as its target.
CREATE UNIQUE INDEX instance_migrations_active_source ON instance_migrations (instance_id)
    WHERE state NOT IN ('accepted', 'failed', 'cancelled');
CREATE UNIQUE INDEX instance_migrations_active_target ON instance_migrations (target_instance_id)
    WHERE state NOT IN ('accepted', 'failed', 'cancelled');
CREATE INDEX instance_migrations_workspace ON instance_migrations (workspace_id, id);
CREATE INDEX instance_migrations_target_agent ON instance_migrations (target_agent_id, state);
CREATE INDEX instance_migrations_transfer ON instance_migrations (transfer_id) WHERE transfer_id IS NOT NULL;

-- Files and volumes that a relocation left on the machine it came from. Unlike retained_data this is keyed by the
-- placement that ended, because the instance is alive elsewhere and may return to the same machine.
CREATE TABLE moved_data (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    placement bigint NOT NULL CHECK (placement >= 0),
    migration_id uuid,
    files boolean NOT NULL DEFAULT true,
    volumes jsonb NOT NULL DEFAULT '[]',
    files_bytes bigint CHECK (files_bytes >= 0),
    measured_at timestamptz,
    reported_at timestamptz,
    accepted_at timestamptz,
    erased_at timestamptz,
    erase_operation_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (instance_id, agent_id, placement),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id),
    FOREIGN KEY (workspace_id, migration_id) REFERENCES instance_migrations (workspace_id, id)
);

CREATE INDEX moved_data_workspace ON moved_data (workspace_id, instance_id) WHERE erased_at IS NULL;
CREATE INDEX moved_data_agent ON moved_data (agent_id) WHERE erased_at IS NULL;
CREATE INDEX moved_data_migration ON moved_data (migration_id) WHERE migration_id IS NOT NULL;

-- One optional rule for each workspace: whole days after acceptance of a move when the data it left is deleted.
CREATE TABLE moved_data_retention (
    workspace_id uuid PRIMARY KEY REFERENCES workspaces ON DELETE CASCADE,
    days integer NOT NULL CHECK (days BETWEEN 1 AND 3650),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- An erasure of moved data names the placement it removes, and is claimed by the former agent whatever the instance's
-- current placement is. The flag keeps those operations apart from ordinary erasures of removed instances.
ALTER TABLE operations
    ADD COLUMN detached boolean NOT NULL DEFAULT false,
    ADD COLUMN erase jsonb,
    ADD CONSTRAINT operations_erase_check CHECK ((detached) = (erase IS NOT NULL));

CREATE INDEX operations_detached ON operations (agent_id, id) WHERE detached AND state = 'queued';

-- +goose Down

DROP INDEX operations_detached;

ALTER TABLE operations
    DROP CONSTRAINT operations_erase_check,
    DROP COLUMN erase,
    DROP COLUMN detached;

DROP TABLE moved_data_retention, moved_data;
DROP TABLE instance_migrations;
