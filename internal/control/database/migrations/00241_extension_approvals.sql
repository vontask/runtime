-- +goose Up

-- One approval row for each requested permission, outbound host, event, schedule or storage amount of an activation.
CREATE TABLE extension_approvals (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    activation_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('permission', 'outbound_host', 'event', 'schedule', 'storage')),
    value text NOT NULL CHECK (length(value) BETWEEN 1 AND 4096),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'approved', 'rejected', 'withdrawn')),
    requested_version_id uuid NOT NULL REFERENCES extension_package_versions (id),
    requested_at timestamptz NOT NULL DEFAULT now(),
    decided_by_kind text CHECK (decided_by_kind IN (
        'user', 'token', 'agent', 'integration', 'system', 'unknown'
    )),
    decided_by_id uuid,
    decided_by_name text,
    decided_at timestamptz,
    reason text,
    UNIQUE (activation_id, kind, value),
    CONSTRAINT extension_approvals_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id),
    CHECK ((state = 'pending') = (decided_at IS NULL)),
    CHECK ((decided_at IS NULL) = (decided_by_kind IS NULL)),
    CHECK ((decided_at IS NULL) = (decided_by_name IS NULL))
);

CREATE INDEX extension_approvals_activation ON extension_approvals (workspace_id, activation_id, kind);

-- +goose Down

DROP TABLE extension_approvals;
