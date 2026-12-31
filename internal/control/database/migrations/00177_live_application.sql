-- +goose Up

-- A live deployment replaces files while the application keeps running.
ALTER TABLE deployments ADD COLUMN live boolean NOT NULL DEFAULT false CHECK (NOT live OR kind = 'release');

-- The newest revision when the deployment was requested. Live application only follows revisions that are newer than
-- every deployment of the target, so it never replaces what somebody chose after seeing them.
ALTER TABLE deployments ADD COLUMN head_revision bigint NOT NULL DEFAULT 0 CHECK (head_revision >= 0);

UPDATE deployments d SET head_revision = coalesce((
    SELECT max(r.number) FROM revisions r WHERE r.workspace_id = d.workspace_id AND r.created_at <= d.created_at), 0);

-- What live application last found for a target. It has a row only while policy asks for live application there.
CREATE TABLE live_applications (
    target_id uuid PRIMARY KEY REFERENCES targets ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    revision bigint NOT NULL,
    -- The active release that the revision was compared with. A deleted one is compared again.
    release_id uuid REFERENCES releases ON DELETE SET NULL,
    state text NOT NULL CHECK (state IN ('current', 'applying', 'waiting', 'paused', 'blocked')),
    code text,
    message text,
    path text,
    deployment_id uuid REFERENCES deployments ON DELETE SET NULL,
    checked_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL
);

CREATE INDEX live_applications_workspace ON live_applications (workspace_id);

-- +goose Down

DROP TABLE live_applications;
ALTER TABLE deployments DROP COLUMN head_revision, DROP COLUMN live;
