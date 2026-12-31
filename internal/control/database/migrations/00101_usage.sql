-- +goose Up

-- What machines and instances use, as their agents measured it. The last measurement of every five minutes is kept for
-- a day. A null value was not measured.
CREATE TABLE usage_points (
    -- The instance, or the agent for the whole machine.
    subject_id uuid NOT NULL,
    bucket timestamptz NOT NULL,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    agent_id uuid NOT NULL REFERENCES agents ON DELETE CASCADE,
    instance_id uuid REFERENCES instances ON DELETE CASCADE,
    measured_at timestamptz NOT NULL,
    source text NOT NULL,
    cpu_millis bigint,
    memory_bytes bigint,
    memory_total bigint,
    disk_bytes bigint,
    disk_total bigint,
    received_rate bigint,
    sent_rate bigint,
    PRIMARY KEY (subject_id, bucket)
);

CREATE INDEX usage_points_bucket ON usage_points (bucket);
CREATE INDEX usage_points_agent ON usage_points (agent_id);
CREATE INDEX usage_points_instance ON usage_points (instance_id) WHERE instance_id IS NOT NULL;

-- +goose Down

DROP TABLE usage_points;
