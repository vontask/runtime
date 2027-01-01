-- +goose Up

-- A quota limits one resource at one scope, optionally for one principal. Null principal fields apply to everyone.
CREATE TABLE quotas (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    principal_kind text CHECK (principal_kind IN ('user', 'token')),
    principal_id uuid,
    resource text NOT NULL CHECK (resource IN (
        'instances', 'backups', 'backup_bytes', 'applications', 'environments', 'groups', 'templates',
        'assets', 'asset_bytes', 'datastores', 'workflows')),
    limit_amount bigint NOT NULL CHECK (limit_amount >= 0),
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CONSTRAINT quotas_unique UNIQUE NULLS NOT DISTINCT (workspace_id, scope_id, principal_kind, principal_id, resource),
    CHECK ((principal_kind IS NULL) = (principal_id IS NULL)),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX quotas_workspace ON quotas (workspace_id, id DESC);
CREATE INDEX quotas_scope ON quotas (workspace_id, scope_id);

-- Creators and replica authors let named-principal quotas count what that principal created. Records made before
-- this migration keep null authors and count only against scope-wide quotas.
ALTER TABLE scopes ADD COLUMN creator_kind text, ADD COLUMN creator_id uuid;
ALTER TABLE environments ADD COLUMN creator_kind text, ADD COLUMN creator_id uuid;
ALTER TABLE templates ADD COLUMN creator_kind text, ADD COLUMN creator_id uuid;
ALTER TABLE assets ADD COLUMN creator_kind text, ADD COLUMN creator_id uuid;
ALTER TABLE datastores ADD COLUMN creator_kind text, ADD COLUMN creator_id uuid;
ALTER TABLE targets ADD COLUMN replicas_author_kind text, ADD COLUMN replicas_author_id uuid;

-- +goose Down

ALTER TABLE targets DROP COLUMN replicas_author_id, DROP COLUMN replicas_author_kind;
ALTER TABLE datastores DROP COLUMN creator_id, DROP COLUMN creator_kind;
ALTER TABLE assets DROP COLUMN creator_id, DROP COLUMN creator_kind;
ALTER TABLE templates DROP COLUMN creator_id, DROP COLUMN creator_kind;
ALTER TABLE environments DROP COLUMN creator_id, DROP COLUMN creator_kind;
ALTER TABLE scopes DROP COLUMN creator_id, DROP COLUMN creator_kind;

DROP TABLE quotas;
