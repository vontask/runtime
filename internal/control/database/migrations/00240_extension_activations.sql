-- +goose Up

-- An activation places an installed plugin in a workspace at a scope. The scope may be the workspace root or a scope
-- beneath it; a more specific activation of the same plugin shadows an ancestor.
CREATE TABLE extension_activations (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    package_id text NOT NULL REFERENCES extension_packages (id),
    version_id uuid NOT NULL REFERENCES extension_package_versions (id),
    previous_version_id uuid REFERENCES extension_package_versions (id),
    pending_version_id uuid REFERENCES extension_package_versions (id),
    state text NOT NULL CHECK (state IN (
        'pending_approval', 'active', 'update_pending', 'degraded', 'disabled'
    )),
    settings jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object'),
    failure_count integer NOT NULL DEFAULT 0 CHECK (failure_count >= 0),
    circuit_until timestamptz,
    degraded_reason text,
    created_by_kind text NOT NULL CHECK (created_by_kind IN (
        'user', 'token', 'agent', 'integration', 'system', 'unknown', 'plugin'
    )),
    created_by_id uuid,
    created_by_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, package_id, scope_id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    CHECK (pending_version_id IS NULL OR pending_version_id <> version_id),
    CHECK (previous_version_id IS NULL OR previous_version_id <> version_id),
    CHECK (state <> 'update_pending' OR pending_version_id IS NOT NULL)
);

CREATE INDEX extension_activations_scope ON extension_activations (workspace_id, scope_id, package_id);
CREATE INDEX extension_activations_package ON extension_activations (workspace_id, package_id, scope_id);

-- Every version that an activation has been approved to run. At most one row per activation is current.
CREATE TABLE extension_activation_versions (
    workspace_id uuid NOT NULL,
    activation_id uuid NOT NULL,
    version_id uuid NOT NULL REFERENCES extension_package_versions (id),
    approved_at timestamptz NOT NULL DEFAULT now(),
    retired_at timestamptz,
    PRIMARY KEY (activation_id, version_id),
    CONSTRAINT extension_activation_versions_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id)
);

CREATE UNIQUE INDEX extension_activation_versions_current ON extension_activation_versions (activation_id)
    WHERE retired_at IS NULL;
CREATE INDEX extension_activation_versions_workspace ON extension_activation_versions (workspace_id, activation_id);

-- +goose Down

DROP TABLE extension_activation_versions;
DROP TABLE extension_activations;
