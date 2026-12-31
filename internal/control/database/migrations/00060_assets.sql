-- +goose Up

-- Bytes in asset storage. The ID ends the storage key, so a key is never reused after its object is collected.
CREATE TABLE asset_objects (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    size bigint NOT NULL CHECK (size > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    -- Nothing may use a discarded object. Its row remains until storage confirms that the bytes are gone.
    discarded_at timestamptz,
    UNIQUE (workspace_id, id)
);

CREATE UNIQUE INDEX asset_objects_live ON asset_objects (workspace_id, digest) WHERE discarded_at IS NULL;
CREATE INDEX asset_objects_discarded ON asset_objects (discarded_at) WHERE discarded_at IS NOT NULL;

CREATE TABLE assets (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    name text NOT NULL,
    latest_version integer NOT NULL DEFAULT 0 CHECK (latest_version >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id)
);

CREATE UNIQUE INDEX assets_name ON assets (scope_id, name) WHERE archived_at IS NULL;

-- Versions outlive their content, so history can still say what a revision used.
CREATE TABLE asset_versions (
    workspace_id uuid NOT NULL,
    asset_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    digest text NOT NULL,
    size bigint NOT NULL,
    label text,
    -- Null once the content was collected.
    object_id uuid,
    -- When collection first found nothing that reaches this version. Every new reference clears it.
    unreferenced_at timestamptz,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (asset_id, version),
    UNIQUE (workspace_id, asset_id, version),
    FOREIGN KEY (workspace_id, asset_id) REFERENCES assets (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, object_id) REFERENCES asset_objects (workspace_id, id)
);

CREATE INDEX asset_versions_object ON asset_versions (object_id) WHERE object_id IS NOT NULL;

-- The ID is also the ID of the object that the upload creates.
CREATE TABLE asset_uploads (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    scope_id uuid NOT NULL,
    name text NOT NULL,
    label text,
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    size bigint NOT NULL CHECK (size > 0),
    part_size bigint NOT NULL CHECK (part_size > 0),
    received bigint NOT NULL DEFAULT 0 CHECK (received >= 0 AND received <= size),
    session text,
    tags text[] NOT NULL DEFAULT '{}',
    -- The SHA-256 state after the received bytes, so that completing an upload reads nothing back.
    progress bytea,
    -- One request at a time may touch storage. A crashed server's claim lapses.
    claim uuid,
    claimed_until timestamptz,
    -- Set when the upload has become a version.
    asset_id uuid,
    version integer,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, asset_id, version) REFERENCES asset_versions (workspace_id, asset_id, version)
);

CREATE INDEX asset_uploads_author ON asset_uploads (workspace_id, author_id, id);
CREATE INDEX asset_uploads_expiry ON asset_uploads (expires_at);

CREATE TABLE release_assets (
    workspace_id uuid NOT NULL,
    release_id uuid NOT NULL,
    path text NOT NULL,
    asset_id uuid NOT NULL,
    version integer NOT NULL,
    digest text NOT NULL,
    PRIMARY KEY (release_id, path),
    FOREIGN KEY (workspace_id, release_id) REFERENCES releases (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, asset_id, version) REFERENCES asset_versions (workspace_id, asset_id, version)
);

CREATE INDEX release_assets_version ON release_assets (asset_id, version);
CREATE INDEX release_assets_digest ON release_assets (workspace_id, digest);

-- An expired release keeps its manifest and history but can no longer be deployed.
ALTER TABLE releases ADD COLUMN expired_at timestamptz;

-- A null limit keeps everything. A release or revision is kept when either limit covers it.
CREATE TABLE content_retention (
    workspace_id uuid PRIMARY KEY REFERENCES workspaces ON DELETE CASCADE,
    release_count integer CHECK (release_count > 0),
    release_days integer CHECK (release_days > 0),
    revision_count integer CHECK (revision_count > 0),
    revision_days integer CHECK (revision_days > 0),
    grace_days integer NOT NULL DEFAULT 14 CHECK (grace_days > 0),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Assets share the content family, because they claim a path in the same tree as files.
ALTER TABLE entry_versions
    ADD COLUMN asset_id uuid,
    ADD COLUMN asset_version integer,
    DROP CONSTRAINT entry_versions_kind_check,
    ALTER COLUMN family SET EXPRESSION AS (
        CASE WHEN kind IN ('file', 'patch', 'exclusion', 'asset') THEN 'content' ELSE kind END
    ),
    ADD CONSTRAINT entry_versions_kind_check
        CHECK (kind IN ('file', 'patch', 'exclusion', 'variable', 'workload', 'asset')),
    ADD CONSTRAINT entry_versions_asset_check
        CHECK (num_nonnulls(asset_id, asset_version) = CASE WHEN kind = 'asset' AND NOT deleted THEN 2 ELSE 0 END),
    ADD CONSTRAINT entry_versions_asset FOREIGN KEY (workspace_id, asset_id, asset_version)
        REFERENCES asset_versions (workspace_id, asset_id, version);

CREATE INDEX entry_versions_asset ON entry_versions (asset_id, asset_version) WHERE asset_id IS NOT NULL;

ALTER TABLE draft_changes
    ADD COLUMN asset_id uuid,
    ADD COLUMN asset_version integer,
    DROP CONSTRAINT draft_changes_kind_check,
    ALTER COLUMN family SET EXPRESSION AS (
        CASE WHEN kind IN ('file', 'patch', 'exclusion', 'asset') THEN 'content' ELSE kind END
    ),
    ADD CONSTRAINT draft_changes_kind_check
        CHECK (kind IN ('file', 'patch', 'exclusion', 'variable', 'workload', 'asset')),
    ADD CONSTRAINT draft_changes_asset_check
        CHECK (num_nonnulls(asset_id, asset_version) = CASE WHEN kind = 'asset' AND NOT deleted THEN 2 ELSE 0 END),
    ADD CONSTRAINT draft_changes_asset FOREIGN KEY (workspace_id, asset_id, asset_version)
        REFERENCES asset_versions (workspace_id, asset_id, version);

CREATE INDEX draft_changes_asset ON draft_changes (asset_id, asset_version) WHERE asset_id IS NOT NULL;

-- +goose Down

DELETE FROM draft_changes WHERE kind = 'asset';
DELETE FROM entry_versions WHERE kind = 'asset';

ALTER TABLE draft_changes
    DROP COLUMN asset_id,
    DROP COLUMN asset_version,
    DROP CONSTRAINT draft_changes_kind_check,
    ALTER COLUMN family SET EXPRESSION AS (
        CASE WHEN kind IN ('file', 'patch', 'exclusion') THEN 'content' ELSE kind END
    ),
    ADD CONSTRAINT draft_changes_kind_check
        CHECK (kind IN ('file', 'patch', 'exclusion', 'variable', 'workload'));

ALTER TABLE entry_versions
    DROP COLUMN asset_id,
    DROP COLUMN asset_version,
    DROP CONSTRAINT entry_versions_kind_check,
    ALTER COLUMN family SET EXPRESSION AS (
        CASE WHEN kind IN ('file', 'patch', 'exclusion') THEN 'content' ELSE kind END
    ),
    ADD CONSTRAINT entry_versions_kind_check
        CHECK (kind IN ('file', 'patch', 'exclusion', 'variable', 'workload'));

ALTER TABLE releases DROP COLUMN expired_at;

DROP TABLE content_retention, release_assets, asset_uploads, asset_versions, assets, asset_objects;
