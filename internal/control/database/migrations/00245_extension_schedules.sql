-- +goose Up

-- Scheduled backend calls requested by a plugin and approved for its activation.
CREATE TABLE extension_schedules (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    activation_id uuid NOT NULL,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
    cron text NOT NULL CHECK (length(cron) BETWEEN 1 AND 200),
    time_zone text NOT NULL CHECK (length(time_zone) BETWEEN 1 AND 100),
    missed text NOT NULL DEFAULT 'skip' CHECK (missed IN ('skip', 'run_once')),
    overlap text NOT NULL DEFAULT 'skip' CHECK (overlap IN ('skip', 'cancel')),
    enabled boolean NOT NULL DEFAULT true,
    next_run_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (activation_id, name),
    CONSTRAINT extension_schedules_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id),
    CHECK (NOT enabled OR next_run_at IS NOT NULL)
);

CREATE INDEX extension_schedules_due ON extension_schedules (next_run_at, id) WHERE enabled;

-- +goose Down

DROP TABLE extension_schedules;
