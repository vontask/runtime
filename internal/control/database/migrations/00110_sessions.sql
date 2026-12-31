-- +goose Up

-- Which server holds each agent's session channel. A server confirms its channels every few seconds, so an older row
-- belongs to a server that stopped without deleting it.
CREATE TABLE agent_channels (
    agent_id uuid PRIMARY KEY REFERENCES agents ON DELETE CASCADE,
    connection_id uuid NOT NULL UNIQUE,
    -- Where other servers reach the holder. Empty when it has no such address.
    address text NOT NULL,
    connected_at timestamptz NOT NULL DEFAULT now(),
    seen_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down

DROP TABLE agent_channels;
