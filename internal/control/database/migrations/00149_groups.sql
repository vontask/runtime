-- +goose Up

ALTER TABLE instances ADD COLUMN labels jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(labels) = 'object');

-- What a grant on a group does with members that do not live there. Existing grants keep exactly their effect.
ALTER TABLE grants ADD COLUMN included text NOT NULL DEFAULT 'none'
    CHECK (included IN ('none', 'approval', 'automatic'));

CREATE INDEX grants_scope ON grants (scope_id);

-- One row for each group whose included members or rule have ever been edited.
CREATE TABLE group_rules (
    group_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    -- An instance matches one value of every list that is not empty, and all of the labels.
    applications uuid[] NOT NULL DEFAULT '{}',
    environments uuid[] NOT NULL DEFAULT '{}',
    providers text[] NOT NULL DEFAULT '{}',
    labels jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(labels) = 'object'),
    ruled boolean NOT NULL GENERATED ALWAYS AS (
        cardinality(applications) > 0 OR cardinality(environments) > 0 OR cardinality(providers) > 0
            OR labels <> '{}'::jsonb
    ) STORED,
    FOREIGN KEY (workspace_id, group_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX group_rules_workspace ON group_rules (workspace_id) WHERE ruled;

-- Groups and applications that a group includes. Their homes stay where they are. The server refuses an inclusion that
-- would close a circle with the homes and the other inclusions. It reads the graph under lock_groups.
CREATE TABLE scope_inclusions (
    workspace_id uuid NOT NULL,
    group_id uuid NOT NULL,
    member_id uuid NOT NULL,
    -- Limits an included application to these environments. Empty means all of them.
    environments uuid[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (group_id, member_id),
    CHECK (group_id <> member_id),
    FOREIGN KEY (workspace_id, group_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    CONSTRAINT scope_inclusions_member FOREIGN KEY (workspace_id, member_id) REFERENCES scopes (workspace_id, id)
);

CREATE INDEX scope_inclusions_member ON scope_inclusions (member_id);
CREATE INDEX scope_inclusions_workspace ON scope_inclusions (workspace_id);

CREATE TABLE included_instances (
    workspace_id uuid NOT NULL,
    group_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    PRIMARY KEY (group_id, instance_id),
    FOREIGN KEY (workspace_id, group_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX included_instances_instance ON included_instances (instance_id);
CREATE INDEX included_instances_workspace ON included_instances (workspace_id);

-- A role on one instance. Kept apart from grants, so that a check of a scope never counts access to single instances.
CREATE TABLE instance_grants (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    instance_id uuid NOT NULL,
    user_id uuid,
    token_id uuid,
    subject_id uuid GENERATED ALWAYS AS (coalesce(user_id, token_id)) STORED,
    role text NOT NULL CHECK (role IN ('viewer', 'developer', 'operator', 'admin', 'custom')),
    role_id uuid,
    -- As in grants. Triggers keep it equal to the role.
    authority text[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(user_id, token_id) = 1),
    CHECK ((role = 'custom') = (role_id IS NOT NULL)),
    CONSTRAINT instance_grants_unique
        UNIQUE NULLS NOT DISTINCT (workspace_id, subject_id, instance_id, role, role_id),
    CONSTRAINT instance_grants_role FOREIGN KEY (workspace_id, role_id) REFERENCES roles (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, user_id) REFERENCES members (workspace_id, user_id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, token_id) REFERENCES tokens (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX instance_grants_subject ON instance_grants (subject_id, workspace_id);
CREATE INDEX instance_grants_instance ON instance_grants (instance_id);
CREATE INDEX instance_grants_role ON instance_grants (role_id) WHERE role_id IS NOT NULL;

-- One row for each grant on a group and present instance that the group contains without being its home. A row disappears
-- in the transaction that ends the membership, so an approval never outlives it. Access checks read this table and
-- nothing about the graph.
CREATE TABLE instance_access (
    grant_id uuid NOT NULL REFERENCES grants ON DELETE CASCADE,
    instance_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'approved', 'rejected')),
    -- The request that brought the instance. One transaction makes one request for each grant.
    request_id uuid,
    requested_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (grant_id, instance_id),
    CHECK ((state = 'approved') = (request_id IS NULL)),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX instance_access_instance ON instance_access (instance_id);
CREATE INDEX instance_access_request ON instance_access (workspace_id, request_id) WHERE request_id IS NOT NULL;

-- The same for applications, so that an instance created later has the state of its application.
CREATE TABLE application_access (
    grant_id uuid NOT NULL REFERENCES grants ON DELETE CASCADE,
    application_id uuid NOT NULL,
    -- Null when the application is included in every environment.
    environment_id uuid,
    workspace_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'approved', 'rejected')),
    request_id uuid,
    requested_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (grant_id, application_id, environment_id),
    CHECK ((state = 'approved') = (request_id IS NULL)),
    FOREIGN KEY (workspace_id, application_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX application_access_application ON application_access (application_id);
CREATE INDEX application_access_request ON application_access (workspace_id, request_id) WHERE request_id IS NOT NULL;

-- Every grant that reaches an instance, however it does. Checks of a single instance and explanations of access both
-- read this, so they cannot disagree. Only permissions that concern an instance count where direct is false.
CREATE VIEW instance_authority AS
    SELECT i.workspace_id, i.id AS instance_id, g.subject_id, g.id AS grant_id, g.authority, 'approved' AS state,
        true AS direct
    FROM instances i JOIN scopes s ON s.id = i.application_id
    JOIN grants g ON g.workspace_id = i.workspace_id AND g.scope_id = ANY (s.lineage)
        AND (g.environment_id IS NULL OR g.environment_id = i.environment_id)
    UNION ALL
    SELECT a.workspace_id, a.instance_id, g.subject_id, g.id, g.authority, a.state, false
    FROM instance_access a JOIN grants g ON g.id = a.grant_id
    UNION ALL
    SELECT workspace_id, instance_id, subject_id, id, authority, 'approved', false FROM instance_grants;

-- Everything that a group contains as a whole. An application limited to environments is not an edge, because only some
-- of its instances belong to the group.
CREATE VIEW group_edges AS
    SELECT workspace_id, parent_id, id AS child_id, true AS home FROM scopes WHERE parent_id IS NOT NULL
    UNION ALL
    SELECT workspace_id, group_id, member_id, false FROM scope_inclusions WHERE environments = '{}';

-- Why each present instance belongs directly to a group or application. An instance can have several rows.
CREATE VIEW group_matches AS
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

-- One request that acts on many instances. Its targets never change after it is confirmed.
CREATE TABLE bulk_operations (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    action text NOT NULL CHECK (action IN ('start', 'stop', 'restart')),
    state text NOT NULL DEFAULT 'running' CHECK (state IN ('running', 'paused', 'cancelled', 'finished')),
    -- Why it is paused, when nobody asked for that.
    code text,
    batch_size integer NOT NULL CHECK (batch_size > 0),
    parallel integer NOT NULL CHECK (parallel > 0),
    failure_limit integer NOT NULL CHECK (failure_limit >= 0),
    -- Failures count from here again after somebody resumes it.
    forgiven integer NOT NULL DEFAULT 0,
    -- What the author chose, as names that stay readable when something is deleted.
    selection jsonb NOT NULL,
    -- Whether the author could not read every instance of the selection. The others are not targets.
    incomplete boolean NOT NULL,
    -- The operation whose failed instances this one repeats.
    origin_id uuid REFERENCES bulk_operations ON DELETE SET NULL,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

CREATE INDEX bulk_operations_workspace ON bulk_operations (workspace_id, id);
CREATE INDEX bulk_operations_active ON bulk_operations (id) WHERE finished_at IS NULL;

CREATE TABLE bulk_results (
    bulk_id uuid NOT NULL REFERENCES bulk_operations ON DELETE CASCADE,
    instance_id uuid NOT NULL REFERENCES instances ON DELETE CASCADE,
    position integer NOT NULL,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'refused', 'skipped', 'cancelled')),
    -- The groups that contained the instance directly, and how.
    reasons jsonb NOT NULL,
    operation_id uuid,
    code text,
    message text,
    PRIMARY KEY (bulk_id, instance_id),
    CHECK ((code IS NULL) = (message IS NULL))
);

CREATE UNIQUE INDEX bulk_results_position ON bulk_results (bulk_id, position);
CREATE INDEX bulk_results_instance ON bulk_results (instance_id);

-- +goose StatementBegin
CREATE FUNCTION group_lock_key(workspace uuid) RETURNS bigint LANGUAGE sql IMMUTABLE AS $$
    SELECT hashtextextended('groups/' || workspace::text, 0)
$$;

-- Changes to groups and to grants on them take turns, because two that are each valid can form a circle together.
CREATE FUNCTION lock_groups(workspace uuid) RETURNS void LANGUAGE sql AS $$
    SELECT pg_advisory_xact_lock(group_lock_key(workspace))
$$;

-- The same for every row that one transaction adds to a grant.
CREATE FUNCTION access_request(grant_id uuid) RETURNS uuid LANGUAGE sql STABLE AS $$
    SELECT md5(grant_id::text || pg_current_xact_id()::text || now()::text)::uuid
$$;

-- Tells open sessions and dashboards at once that somebody's access has changed.
CREATE FUNCTION announce_instance_access(workspace uuid, changed uuid) RETURNS void LANGUAGE sql AS $$
    INSERT INTO events (workspace_id, type, resource_id) VALUES (workspace, 'instance_access.changed', changed);

    SELECT pg_notify('runtime_events', workspace::text)
$$;

-- Whether every member of every group lives there, so that nothing in this file has any work to do.
CREATE FUNCTION groups_plain(workspace uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT NOT EXISTS (SELECT 1 FROM scope_inclusions WHERE workspace_id = workspace)
        AND NOT EXISTS (SELECT 1 FROM group_rules WHERE workspace_id = workspace AND ruled)
        AND NOT EXISTS (SELECT 1 FROM included_instances WHERE workspace_id = workspace)
$$;

-- Everything a group contains without being its home. A row without an instance stands for an application, and its
-- environment is null when the application is included in all of them.
CREATE FUNCTION included_members(root uuid)
RETURNS TABLE (application_id uuid, environment_id uuid, instance_id uuid) LANGUAGE sql STABLE AS $$
    -- UNION visits each group once, however many paths lead to it.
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

-- Compares every grant that reaches the changed groups with what it covers now. An automatic grant covers something new
-- at once only when the change is trusted, which means that somebody has checked that its author may grant that access.
-- The caller holds lock_groups.
CREATE FUNCTION settle_group_access(workspace uuid, changed uuid[], trusted boolean) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    root uuid;
    present jsonb;
    units jsonb;
    altered bigint;
    total bigint;
BEGIN
    FOR root IN
        -- UNION visits each group once, however many paths lead to it.
        WITH RECURSIVE above (id) AS (
            SELECT unnest(changed) UNION SELECT e.parent_id FROM above a JOIN group_edges e ON e.child_id = a.id
        )
        SELECT a.id FROM above a WHERE EXISTS (SELECT 1 FROM grants g WHERE g.scope_id = a.id AND g.included <> 'none')
    LOOP
        total := 0;

        SELECT coalesce(jsonb_agg(m) FILTER (WHERE m.instance_id IS NULL), '[]'),
            coalesce(jsonb_agg(m) FILTER (WHERE m.instance_id IS NOT NULL), '[]')
        INTO units, present FROM included_members(root) m;

        PERFORM 1 FROM grants WHERE scope_id = root AND included <> 'none' FOR KEY SHARE;

        DELETE FROM application_access a USING grants g
        WHERE g.scope_id = root AND a.grant_id = g.id AND NOT EXISTS (
            SELECT 1 FROM jsonb_to_recordset(units) AS u (application_id uuid, environment_id uuid)
            WHERE u.application_id = a.application_id AND u.environment_id IS NOT DISTINCT FROM a.environment_id
        );

        GET DIAGNOSTICS altered = ROW_COUNT;
        total := total + altered;

        DELETE FROM instance_access a USING grants g
        WHERE g.scope_id = root AND a.grant_id = g.id AND a.instance_id NOT IN (
            SELECT m.instance_id FROM jsonb_to_recordset(present) AS m (instance_id uuid)
        );

        GET DIAGNOSTICS altered = ROW_COUNT;
        total := total + altered;

        INSERT INTO application_access (grant_id, application_id, environment_id, workspace_id, state, request_id)
        SELECT g.id, u.application_id, u.environment_id, workspace, CASE WHEN ready THEN 'approved' ELSE 'waiting' END,
            CASE WHEN ready THEN NULL ELSE access_request(g.id) END
        FROM grants g CROSS JOIN jsonb_to_recordset(units) AS u (application_id uuid, environment_id uuid)
        CROSS JOIN LATERAL (SELECT trusted AND g.included = 'automatic' OR EXISTS (
            SELECT 1 FROM application_access a WHERE a.grant_id = g.id AND a.application_id = u.application_id
                AND a.environment_id IS NULL AND a.state = 'approved'
        )) AS known (ready)
        WHERE g.scope_id = root AND g.included <> 'none'
            AND (g.environment_id IS NULL OR u.environment_id IS NULL OR u.environment_id = g.environment_id)
        ON CONFLICT DO NOTHING;

        GET DIAGNOSTICS altered = ROW_COUNT;
        total := total + altered;

        INSERT INTO instance_access (grant_id, instance_id, workspace_id, state, request_id)
        SELECT g.id, m.instance_id, workspace, CASE WHEN ready THEN 'approved' ELSE 'waiting' END,
            CASE WHEN ready THEN NULL ELSE coalesce(open, access_request(g.id)) END
        FROM grants g
        CROSS JOIN jsonb_to_recordset(present) AS m (instance_id uuid, application_id uuid, environment_id uuid)
        CROSS JOIN LATERAL (
            SELECT trusted AND g.included = 'automatic' OR coalesce(bool_or(a.state = 'approved'), false),
                (array_agg(a.request_id) FILTER (WHERE a.state = 'waiting'))[1]
            FROM application_access a WHERE a.grant_id = g.id AND a.application_id = m.application_id
                AND (a.environment_id IS NULL OR a.environment_id = m.environment_id)
        ) AS known (ready, open)
        WHERE g.scope_id = root AND g.included <> 'none'
            AND (g.environment_id IS NULL OR m.environment_id = g.environment_id)
            AND NOT EXISTS (SELECT 1 FROM instance_access a WHERE a.grant_id = g.id AND a.instance_id = m.instance_id)
        ON CONFLICT DO NOTHING;

        GET DIAGNOSTICS altered = ROW_COUNT;

        IF total + altered > 0 THEN
            PERFORM announce_instance_access(workspace, root);
        END IF;
    END LOOP;
END
$$;

CREATE FUNCTION settle_arriving_instance() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    -- An instance that exists from now on opens nothing that somebody was kept from. Any other change could.
    created boolean := TG_OP = 'INSERT';
    homes uuid[];
    reaching uuid[];
    altered bigint;
    added bigint;
BEGIN
    -- Shared, so instances never wait for each other. A change to a group waits, and then sees this instance.
    PERFORM pg_advisory_xact_lock_shared(group_lock_key(NEW.workspace_id));

    IF NEW.removed_at IS NOT NULL THEN
        DELETE FROM instance_grants WHERE instance_id = NEW.id;
        DELETE FROM included_instances WHERE instance_id = NEW.id;
    END IF;

    IF groups_plain(NEW.workspace_id)
        AND NOT EXISTS (SELECT 1 FROM instance_access a WHERE a.instance_id = NEW.id) THEN
        RETURN NULL;
    END IF;

    SELECT lineage INTO homes FROM scopes WHERE id = NEW.application_id;

    -- The lock waits for a grant that is being deleted, and leaves it out afterwards.
    SELECT coalesce(array_agg(held.id), '{}') INTO reaching FROM (
        SELECT g.id FROM grants g
        WHERE g.workspace_id = NEW.workspace_id AND g.included <> 'none' AND NOT g.scope_id = ANY (homes)
            AND (g.environment_id IS NULL OR g.environment_id = NEW.environment_id) AND g.scope_id IN (
                WITH RECURSIVE above (id) AS (
                    SELECT m.group_id FROM group_matches m WHERE m.instance_id = NEW.id
                    UNION SELECT e.parent_id FROM above a JOIN group_edges e ON e.child_id = a.id
                )
                SELECT id FROM above
            )
        FOR KEY SHARE
    ) held;

    DELETE FROM instance_access WHERE instance_id = NEW.id AND NOT grant_id = ANY (reaching);

    GET DIAGNOSTICS altered = ROW_COUNT;

    INSERT INTO instance_access (grant_id, instance_id, workspace_id, state, request_id)
    SELECT g.id, NEW.id, NEW.workspace_id, given,
        CASE WHEN given <> 'approved' THEN coalesce(open, access_request(g.id)) END
    FROM grants g CROSS JOIN LATERAL (
        SELECT CASE
                WHEN bool_or(a.state = 'approved') OR created AND g.included = 'automatic' THEN 'approved'
                WHEN created AND bool_and(a.state = 'rejected') THEN 'rejected'
                ELSE 'waiting'
            END,
            (array_agg(a.request_id ORDER BY a.state DESC) FILTER (WHERE a.state = 'waiting' OR created))[1]
        FROM application_access a WHERE a.grant_id = g.id AND a.application_id = NEW.application_id
            AND (a.environment_id IS NULL OR a.environment_id = NEW.environment_id)
    ) AS known (given, open)
    WHERE g.id = ANY (reaching)
    ON CONFLICT DO NOTHING;

    GET DIAGNOSTICS added = ROW_COUNT;

    IF altered + added > 0 THEN
        PERFORM announce_instance_access(NEW.workspace_id, NULL);
    END IF;

    RETURN NULL;
END
$$;

-- A move changes what the groups above both homes contain. The server has already refused one that would widen access
-- without the right to grant it.
CREATE FUNCTION settle_moving_scope() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    homes uuid[] := ARRAY[NEW.parent_id];
BEGIN
    PERFORM lock_groups(NEW.workspace_id);

    IF TG_OP = 'UPDATE' THEN
        homes := homes || OLD.parent_id;
    END IF;

    IF NOT groups_plain(NEW.workspace_id) THEN
        PERFORM settle_group_access(NEW.workspace_id, homes, true);
    END IF;

    RETURN NULL;
END
$$;

CREATE FUNCTION spread_instance_authority() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE instance_grants SET authority = NEW.permissions WHERE role_id = NEW.id;

    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER instances_joined AFTER INSERT ON instances
    FOR EACH ROW EXECUTE FUNCTION settle_arriving_instance();

CREATE TRIGGER instances_altered AFTER UPDATE ON instances
    FOR EACH ROW WHEN (
        (OLD.labels, OLD.provider, OLD.removed_at, OLD.application_id, OLD.environment_id)
            IS DISTINCT FROM (NEW.labels, NEW.provider, NEW.removed_at, NEW.application_id, NEW.environment_id)
    )
    EXECUTE FUNCTION settle_arriving_instance();

CREATE TRIGGER scopes_joined AFTER INSERT ON scopes
    FOR EACH ROW WHEN (NEW.kind = 'application') EXECUTE FUNCTION settle_moving_scope();

CREATE TRIGGER scopes_moved AFTER UPDATE OF parent_id ON scopes
    FOR EACH ROW WHEN (OLD.parent_id IS DISTINCT FROM NEW.parent_id) EXECUTE FUNCTION settle_moving_scope();

CREATE TRIGGER instance_grants_authority BEFORE INSERT OR UPDATE ON instance_grants
    FOR EACH ROW EXECUTE FUNCTION derive_authority();

CREATE TRIGGER roles_instance_authority AFTER UPDATE OF permissions ON roles
    FOR EACH ROW EXECUTE FUNCTION spread_instance_authority();

-- +goose Down

-- What was only included loses its access here, because the older server knows only homes.
DROP TRIGGER roles_instance_authority ON roles;
DROP TRIGGER scopes_joined ON scopes;
DROP TRIGGER scopes_moved ON scopes;
DROP TRIGGER instances_joined ON instances;
DROP TRIGGER instances_altered ON instances;

DROP TABLE bulk_results, bulk_operations;
DROP VIEW group_matches, group_edges, instance_authority;
DROP TABLE application_access, instance_access, instance_grants, included_instances, scope_inclusions, group_rules;

DROP FUNCTION settle_arriving_instance, settle_moving_scope, spread_instance_authority, settle_group_access,
    included_members, groups_plain, announce_instance_access, access_request, lock_groups, group_lock_key;

DROP INDEX grants_scope;

ALTER TABLE grants DROP COLUMN included;
ALTER TABLE instances DROP COLUMN labels;

-- A role that allows nothing else keeps the name, which the older server ignores.
UPDATE roles SET permissions = array_remove(permissions, 'group.manage')
WHERE 'group.manage' = ANY (permissions) AND cardinality(permissions) > 1;
