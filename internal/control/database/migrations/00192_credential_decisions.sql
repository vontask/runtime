-- +goose Up

-- What people decided about single credentials of live changes. A decision that needs a value waits for the agent, and is
-- then carried out as its author. It never holds a value.
CREATE TABLE credential_decisions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    change_id uuid NOT NULL REFERENCES loop_changes ON DELETE CASCADE,
    batch_id uuid NOT NULL,
    reference text NOT NULL,
    key text[] NOT NULL,
    digest text NOT NULL,
    decision text NOT NULL CHECK (decision IN ('adopt', 'map', 'rotate', 'except')),
    action text NOT NULL CHECK (action IN ('publish', 'propose')),
    reason text NOT NULL,
    name text,
    scope_id uuid,
    environment_id uuid,
    secret_id uuid,
    confirmation text,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'done', 'refused')),
    code text,
    message text,
    draft_id uuid REFERENCES drafts ON DELETE SET NULL,
    policy_id uuid,
    proposal_id uuid,
    revision bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((decision = 'map') = (secret_id IS NOT NULL)),
    CHECK ((state = 'refused') = (code IS NOT NULL))
);

CREATE UNIQUE INDEX credential_decisions_waiting ON credential_decisions (change_id, key) WHERE state = 'waiting';
CREATE INDEX credential_decisions_change ON credential_decisions (change_id, id);

-- +goose Down

DROP TABLE credential_decisions;
