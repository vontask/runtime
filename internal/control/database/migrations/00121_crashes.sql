-- +goose Up

-- What agents reported about applications that exited by themselves. The newest are kept for each instance.
CREATE TABLE instance_crashes (
    instance_id uuid NOT NULL REFERENCES instances ON DELETE CASCADE,
    -- The agent's own identifier, which is the same whenever it reports the same exit.
    id text NOT NULL,
    release_id uuid,
    started_at timestamptz,
    at timestamptz NOT NULL,
    exit_code integer NOT NULL,
    memory_exhausted boolean NOT NULL,
    restarted boolean NOT NULL,
    output text NOT NULL,
    PRIMARY KEY (instance_id, id)
);

CREATE INDEX instance_crashes_at ON instance_crashes (instance_id, at DESC, id);

-- +goose Down

DROP TABLE instance_crashes;
