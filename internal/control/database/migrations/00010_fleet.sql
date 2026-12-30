-- +goose Up

-- Fixed host ports, such as tcp/25565, that no other instance on the same agent may use.
ALTER TABLE instances ADD COLUMN reserved_ports text[] NOT NULL DEFAULT '{}';

-- A deployment that waits for approval is outside deployments_active, so it neither blocks nor replaces another one.
ALTER TABLE deployments DROP CONSTRAINT deployments_state_check;
ALTER TABLE deployments ADD CONSTRAINT deployments_state_check
    CHECK (state IN ('awaiting_approval', 'pending', 'running', 'succeeded', 'failed', 'cancelled'));

-- The target settings the deployment was requested with. An approval covers these and no others.
ALTER TABLE deployments ADD COLUMN settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object');

-- Evidence an agent delivered from one of its journals. Everything up to sequence is in the audit log, either as evidence
-- or as a recorded gap. Rows outlive a revoked agent's access, so its last evidence stays known.
CREATE TABLE agent_journals (
    workspace_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    journal_id uuid NOT NULL,
    sequence bigint NOT NULL DEFAULT 0 CHECK (sequence >= 0),
    -- The digest of the last loss summary, which an agent repeats until it is acknowledged.
    loss text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    PRIMARY KEY (agent_id, journal_id),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id) ON DELETE CASCADE
);

-- The hash of every received record, so that a repeat can be told from an alteration.
CREATE TABLE agent_evidence (
    workspace_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    journal_id uuid NOT NULL,
    sequence bigint NOT NULL CHECK (sequence > 0),
    hash text NOT NULL,
    altered boolean NOT NULL,
    PRIMARY KEY (agent_id, journal_id, sequence),
    FOREIGN KEY (agent_id, journal_id) REFERENCES agent_journals (agent_id, journal_id) ON DELETE CASCADE
);

-- +goose Down

DROP TABLE agent_evidence, agent_journals;

ALTER TABLE deployments DROP COLUMN settings;
UPDATE deployments SET state = 'cancelled', finished_at = now() WHERE state = 'awaiting_approval';
ALTER TABLE deployments DROP CONSTRAINT deployments_state_check;
ALTER TABLE deployments ADD CONSTRAINT deployments_state_check
    CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'cancelled'));
ALTER TABLE instances DROP COLUMN reserved_ports;
