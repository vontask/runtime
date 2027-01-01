-- +goose Up

-- Archives live in PostgreSQL in bounded chunks so every server sees them and a restored database keeps its packages.
CREATE TABLE extension_package_chunks (
    version_id uuid NOT NULL REFERENCES extension_package_versions (id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    content bytea NOT NULL CHECK (octet_length(content) <= 1048576),
    PRIMARY KEY (version_id, position)
);

CREATE TABLE extension_package_files (
    version_id uuid NOT NULL REFERENCES extension_package_versions (id) ON DELETE CASCADE,
    path text NOT NULL CHECK (length(path) BETWEEN 1 AND 1024),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 0 AND 100663296),
    media_type text NOT NULL,
    PRIMARY KEY (version_id, path)
);

-- A dependency names a package identity even when that package is not installed yet.
CREATE TABLE extension_package_dependencies (
    version_id uuid NOT NULL REFERENCES extension_package_versions (id) ON DELETE CASCADE,
    dependency_id text NOT NULL,
    version_range text NOT NULL CHECK (length(version_range) BETWEEN 1 AND 200),
    PRIMARY KEY (version_id, dependency_id)
);

-- Everything a package asks of the installation, before activation decides which requests a workspace approves.
CREATE TABLE extension_package_requests (
    version_id uuid NOT NULL REFERENCES extension_package_versions (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('permission', 'outbound_host', 'event', 'schedule', 'storage')),
    value text NOT NULL CHECK (length(value) BETWEEN 1 AND 4096),
    PRIMARY KEY (version_id, kind, value)
);

-- +goose Down

DROP TABLE extension_package_requests;
DROP TABLE extension_package_dependencies;
DROP TABLE extension_package_files;
DROP TABLE extension_package_chunks;
