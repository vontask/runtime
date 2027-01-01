-- +goose Up

-- One file of an instance whose bytes the server wants in asset storage. A row is open until it is stored or has
-- failed. Its transfer is set while an agent sends the content.
CREATE TABLE asset_requests (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    instance_id uuid NOT NULL,
    placement bigint NOT NULL,
    path text NOT NULL,
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    size bigint NOT NULL CHECK (size > 0),
    -- The asset that the content becomes a version of.
    scope_id uuid NOT NULL,
    name text NOT NULL,
    label text,
    -- What asked, and its own record there. Neither has a foreign key, because the table belongs to every holder alike.
    holder text NOT NULL,
    reference uuid NOT NULL,
    state text NOT NULL DEFAULT 'wanted' CHECK (state IN ('wanted', 'stored', 'failed', 'withdrawn')),
    transfer_id uuid REFERENCES transfers ON DELETE SET NULL,
    code text,
    asset_id uuid,
    version integer,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    owner_id uuid,
    owner_name text,
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    CHECK ((finished_at IS NULL) = (state = 'wanted')),
    CHECK ((state = 'failed') = (code IS NOT NULL)),
    CHECK ((state = 'stored') = (asset_id IS NOT NULL AND version IS NOT NULL))
);

CREATE UNIQUE INDEX asset_requests_reference ON asset_requests (workspace_id, holder, reference)
    WHERE state = 'wanted';
CREATE INDEX asset_requests_history ON asset_requests (workspace_id, holder, reference, id);
CREATE INDEX asset_requests_content ON asset_requests (workspace_id, digest) WHERE state = 'wanted';
CREATE INDEX asset_requests_instance ON asset_requests (instance_id) WHERE state = 'wanted';
CREATE INDEX asset_requests_transfer ON asset_requests (transfer_id) WHERE transfer_id IS NOT NULL;
CREATE INDEX asset_requests_finished ON asset_requests (finished_at) WHERE finished_at IS NOT NULL;

-- The instance whose live file became this version. Null for content that a person or an import supplied.
ALTER TABLE asset_versions
    ADD COLUMN source_instance_id uuid,
    ADD FOREIGN KEY (workspace_id, source_instance_id) REFERENCES instances (workspace_id, id);

CREATE INDEX asset_versions_source ON asset_versions (source_instance_id) WHERE source_instance_id IS NOT NULL;

-- +goose Down

ALTER TABLE asset_versions DROP COLUMN source_instance_id;

DROP TABLE asset_requests;

-- An earlier version cannot finish an upload that comes from an agent.
UPDATE transfers t SET state = 'cancelled', code = NULL, reason = NULL, finished_at = now()
WHERE t.finished_at IS NULL AND t.purpose = 'asset' AND EXISTS (
    SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.side = 'source' AND e.kind = 'agent');
