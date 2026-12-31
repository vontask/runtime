-- +goose Up

ALTER TABLE scopes
    ADD COLUMN archived_at timestamptz,
    -- The scope whose archiving covers this one, which is often itself. Restoring that scope clears exactly its own rows,
    -- so something beneath it that was archived earlier stays archived.
    ADD COLUMN archive_id uuid,
    -- A deleted scope stays as a record of the name and place that revisions, releases, and audit records refer to.
    ADD COLUMN deleted_at timestamptz,
    ADD CONSTRAINT scopes_archive CHECK ((archived_at IS NULL) = (archive_id IS NULL)),
    ADD CONSTRAINT scopes_deletion CHECK (deleted_at IS NULL OR archived_at IS NOT NULL),
    ADD CONSTRAINT scopes_root_active CHECK (kind <> 'root' OR archived_at IS NULL),
    DROP CONSTRAINT scopes_parent_id_slug_key;

-- An archived scope keeps its slug, because it can return. A deleted one frees it.
CREATE UNIQUE INDEX scopes_slug ON scopes (parent_id, slug) WHERE deleted_at IS NULL;
CREATE INDEX scopes_parent ON scopes (parent_id);
CREATE INDEX scopes_archived ON scopes (archive_id) WHERE archive_id IS NOT NULL;

-- Whether either end is archived. Such an inclusion has no effect and is kept, so that restoring brings it back. It is
-- stored, because joining both scopes for every edge would make walks through deep graphs slow.
ALTER TABLE scope_inclusions ADD COLUMN suspended boolean NOT NULL DEFAULT false;

CREATE OR REPLACE VIEW group_edges AS
    SELECT workspace_id, parent_id, id AS child_id, true AS home FROM scopes
    WHERE parent_id IS NOT NULL AND archived_at IS NULL
    UNION ALL
    SELECT workspace_id, group_id, member_id, false FROM scope_inclusions WHERE environments = '{}' AND NOT suspended;

-- Instances of an archived application still belong to it until they are removed.
CREATE OR REPLACE VIEW group_matches AS
    SELECT workspace_id, application_id AS group_id, id AS instance_id, 'home' AS cause
    FROM instances WHERE removed_at IS NULL
    UNION ALL
    SELECT m.workspace_id, m.group_id, m.instance_id, 'included'
    FROM included_instances m JOIN instances i ON i.id = m.instance_id
    JOIN scopes g ON g.id = m.group_id AND g.archived_at IS NULL
    WHERE i.removed_at IS NULL
    UNION ALL
    SELECT n.workspace_id, n.group_id, i.id, 'included'
    FROM scope_inclusions n JOIN instances i ON i.application_id = n.member_id AND i.removed_at IS NULL
        AND i.environment_id = ANY (n.environments)
    WHERE NOT n.suspended
    UNION ALL
    SELECT r.workspace_id, r.group_id, i.id, 'rule'
    FROM group_rules r JOIN scopes g ON g.id = r.group_id AND g.archived_at IS NULL
    JOIN instances i ON i.workspace_id = r.workspace_id AND i.removed_at IS NULL
        AND (cardinality(r.applications) = 0 OR i.application_id = ANY (r.applications))
        AND (cardinality(r.environments) = 0 OR i.environment_id = ANY (r.environments))
        AND (cardinality(r.providers) = 0 OR i.provider = ANY (r.providers))
        AND i.labels @> r.labels
    WHERE r.ruled;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION included_members(root uuid)
RETURNS TABLE (application_id uuid, environment_id uuid, instance_id uuid) LANGUAGE sql STABLE AS $$
    -- UNION visits each group once, however many paths lead to it.
    WITH RECURSIVE below (id) AS (
        SELECT root UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
    )
    SELECT s.id, NULL::uuid, NULL::uuid FROM below b JOIN scopes s ON s.id = b.id
    WHERE s.kind = 'application' AND NOT root = ANY (s.lineage)
    UNION
    SELECT s.id, chosen.id, NULL::uuid FROM below b JOIN scope_inclusions n ON n.group_id = b.id AND NOT n.suspended
    JOIN scopes s ON s.id = n.member_id CROSS JOIN unnest(n.environments) AS chosen (id)
    WHERE NOT root = ANY (s.lineage)
    UNION
    SELECT i.application_id, i.environment_id, i.id
    FROM below b JOIN group_matches m ON m.group_id = b.id JOIN instances i ON i.id = m.instance_id
    JOIN scopes s ON s.id = i.application_id
    WHERE NOT root = ANY (s.lineage)
$$;
-- +goose StatementEnd

-- +goose Down

-- The older server knows no archived scopes. Every one becomes an ordinary scope again, and what was deleted keeps its
-- history under a slug that cannot collide.
UPDATE scopes SET slug = 'deleted-' || replace(id::text, '-', '') WHERE deleted_at IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION included_members(root uuid)
RETURNS TABLE (application_id uuid, environment_id uuid, instance_id uuid) LANGUAGE sql STABLE AS $$
    WITH RECURSIVE below (id) AS (
        SELECT root UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
    )
    SELECT s.id, NULL::uuid, NULL::uuid FROM below b JOIN scopes s ON s.id = b.id
    WHERE s.kind = 'application' AND NOT root = ANY (s.lineage)
    UNION
    SELECT s.id, chosen.id, NULL::uuid FROM below b JOIN scope_inclusions n ON n.group_id = b.id
    JOIN scopes s ON s.id = n.member_id CROSS JOIN unnest(n.environments) AS chosen (id)
    WHERE NOT root = ANY (s.lineage)
    UNION
    SELECT i.application_id, i.environment_id, i.id
    FROM below b JOIN group_matches m ON m.group_id = b.id JOIN instances i ON i.id = m.instance_id
    JOIN scopes s ON s.id = i.application_id
    WHERE NOT root = ANY (s.lineage)
$$;
-- +goose StatementEnd

CREATE OR REPLACE VIEW group_edges AS
    SELECT workspace_id, parent_id, id AS child_id, true AS home FROM scopes WHERE parent_id IS NOT NULL
    UNION ALL
    SELECT workspace_id, group_id, member_id, false FROM scope_inclusions WHERE environments = '{}';

CREATE OR REPLACE VIEW group_matches AS
    SELECT workspace_id, application_id AS group_id, id AS instance_id, 'home' AS cause
    FROM instances WHERE removed_at IS NULL
    UNION ALL
    SELECT m.workspace_id, m.group_id, m.instance_id, 'included'
    FROM included_instances m JOIN instances i ON i.id = m.instance_id
    WHERE i.removed_at IS NULL
    UNION ALL
    SELECT n.workspace_id, n.group_id, i.id, 'included'
    FROM scope_inclusions n JOIN instances i ON i.application_id = n.member_id AND i.removed_at IS NULL
        AND i.environment_id = ANY (n.environments)
    UNION ALL
    SELECT r.workspace_id, r.group_id, i.id, 'rule'
    FROM group_rules r JOIN instances i ON i.workspace_id = r.workspace_id AND i.removed_at IS NULL
        AND (cardinality(r.applications) = 0 OR i.application_id = ANY (r.applications))
        AND (cardinality(r.environments) = 0 OR i.environment_id = ANY (r.environments))
        AND (cardinality(r.providers) = 0 OR i.provider = ANY (r.providers))
        AND i.labels @> r.labels
    WHERE r.ruled;

DROP INDEX scopes_slug, scopes_parent, scopes_archived;

ALTER TABLE scope_inclusions DROP COLUMN suspended;

ALTER TABLE scopes
    DROP COLUMN deleted_at,
    DROP COLUMN archive_id,
    DROP COLUMN archived_at,
    ADD CONSTRAINT scopes_parent_id_slug_key UNIQUE (parent_id, slug);
