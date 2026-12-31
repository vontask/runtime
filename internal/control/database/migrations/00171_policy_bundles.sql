-- +goose Up

ALTER TABLE policies DROP CONSTRAINT policies_kind_check;
ALTER TABLE policies ADD CONSTRAINT policies_kind_check
    CHECK (kind IN ('publication', 'deployment', 'administration', 'loop', 'detection'));

ALTER TABLE policy_versions ADD COLUMN detection jsonb CHECK (jsonb_typeof(detection) = 'object');

-- Deleted policies count as well, because their deletion changes what agents may do.
CREATE INDEX policies_retained ON policies (workspace_id) INCLUDE (version) WHERE kind IN ('loop', 'detection');

-- The current policy bundle of each agent. An agent has none until a loop policy first covers one of its instances.
CREATE TABLE policy_bundles (
    agent_id uuid PRIMARY KEY REFERENCES agents ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    -- Zero while no loop policy has covered an instance of the agent, so that there is no bundle yet.
    version bigint NOT NULL,
    -- The exact bytes that a signature covers.
    payload bytea NOT NULL,
    -- Digest of the content without its version and time of issue.
    content bytea NOT NULL,
    -- What the bundle was built from. Another value asks for a new comparison.
    fingerprint text NOT NULL,
    issued_at timestamptz NOT NULL DEFAULT now(),
    renew_at timestamptz NOT NULL DEFAULT now(),
    checked_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX policy_bundles_workspace_id ON policy_bundles (workspace_id);

-- +goose Down

DROP TABLE policy_bundles;
DROP INDEX policies_retained;

DELETE FROM policies WHERE kind = 'detection';
SET CONSTRAINTS ALL IMMEDIATE;

ALTER TABLE policy_versions DROP COLUMN detection;
ALTER TABLE policies DROP CONSTRAINT policies_kind_check;
ALTER TABLE policies ADD CONSTRAINT policies_kind_check
    CHECK (kind IN ('publication', 'deployment', 'administration', 'loop'));
