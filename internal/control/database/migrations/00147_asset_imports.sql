-- +goose Up

-- One import of files that DVC tracks. A server holds a claim while it works on it, as it does for a transfer. Whoever
-- changes an import locks its row first, then those of its transfers, and those of its entries last.
CREATE TABLE asset_imports (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    profile text NOT NULL,
    commit_id text NOT NULL CHECK (commit_id ~ '^([0-9a-f]{40}|[0-9a-f]{64})$'),
    label text,
    -- A trial reports what would be imported.
    trial boolean NOT NULL,
    -- The digest of the request, which finds an unfinished import when the request is repeated.
    fingerprint text NOT NULL,
    -- Every scope that receives an asset.
    scopes uuid[] NOT NULL CHECK (cardinality(scopes) > 0),
    state text NOT NULL DEFAULT 'surveying' CHECK (state IN (
        'surveying', 'running', 'succeeded', 'incomplete', 'failed', 'cancelled'
    )),
    reason text,
    code text,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    owner_id uuid,
    owner_name text,
    -- Every claim increases the attempt, which refuses the changes of an earlier one.
    attempt bigint NOT NULL DEFAULT 0,
    claimed_until timestamptz,
    failures integer NOT NULL DEFAULT 0,
    retry_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'incomplete', 'failed', 'cancelled')))
);

CREATE UNIQUE INDEX asset_imports_open ON asset_imports (workspace_id, author_id, fingerprint) WHERE finished_at IS NULL;
CREATE INDEX asset_imports_due ON asset_imports (created_at) WHERE finished_at IS NULL;
CREATE INDEX asset_imports_finished ON asset_imports (finished_at) WHERE finished_at IS NOT NULL;

-- One pointer, or one file of a directory that a pointer names.
CREATE TABLE asset_import_entries (
    import_id uuid NOT NULL,
    position integer NOT NULL,
    workspace_id uuid NOT NULL,
    scope_id uuid NOT NULL,
    path text NOT NULL,
    name text NOT NULL,
    -- Without the suffix of a directory. Null when the pointer had none that could be used.
    md5 text CHECK (md5 ~ '^[0-9a-f]{32}$'),
    directory boolean NOT NULL DEFAULT false,
    legacy boolean NOT NULL DEFAULT false,
    size bigint CHECK (size >= 0),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN (
        'pending', 'ready', 'running', 'published', 'expanded', 'blocked', 'cancelled'
    )),
    code text,
    stored boolean NOT NULL DEFAULT false,
    converted boolean NOT NULL DEFAULT false,
    -- The transfer and the version may be deleted before the report is.
    transfer_id uuid,
    asset_id uuid,
    version integer,
    -- The MD5 state after the given number of bytes. The transfer keeps the one of SHA-256.
    progress bytea,
    progress_format text,
    progress_offset bigint,
    PRIMARY KEY (import_id, position),
    FOREIGN KEY (workspace_id, import_id) REFERENCES asset_imports (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    CHECK ((state = 'blocked') = (code IS NOT NULL)),
    CHECK (state IN ('blocked', 'cancelled') OR md5 IS NOT NULL)
);

-- What was found under a key of the storage that DVC uses, so that a repeated import need not read it again. The keys
-- name their content.
CREATE TABLE asset_origins (
    workspace_id uuid NOT NULL REFERENCES workspaces,
    profile text NOT NULL,
    key text NOT NULL,
    size bigint NOT NULL CHECK (size > 0),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    converted boolean NOT NULL,
    PRIMARY KEY (workspace_id, profile, key)
);

-- +goose Down

DROP TABLE asset_origins, asset_import_entries, asset_imports;
