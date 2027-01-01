-- +goose Up

-- One occurrence of a schedule at one time. Its unique key stops two servers from creating the same occurrence.
CREATE TABLE extension_schedule_occurrences (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    schedule_id uuid NOT NULL,
    scheduled_for timestamptz NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN (
        'pending', 'running', 'succeeded', 'failed', 'skipped', 'cancelled'
    )),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    lease_id uuid,
    leased_until timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    error_code text,
    UNIQUE (schedule_id, scheduled_for),
    FOREIGN KEY (workspace_id, schedule_id) REFERENCES extension_schedules (workspace_id, id) ON DELETE CASCADE,
    CHECK ((lease_id IS NULL) = (leased_until IS NULL)),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'skipped', 'cancelled')))
);

CREATE INDEX extension_schedule_occurrences_schedule ON extension_schedule_occurrences (workspace_id, schedule_id, scheduled_for DESC);

-- +goose Down

DROP TABLE extension_schedule_occurrences;
