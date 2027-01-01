-- +goose Up

CREATE TABLE datastores (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    owner_id uuid,
    owner_name text NOT NULL,
    name text NOT NULL CHECK (name <> ''),
    description text NOT NULL DEFAULT '',
    engine text NOT NULL CHECK (engine <> ''),
    endpoint_host text NOT NULL DEFAULT '',
    endpoint_port integer CHECK (endpoint_port IS NULL OR (endpoint_port BETWEEN 1 AND 65535)),
    endpoint_database text NOT NULL DEFAULT '',
    endpoint_options jsonb NOT NULL DEFAULT '{}'::jsonb,
    driver text NOT NULL DEFAULT 'external',
    archived_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id)
);

CREATE UNIQUE INDEX datastores_name ON datastores (workspace_id, lower(name)) WHERE archived_at IS NULL;
CREATE INDEX datastores_scope ON datastores (workspace_id, scope_id);

-- A datastore is available to applications in the scopes listed here and everything beneath them.
CREATE TABLE datastore_scopes (
    workspace_id uuid NOT NULL,
    datastore_id uuid NOT NULL,
    scope_id uuid NOT NULL,
    PRIMARY KEY (datastore_id, scope_id),
    FOREIGN KEY (workspace_id, datastore_id) REFERENCES datastores (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX datastore_scopes_scope ON datastore_scopes (workspace_id, scope_id);

-- Secret outputs point at an ordinary workspace secret, so their values are encrypted by the same vault and reach
-- agents as exact secret versions in a release manifest. Other outputs keep their public value here.
CREATE TABLE datastore_outputs (
    workspace_id uuid NOT NULL,
    datastore_id uuid NOT NULL,
    name text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9-]*$'),
    description text NOT NULL DEFAULT '',
    secret boolean NOT NULL DEFAULT false,
    latest_version integer NOT NULL DEFAULT 1 CHECK (latest_version > 0),
    value text,
    secret_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (datastore_id, name),
    UNIQUE (workspace_id, datastore_id, name),
    CHECK ((secret AND value IS NULL AND secret_id IS NOT NULL) OR (NOT secret AND value IS NOT NULL AND secret_id IS NULL)),
    FOREIGN KEY (workspace_id, datastore_id) REFERENCES datastores (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, secret_id) REFERENCES secrets (workspace_id, id)
);

CREATE INDEX datastore_outputs_secret ON datastore_outputs (workspace_id, secret_id);

CREATE TABLE datastore_bindings (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    datastore_id uuid NOT NULL,
    scope_id uuid NOT NULL,
    environment_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE NULLS NOT DISTINCT (datastore_id, scope_id, environment_id),
    FOREIGN KEY (workspace_id, datastore_id) REFERENCES datastores (workspace_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX datastore_bindings_datastore ON datastore_bindings (workspace_id, datastore_id);
CREATE INDEX datastore_bindings_scope ON datastore_bindings (workspace_id, scope_id);

-- Each item pins the output version it was created from, so a release keeps the value it resolved with.
CREATE TABLE datastore_binding_items (
    workspace_id uuid NOT NULL,
    binding_id uuid NOT NULL,
    datastore_id uuid NOT NULL,
    output_name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('variable', 'file')),
    path text NOT NULL,
    source text NOT NULL CHECK (source IN ('literal', 'secret')),
    pinned_version integer NOT NULL CHECK (pinned_version > 0),
    literal text,
    secret_id uuid,
    secret_version integer,
    PRIMARY KEY (binding_id, output_name, kind, path),
    CHECK ((source = 'literal' AND literal IS NOT NULL AND secret_id IS NULL AND secret_version IS NULL)
        OR (source = 'secret' AND literal IS NULL AND secret_id IS NOT NULL AND secret_version IS NOT NULL)),
    FOREIGN KEY (workspace_id, binding_id) REFERENCES datastore_bindings (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, datastore_id, output_name)
        REFERENCES datastore_outputs (workspace_id, datastore_id, name) ON DELETE RESTRICT
);

-- Driver operations are recorded without any credential values.
CREATE TABLE datastore_operations (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    datastore_id uuid NOT NULL,
    driver text NOT NULL,
    action text NOT NULL CHECK (action IN ('create', 'adopt', 'archive', 'remove')),
    state text NOT NULL CHECK (state IN ('succeeded', 'failed')),
    database_name text NOT NULL DEFAULT '',
    account_name text NOT NULL DEFAULT '',
    result jsonb,
    failure_code text,
    failure_message text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, datastore_id) REFERENCES datastores (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX datastore_operations_datastore ON datastore_operations (workspace_id, datastore_id, id DESC);

-- +goose Down

DROP TABLE datastore_operations, datastore_binding_items, datastore_bindings, datastore_outputs, datastore_scopes,
    datastores;
