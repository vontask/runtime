-- +goose Up

-- Installed extension packages belong to the installation, not to a workspace. Their identity is publisher/name.
CREATE TABLE extension_packages (
    id text PRIMARY KEY CHECK (id = publisher || '/' || name),
    publisher text NOT NULL CHECK (publisher ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(publisher) <= 64),
    name text NOT NULL CHECK (name ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(name) <= 64),
    kind text NOT NULL CHECK (kind IN ('theme', 'plugin')),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (publisher, name)
);

-- Versions are immutable. A removed version remains as a tombstone so the same version can never return with another
-- digest.
CREATE TABLE extension_package_versions (
    id uuid PRIMARY KEY,
    package_id text NOT NULL REFERENCES extension_packages (id) ON DELETE CASCADE,
    version text NOT NULL CHECK (length(version) BETWEEN 1 AND 100),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    manifest jsonb NOT NULL CHECK (jsonb_typeof(manifest) = 'object'),
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 0 AND 33554432),
    expanded_bytes bigint NOT NULL CHECK (expanded_bytes BETWEEN 0 AND 100663296),
    file_count integer NOT NULL CHECK (file_count BETWEEN 0 AND 2000),
    signature jsonb,
    publisher_key_id uuid,
    state text NOT NULL DEFAULT 'installed' CHECK (state IN ('installed', 'removed')),
    author_kind text NOT NULL CHECK (author_kind IN ('user', 'token', 'agent', 'integration', 'system', 'unknown')),
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (package_id, version),
    CHECK (jsonb_typeof(signature) = 'object' OR signature IS NULL)
);

CREATE INDEX extension_package_versions_package ON extension_package_versions (package_id, created_at DESC);

-- +goose Down

DROP TABLE extension_package_versions;
DROP TABLE extension_packages;
