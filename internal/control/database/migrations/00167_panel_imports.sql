-- +goose Up

-- Panel connections hold encrypted application and optional client keys for one Pterodactyl or Pelican panel.
CREATE TABLE panel_connections (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    product text NOT NULL CHECK (product IN ('pterodactyl', 'pelican')),
    address text NOT NULL CHECK (length(address) BETWEEN 8 AND 2048),
    -- Each replacement of the credentials seals a new version of the envelope.
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    ciphertext bytea NOT NULL,
    nonce bytea NOT NULL,
    wrapped_key bytea NOT NULL,
    key_nonce bytea NOT NULL,
    key_id text,
    has_client_key boolean NOT NULL DEFAULT false,
    verified_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, name)
);

CREATE TABLE panel_imports (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    connection_id uuid NOT NULL,
    scope_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    provider text NOT NULL CHECK (provider IN ('docker', 'pterodactyl', 'pelican')),
    dry_run boolean NOT NULL DEFAULT true,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    code text,
    message text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    author_owner_id uuid,
    author_owner_name text,
    locked_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, connection_id) REFERENCES panel_connections (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE INDEX panel_imports_claim ON panel_imports (state, id) WHERE state IN ('queued', 'running');
CREATE INDEX panel_imports_workspace ON panel_imports (workspace_id, id DESC);

CREATE TABLE panel_import_items (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    import_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN (
        'node', 'allocation', 'template', 'application', 'target', 'instance', 'release', 'variable', 'permission',
        'schedule', 'database', 'backup', 'capability'
    )),
    source_id text NOT NULL,
    source_name text NOT NULL DEFAULT '',
    action text NOT NULL CHECK (action IN ('create', 'update', 'skip', 'unsupported', 'conflict')),
    status text NOT NULL CHECK (status IN ('planned', 'applied', 'skipped', 'unsupported', 'failed')),
    target_kind text NOT NULL DEFAULT '',
    target_id uuid,
    message text NOT NULL DEFAULT '',
    details jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(details) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (import_id, kind, source_id),
    FOREIGN KEY (workspace_id, import_id) REFERENCES panel_imports (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX panel_import_items_page ON panel_import_items (import_id, id);
CREATE INDEX panel_import_items_status ON panel_import_items (import_id, status);

-- Idempotent mapping from a source panel object to the Runtime object that it became.
CREATE TABLE panel_import_objects (
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    connection_id uuid NOT NULL,
    kind text NOT NULL,
    source_id text NOT NULL,
    target_id uuid,
    fingerprint text,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (connection_id, kind, source_id),
    FOREIGN KEY (workspace_id, connection_id) REFERENCES panel_connections (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX panel_import_objects_target ON panel_import_objects (workspace_id, target_id);

-- +goose Down

DROP TABLE panel_import_objects, panel_import_items, panel_imports, panel_connections;
