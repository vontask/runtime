-- +goose Up

-- Bounded log lines of plugin invocations. Rows are pruned after seven days together with events.
CREATE TABLE extension_logs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id uuid NOT NULL,
    activation_id uuid NOT NULL,
    invocation_id uuid,
    at timestamptz NOT NULL DEFAULT now(),
    level text NOT NULL CHECK (level IN ('debug', 'info', 'warn', 'error')),
    message text NOT NULL CHECK (octet_length(message) <= 8192),
    CONSTRAINT extension_logs_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id)
);

CREATE INDEX extension_logs_activation ON extension_logs (workspace_id, activation_id, at DESC, id DESC);

-- +goose Down

DROP TABLE extension_logs;
