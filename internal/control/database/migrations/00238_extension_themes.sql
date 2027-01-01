-- +goose Up

-- Validated theme tokens and rewritten CSS for a theme version. References are rewritten to the immutable package path
-- when the version is installed.
CREATE TABLE extension_theme_versions (
    version_id uuid PRIMARY KEY REFERENCES extension_package_versions (id) ON DELETE CASCADE,
    tokens_light jsonb NOT NULL CHECK (jsonb_typeof(tokens_light) = 'object'),
    tokens_dark jsonb NOT NULL CHECK (jsonb_typeof(tokens_dark) = 'object'),
    css text,
    source_css text,
    asset_count integer NOT NULL DEFAULT 0 CHECK (asset_count BETWEEN 0 AND 2000)
);

-- +goose Down

DROP TABLE extension_theme_versions;
