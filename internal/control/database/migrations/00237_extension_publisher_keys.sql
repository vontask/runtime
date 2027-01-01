-- +goose Up

-- Administrators choose which Ed25519 publisher keys, identified by publisher, make a package trusted.
CREATE TABLE extension_publisher_keys (
    id uuid PRIMARY KEY,
    publisher text NOT NULL CHECK (publisher ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(publisher) <= 64),
    public_key text NOT NULL,
    fingerprint text NOT NULL CHECK (length(fingerprint) BETWEEN 1 AND 200),
    label text NOT NULL DEFAULT '' CHECK (length(label) <= 200),
    created_at timestamptz NOT NULL DEFAULT now(),
    author_kind text NOT NULL CHECK (author_kind IN ('user', 'token', 'agent', 'integration', 'system', 'unknown')),
    author_id uuid,
    author_name text NOT NULL,
    revoked_at timestamptz,
    UNIQUE (publisher, fingerprint)
);

CREATE INDEX extension_publisher_keys_publisher ON extension_publisher_keys (publisher, created_at DESC);

ALTER TABLE extension_package_versions
    ADD CONSTRAINT extension_package_versions_publisher_key
    FOREIGN KEY (publisher_key_id) REFERENCES extension_publisher_keys (id);

-- +goose Down

ALTER TABLE extension_package_versions DROP CONSTRAINT extension_package_versions_publisher_key;
DROP TABLE extension_publisher_keys;
