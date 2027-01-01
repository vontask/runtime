-- +goose Up

-- Serving package files looks a version up by its digest, so unknown digests cost one index lookup.
CREATE INDEX extension_package_versions_digest ON extension_package_versions (digest)
    WHERE state = 'installed';

-- +goose Down

DROP INDEX extension_package_versions_digest;
