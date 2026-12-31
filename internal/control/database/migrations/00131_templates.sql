-- +goose Up

CREATE TABLE templates (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    latest_version integer NOT NULL DEFAULT 0 CHECK (latest_version >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id)
);

CREATE UNIQUE INDEX templates_name ON templates (scope_id, name) WHERE archived_at IS NULL;

-- Published revisions refer to versions by number, so a version is never changed or deleted.
CREATE TABLE template_versions (
    workspace_id uuid NOT NULL,
    template_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    -- The type json keeps the text whose digest is recorded.
    definition json NOT NULL,
    note text,
    -- The export version of the Egg that the definition was made from, and what became of each of its parts.
    origin text,
    report json,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (template_id, version),
    FOREIGN KEY (workspace_id, template_id) REFERENCES templates (workspace_id, id) ON DELETE CASCADE
);

-- +goose Down

DROP TABLE template_versions, templates;
