-- +goose Up

-- One event for one activation, claimed across server replicas with a lease. The event content is read from events;
-- the unique key stops a second server from delivering the same event twice.
CREATE TABLE extension_event_deliveries (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    activation_id uuid NOT NULL,
    event_transaction xid8 NOT NULL,
    event_id bigint NOT NULL,
    type text NOT NULL,
    resource_id uuid,
    scope_id uuid,
    environment_id uuid,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'delivered', 'failed')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_at timestamptz NOT NULL DEFAULT now(),
    lease_id uuid,
    leased_until timestamptz,
    last_error text,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (activation_id, event_transaction, event_id),
    CONSTRAINT extension_event_deliveries_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id),
    CHECK ((lease_id IS NULL) = (leased_until IS NULL))
);

CREATE INDEX extension_event_deliveries_activation ON extension_event_deliveries (workspace_id, activation_id, created_at);

-- +goose Down

DROP TABLE extension_event_deliveries;
