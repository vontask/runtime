-- +goose Up

-- A recovery keeps the address that it read, even if the mirror is redirected later. It is deleted with the mirror.
CREATE TABLE mirror_recoveries (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    url text NOT NULL,
    branch text NOT NULL,
    commit text,
    source jsonb,
    dry_run boolean NOT NULL DEFAULT true,
    skip_missing boolean NOT NULL DEFAULT false,
    -- Set before the first object is created. From then on the workspace is no longer expected to be empty.
    started boolean NOT NULL DEFAULT false,
    state text NOT NULL DEFAULT 'queued'
        CHECK (state IN ('queued', 'running', 'waiting', 'succeeded', 'failed', 'cancelled')),
    code text,
    message text,
    draft_id uuid,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    author_owner_id uuid,
    author_owner_name text,
    lease_id uuid,
    leased_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id)
);

CREATE INDEX mirror_recoveries_claim ON mirror_recoveries (id) WHERE state IN ('queued', 'running');
CREATE UNIQUE INDEX mirror_recoveries_active ON mirror_recoveries (workspace_id)
    WHERE state IN ('queued', 'running', 'waiting');

-- One row for each object in the commit. Target names what it became here, so a recovery that continues finds it again.
CREATE TABLE mirror_recovery_items (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    recovery_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN (
        'environment', 'scope', 'template', 'entry', 'secret', 'asset', 'content', 'datastore'
    )),
    -- Identifies the object within the commit.
    source text NOT NULL,
    action text NOT NULL CHECK (action IN ('create', 'match', 'supply', 'restore', 'skip')),
    status text NOT NULL CHECK (status IN ('planned', 'missing', 'applied', 'skipped', 'failed')),
    name text NOT NULL,
    scope_path text NOT NULL DEFAULT '',
    environment text,
    source_id uuid,
    scope_id uuid,
    environment_id uuid,
    target_id uuid,
    version integer,
    digest text,
    size bigint,
    uses integer,
    code text,
    UNIQUE (recovery_id, kind, source),
    FOREIGN KEY (workspace_id, recovery_id) REFERENCES mirror_recoveries (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX mirror_recovery_items_page ON mirror_recovery_items (recovery_id, id);

-- +goose Down

DROP TABLE mirror_recovery_items, mirror_recoveries;
