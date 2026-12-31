-- +goose Up

-- HTTPS endpoints that are told about events. The position is the last event that became deliveries.
CREATE TABLE webhooks (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text NOT NULL,
    url text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    -- Event types, or every type of one kind as in deployment.*. An empty list stands for all of them.
    types text[] NOT NULL DEFAULT '{}',
    transaction xid8 NOT NULL,
    event_id bigint NOT NULL DEFAULT 0,
    -- The lease lets only one server send to an endpoint at a time.
    lease_id uuid,
    leased_until timestamptz,
    -- Failures in a row, over all deliveries.
    attempts integer NOT NULL DEFAULT 0,
    next_at timestamptz NOT NULL DEFAULT now(),
    failing_since timestamptz,
    code text,
    status integer,
    delivered_at timestamptz,
    -- When Runtime disabled it because it kept failing.
    suspended_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (suspended_at IS NULL OR NOT enabled)
);

CREATE UNIQUE INDEX webhooks_name ON webhooks (workspace_id, lower(name));
CREATE INDEX webhooks_next ON webhooks (next_at) WHERE enabled;

-- Signing secrets, encrypted like any other. An older one signs beside the newest until it expires.
CREATE TABLE webhook_secrets (
    id uuid PRIMARY KEY,
    webhook_id uuid NOT NULL REFERENCES webhooks ON DELETE CASCADE,
    workspace_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    ciphertext bytea NOT NULL,
    nonce bytea NOT NULL,
    wrapped_key bytea NOT NULL,
    key_nonce bytea NOT NULL,
    key_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    UNIQUE (webhook_id, version)
);

-- One event for one webhook. The message is stored so that every attempt sends the same bytes.
CREATE TABLE webhook_deliveries (
    id uuid PRIMARY KEY,
    webhook_id uuid NOT NULL REFERENCES webhooks ON DELETE CASCADE,
    position bigint GENERATED ALWAYS AS IDENTITY,
    event_id text NOT NULL,
    message text NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'delivered', 'failed')),
    attempts integer NOT NULL DEFAULT 0,
    next_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    attempted_at timestamptz,
    delivered_at timestamptz,
    code text,
    status integer,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (webhook_id, event_id)
);

CREATE UNIQUE INDEX webhook_deliveries_position ON webhook_deliveries (webhook_id, position);
CREATE INDEX webhook_deliveries_pending ON webhook_deliveries (webhook_id, position) WHERE state = 'pending';
CREATE INDEX webhook_deliveries_created ON webhook_deliveries (created_at);

-- +goose Down

DROP TABLE webhook_deliveries, webhook_secrets, webhooks;
