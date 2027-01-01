-- +goose Up

-- One row of installation-wide extension settings, present from the start with extensions enabled.
CREATE TABLE extension_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    enabled boolean NOT NULL DEFAULT true,
    signatures_required boolean NOT NULL DEFAULT false,
    active_theme_version_id uuid REFERENCES extension_package_versions (id) ON DELETE SET NULL,
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    changed_at timestamptz,
    author_kind text CHECK (author_kind IN ('user', 'token', 'agent', 'integration', 'system', 'unknown')),
    author_id uuid,
    author_name text,
    CHECK ((changed_at IS NULL) = (author_kind IS NULL)),
    CHECK ((changed_at IS NULL) = (author_name IS NULL))
);

INSERT INTO extension_settings (singleton, enabled) VALUES (true, true);

-- +goose Down

DROP TABLE extension_settings;
