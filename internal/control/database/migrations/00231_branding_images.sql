-- +goose Up

-- Branding images live in PostgreSQL so that every server serves them and no writable directory is needed.
CREATE TABLE branding_images (
    kind text PRIMARY KEY CHECK (kind IN ('logoLight', 'logoDark', 'mark', 'favicon')),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    content_type text NOT NULL CHECK (content_type IN ('image/png', 'image/webp', 'image/svg+xml', 'image/x-icon')),
    width integer NOT NULL CHECK (width BETWEEN 1 AND 2048),
    height integer NOT NULL CHECK (height BETWEEN 1 AND 2048),
    bytes integer NOT NULL CHECK (bytes BETWEEN 1 AND 524288),
    content bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK (octet_length(content) = bytes)
);

CREATE INDEX branding_images_digest ON branding_images (digest);

-- +goose Down

DROP TABLE branding_images;
