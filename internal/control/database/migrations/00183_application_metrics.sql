-- +goose Up

-- The metrics that a release declares. Its manifest holds the rest of the declaration.
CREATE TABLE release_metrics (
    release_id uuid NOT NULL REFERENCES releases ON DELETE CASCADE,
    name text NOT NULL,
    unit text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('gauge', 'counter')),
    interval_seconds integer NOT NULL CHECK (interval_seconds > 0),
    PRIMARY KEY (release_id, name)
);

-- The latest reading of every metric. The value, the rate, and measured_at stay when a later attempt fails, and are
-- null when no attempt has succeeded.
CREATE TABLE instance_metrics (
    instance_id uuid NOT NULL REFERENCES instances ON DELETE CASCADE,
    name text NOT NULL,
    agent_id uuid NOT NULL REFERENCES agents ON DELETE CASCADE,
    unit text NOT NULL,
    kind text NOT NULL,
    value double precision,
    rate double precision,
    measured_at timestamptz,
    -- The time of the last attempt, and why it failed.
    checked_at timestamptz NOT NULL,
    problem text,
    PRIMARY KEY (instance_id, name),
    CHECK ((value IS NULL) = (measured_at IS NULL))
);

CREATE INDEX instance_metrics_agent ON instance_metrics (agent_id);

-- The last value of every five minutes, which is kept for six hours.
CREATE TABLE instance_metric_points (
    instance_id uuid NOT NULL REFERENCES instances ON DELETE CASCADE,
    name text NOT NULL,
    bucket timestamptz NOT NULL,
    unit text NOT NULL,
    kind text NOT NULL,
    value double precision NOT NULL,
    rate double precision,
    measured_at timestamptz NOT NULL,
    PRIMARY KEY (instance_id, name, bucket)
);

CREATE INDEX instance_metric_points_bucket ON instance_metric_points (bucket);

-- +goose Down

DROP TABLE instance_metric_points, instance_metrics, release_metrics;
