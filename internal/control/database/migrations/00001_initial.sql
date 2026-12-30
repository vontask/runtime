-- +goose Up

-- Identity

CREATE TABLE users (
    id uuid PRIMARY KEY,
    email text NOT NULL UNIQUE CHECK (email = lower(email)),
    name text NOT NULL,
    password_hash text NOT NULL,
    administrator boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_expiry ON sessions (expires_at);

CREATE TABLE sign_in_failures (
    key bytea PRIMARY KEY,
    failures integer NOT NULL,
    window_start timestamptz NOT NULL
);

-- Workspaces and scopes

CREATE TABLE workspaces (
    id uuid PRIMARY KEY,
    slug text NOT NULL UNIQUE,
    name text NOT NULL,
    root_scope_id uuid NOT NULL,
    -- Publication locks this row, so revision numbers have no gaps and no duplicates.
    revision bigint NOT NULL DEFAULT 0 CHECK (revision >= 0),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE scopes (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    parent_id uuid,
    kind text NOT NULL CHECK (kind IN ('root', 'group', 'application')),
    slug text NOT NULL,
    name text NOT NULL,
    -- Every ancestor from the root, ending with the scope itself.
    lineage uuid[] NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    nests boolean GENERATED ALWAYS AS (kind <> 'application') STORED,
    parent_nests boolean GENERATED ALWAYS AS (true) STORED,
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, id, nests),
    UNIQUE (workspace_id, id, kind),
    UNIQUE (parent_id, slug),
    FOREIGN KEY (workspace_id, parent_id, parent_nests) REFERENCES scopes (workspace_id, id, nests),
    CHECK ((kind = 'root') = (parent_id IS NULL)),
    CHECK ((kind = 'root') = (slug = '')),
    CHECK (lineage[cardinality(lineage)] = id),
    CHECK (parent_id IS NULL OR lineage[cardinality(lineage) - 1] = parent_id)
);

CREATE UNIQUE INDEX scopes_root ON scopes (workspace_id) WHERE kind = 'root';
CREATE INDEX scopes_lineage ON scopes USING gin (lineage);

ALTER TABLE workspaces ADD FOREIGN KEY (id, root_scope_id) REFERENCES scopes (workspace_id, id)
    DEFERRABLE INITIALLY DEFERRED;

-- +goose StatementBegin
CREATE FUNCTION scope_path(lineage uuid[]) RETURNS text LANGUAGE sql STABLE AS $$
    SELECT coalesce(string_agg(s.slug, '/' ORDER BY step.position), '')
    FROM unnest(lineage) WITH ORDINALITY AS step (id, position)
    JOIN scopes s ON s.id = step.id
    WHERE s.kind <> 'root'
$$;
-- +goose StatementEnd

CREATE TABLE environments (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    slug text NOT NULL,
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    archived_at timestamptz,
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, slug)
);

-- Access

CREATE TABLE members (
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);

CREATE INDEX members_user ON members (user_id);

CREATE TABLE tokens (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text NOT NULL,
    -- Separation of duties treats a token and its owner as one person.
    owner_id uuid NOT NULL REFERENCES users,
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz,
    UNIQUE (workspace_id, id)
);

CREATE TABLE grants (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    user_id uuid,
    token_id uuid,
    role text NOT NULL CHECK (role IN ('viewer', 'developer', 'operator', 'admin', 'auditor')),
    scope_id uuid NOT NULL,
    environment_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    subject_id uuid GENERATED ALWAYS AS (coalesce(user_id, token_id)) STORED,
    CHECK (num_nonnulls(user_id, token_id) = 1),
    CONSTRAINT grants_unique
        UNIQUE NULLS NOT DISTINCT (workspace_id, subject_id, role, scope_id, environment_id),
    FOREIGN KEY (workspace_id, user_id) REFERENCES members (workspace_id, user_id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, token_id) REFERENCES tokens (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE INDEX grants_subject ON grants (subject_id, workspace_id);

-- Content and secrets

-- Holds both authored files and files produced by applying patches.
CREATE TABLE blobs (
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    content bytea NOT NULL CHECK (octet_length(content) <= 8388608),
    size bigint GENERATED ALWAYS AS (octet_length(content)) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, digest)
);

CREATE TABLE secrets (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    environment_id uuid,
    name text NOT NULL,
    latest_version integer NOT NULL DEFAULT 0 CHECK (latest_version >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE NULLS NOT DISTINCT (scope_id, environment_id, name),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE TABLE secret_versions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    secret_id uuid NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    ciphertext bytea NOT NULL,
    nonce bytea NOT NULL,
    wrapped_key bytea NOT NULL,
    key_nonce bytea NOT NULL,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, secret_id, version),
    FOREIGN KEY (workspace_id, secret_id) REFERENCES secrets (workspace_id, id) ON DELETE CASCADE
);

-- Configuration

CREATE TABLE drafts (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    title text NOT NULL,
    -- A submitted draft belongs to a proposal and cannot be edited.
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'submitted', 'published', 'discarded')),
    base_revision bigint NOT NULL CHECK (base_revision >= 0),
    revision bigint,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    CHECK ((state = 'published') = (revision IS NOT NULL))
);

CREATE TABLE revisions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    number bigint NOT NULL CHECK (number > 0),
    message text NOT NULL,
    draft_id uuid,
    origin text NOT NULL CHECK (origin IN ('user', 'loop', 'git', 'system')),
    change_count integer NOT NULL,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, number),
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id)
);

-- Everyone who added, edited, or removed a change, including a change that was later replaced.
CREATE TABLE draft_contributors (
    workspace_id uuid NOT NULL,
    draft_id uuid NOT NULL,
    kind text NOT NULL,
    principal_id uuid NOT NULL,
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (draft_id, kind, principal_id),
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id) ON DELETE CASCADE
);

ALTER TABLE drafts ADD FOREIGN KEY (workspace_id, revision) REFERENCES revisions (workspace_id, number)
    DEFERRABLE INITIALLY DEFERRED;

-- One row for each conflict key. Files, patches, and exclusions share the content family, so a path at one scope and
-- environment can hold only one of them and replacing one kind with another conflicts with a concurrent edit.
CREATE TABLE entries (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    scope_id uuid NOT NULL,
    environment_id uuid,
    family text NOT NULL CHECK (family IN ('content', 'variable', 'workload')),
    path text NOT NULL,
    -- The latest revision that wrote this entry.
    revision bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id, family),
    UNIQUE NULLS NOT DISTINCT (scope_id, environment_id, family, path),
    CHECK (family <> 'workload' OR path = 'workload'),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, revision) REFERENCES revisions (workspace_id, number)
);

CREATE INDEX entries_workspace ON entries (workspace_id, scope_id);

-- Patches and workloads use json because jsonb would reorder keys and normalise numbers.
CREATE TABLE entry_versions (
    workspace_id uuid NOT NULL,
    entry_id uuid NOT NULL,
    revision bigint NOT NULL,
    kind text NOT NULL CHECK (kind IN ('file', 'patch', 'exclusion', 'variable', 'workload')),
    family text GENERATED ALWAYS AS (
        CASE WHEN kind IN ('file', 'patch', 'exclusion') THEN 'content' ELSE kind END
    ) STORED,
    deleted boolean NOT NULL DEFAULT false,
    mandatory boolean NOT NULL DEFAULT false,
    include uuid[] NOT NULL DEFAULT '{}',
    exclude uuid[] NOT NULL DEFAULT '{}',
    digest text,
    executable boolean NOT NULL DEFAULT false,
    template boolean NOT NULL DEFAULT false,
    patch json,
    literal text,
    secret_id uuid,
    secret_version integer,
    workload json,
    PRIMARY KEY (entry_id, revision),
    CHECK (cardinality(include) = 0 OR cardinality(exclude) = 0),
    CHECK ((digest IS NOT NULL) = (kind = 'file' AND NOT deleted)),
    CHECK ((patch IS NOT NULL) = (kind = 'patch' AND NOT deleted)),
    CHECK ((workload IS NOT NULL) = (kind = 'workload' AND NOT deleted)),
    CHECK (num_nonnulls(literal, secret_id) = CASE WHEN kind = 'variable' AND NOT deleted THEN 1 ELSE 0 END),
    CHECK (secret_version IS NULL OR secret_id IS NOT NULL),
    FOREIGN KEY (workspace_id, entry_id, family) REFERENCES entries (workspace_id, id, family) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, revision) REFERENCES revisions (workspace_id, number),
    FOREIGN KEY (workspace_id, digest) REFERENCES blobs (workspace_id, digest),
    FOREIGN KEY (workspace_id, secret_id) REFERENCES secrets (workspace_id, id),
    FOREIGN KEY (workspace_id, secret_id, secret_version)
        REFERENCES secret_versions (workspace_id, secret_id, version)
);

CREATE INDEX entry_versions_revision ON entry_versions (workspace_id, revision);

CREATE TABLE draft_changes (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    draft_id uuid NOT NULL,
    scope_id uuid NOT NULL,
    environment_id uuid,
    kind text NOT NULL CHECK (kind IN ('file', 'patch', 'exclusion', 'variable', 'workload')),
    family text GENERATED ALWAYS AS (
        CASE WHEN kind IN ('file', 'patch', 'exclusion') THEN 'content' ELSE kind END
    ) STORED,
    path text NOT NULL,
    deleted boolean NOT NULL DEFAULT false,
    mandatory boolean NOT NULL DEFAULT false,
    include uuid[] NOT NULL DEFAULT '{}',
    exclude uuid[] NOT NULL DEFAULT '{}',
    digest text,
    executable boolean NOT NULL DEFAULT false,
    template boolean NOT NULL DEFAULT false,
    patch json,
    literal text,
    secret_id uuid,
    secret_version integer,
    workload json,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (draft_id, scope_id, environment_id, family, path),
    CHECK (kind <> 'workload' OR path = 'workload'),
    CHECK (cardinality(include) = 0 OR cardinality(exclude) = 0),
    CHECK ((digest IS NOT NULL) = (kind = 'file' AND NOT deleted)),
    CHECK ((patch IS NOT NULL) = (kind = 'patch' AND NOT deleted)),
    CHECK ((workload IS NOT NULL) = (kind = 'workload' AND NOT deleted)),
    CHECK (num_nonnulls(literal, secret_id) = CASE WHEN kind = 'variable' AND NOT deleted THEN 1 ELSE 0 END),
    CHECK (secret_version IS NULL OR secret_id IS NOT NULL),
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, digest) REFERENCES blobs (workspace_id, digest),
    FOREIGN KEY (workspace_id, secret_id) REFERENCES secrets (workspace_id, id),
    FOREIGN KEY (workspace_id, secret_id, secret_version)
        REFERENCES secret_versions (workspace_id, secret_id, version)
);

-- Releases

CREATE TABLE releases (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    application_id uuid NOT NULL,
    application_kind text GENERATED ALWAYS AS ('application') STORED,
    environment_id uuid NOT NULL,
    revision bigint NOT NULL,
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    -- The canonical bytes the digest was computed from.
    manifest bytea NOT NULL,
    file_count integer NOT NULL,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, application_id, environment_id, id),
    FOREIGN KEY (workspace_id, application_id, application_kind) REFERENCES scopes (workspace_id, id, kind),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, revision) REFERENCES revisions (workspace_id, number)
);

CREATE TABLE release_files (
    workspace_id uuid NOT NULL,
    release_id uuid NOT NULL,
    path text NOT NULL,
    digest text NOT NULL,
    PRIMARY KEY (release_id, path),
    FOREIGN KEY (workspace_id, release_id) REFERENCES releases (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, digest) REFERENCES blobs (workspace_id, digest)
);

CREATE INDEX release_files_digest ON release_files (workspace_id, digest);

CREATE TABLE release_secrets (
    workspace_id uuid NOT NULL,
    release_id uuid NOT NULL,
    variable text NOT NULL,
    secret_id uuid NOT NULL,
    version integer NOT NULL,
    PRIMARY KEY (release_id, variable),
    FOREIGN KEY (workspace_id, release_id) REFERENCES releases (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, secret_id, version) REFERENCES secret_versions (workspace_id, secret_id, version)
);

-- Fleet

CREATE TABLE agents (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text NOT NULL,
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    cordoned boolean NOT NULL DEFAULT false,
    build text,
    platform text,
    protocol integer,
    labels jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(labels) = 'object'),
    memory_bytes bigint NOT NULL DEFAULT 0 CHECK (memory_bytes >= 0),
    cpu_millis bigint NOT NULL DEFAULT 0 CHECK (cpu_millis >= 0),
    report_sequence bigint NOT NULL DEFAULT 0,
    reported_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    UNIQUE (workspace_id, id)
);

-- Instances of an unavailable provider are unknown, never stopped.
CREATE TABLE agent_providers (
    workspace_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    name text NOT NULL,
    available boolean NOT NULL,
    message text,
    capabilities text[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (agent_id, name),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id) ON DELETE CASCADE
);

CREATE TABLE enrolments (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text,
    digest bytea NOT NULL UNIQUE CHECK (octet_length(digest) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    used_at timestamptz,
    agent_id uuid,
    CHECK ((used_at IS NULL) = (agent_id IS NULL)),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id)
);

CREATE INDEX enrolments_workspace ON enrolments (workspace_id, id);

CREATE TABLE targets (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    application_id uuid NOT NULL,
    application_kind text GENERATED ALWAYS AS ('application') STORED,
    environment_id uuid NOT NULL,
    replicas integer NOT NULL CHECK (replicas >= 0),
    provider text NOT NULL,
    labels jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(labels) = 'object'),
    max_unavailable integer NOT NULL DEFAULT 1 CHECK (max_unavailable > 0),
    active_release_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, application_id, environment_id),
    FOREIGN KEY (workspace_id, application_id, application_kind) REFERENCES scopes (workspace_id, id, kind),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, application_id, environment_id, active_release_id)
        REFERENCES releases (workspace_id, application_id, environment_id, id)
);

CREATE TABLE deployments (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    release_id uuid NOT NULL,
    previous_release_id uuid,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'cancelled')),
    cancelling boolean NOT NULL DEFAULT false,
    message text,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'cancelled'))),
    FOREIGN KEY (workspace_id, application_id, environment_id)
        REFERENCES targets (workspace_id, application_id, environment_id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, application_id, environment_id, release_id)
        REFERENCES releases (workspace_id, application_id, environment_id, id),
    FOREIGN KEY (workspace_id, application_id, environment_id, previous_release_id)
        REFERENCES releases (workspace_id, application_id, environment_id, id)
);

CREATE UNIQUE INDEX deployments_active ON deployments (application_id, environment_id)
    WHERE state IN ('pending', 'running');

-- Desired state and placement. Observed state is a separate record so neither side can overwrite the other.
CREATE TABLE instances (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    ordinal integer NOT NULL CHECK (ordinal >= 0),
    name text NOT NULL,
    provider text NOT NULL,
    agent_id uuid,
    desired_running boolean NOT NULL DEFAULT true,
    desired_release_id uuid,
    -- Set when the instance should be removed. The row remains until its remove operation succeeds.
    desired_removed boolean NOT NULL DEFAULT false,
    reserved_memory_bytes bigint NOT NULL DEFAULT 0 CHECK (reserved_memory_bytes >= 0),
    reserved_cpu_millis bigint NOT NULL DEFAULT 0 CHECK (reserved_cpu_millis >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    removed_at timestamptz,
    UNIQUE (workspace_id, id),
    FOREIGN KEY (workspace_id, application_id, environment_id)
        REFERENCES targets (workspace_id, application_id, environment_id),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id),
    FOREIGN KEY (workspace_id, application_id, environment_id, desired_release_id)
        REFERENCES releases (workspace_id, application_id, environment_id, id)
);

CREATE UNIQUE INDEX instances_ordinal ON instances (application_id, environment_id, ordinal)
    WHERE removed_at IS NULL;
CREATE INDEX instances_agent ON instances (agent_id) WHERE removed_at IS NULL;

CREATE TABLE instance_observations (
    instance_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    state text NOT NULL CHECK (state IN ('starting', 'running', 'stopped', 'failed', 'damaged', 'managed')),
    ready boolean NOT NULL,
    release_id uuid,
    message text,
    started_at timestamptz,
    ports jsonb NOT NULL DEFAULT '[]',
    drifted text[] NOT NULL DEFAULT '{}',
    reported_at timestamptz NOT NULL,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id)
);

CREATE TABLE operations (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    deployment_id uuid,
    release_id uuid,
    kind text NOT NULL CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'remove')),
    state text NOT NULL DEFAULT 'queued'
        CHECK (state IN ('queued', 'leased', 'succeeded', 'failed', 'cancelled')),
    -- Whether the application should be running when the operation finishes.
    running boolean NOT NULL,
    attempt integer NOT NULL DEFAULT 0 CHECK (attempt >= 0 AND attempt <= max_attempts),
    max_attempts integer NOT NULL DEFAULT 5 CHECK (max_attempts > 0),
    lease_expires_at timestamptz,
    cancelling boolean NOT NULL DEFAULT false,
    code text,
    message text,
    rolled_back boolean NOT NULL DEFAULT false,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    CHECK ((state = 'leased') = (lease_expires_at IS NOT NULL)),
    CHECK (state <> 'leased' OR attempt > 0),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'cancelled'))),
    CHECK (kind <> 'deploy' OR release_id IS NOT NULL),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id),
    FOREIGN KEY (workspace_id, deployment_id) REFERENCES deployments (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, release_id) REFERENCES releases (workspace_id, id)
);

CREATE UNIQUE INDEX operations_leased ON operations (instance_id) WHERE state = 'leased';
CREATE INDEX operations_queued ON operations (agent_id, id) WHERE state = 'queued';
CREATE INDEX operations_expiry ON operations (lease_expires_at) WHERE state = 'leased';
CREATE INDEX operations_instance ON operations (instance_id, id);
CREATE INDEX operations_workspace ON operations (workspace_id, id);
CREATE INDEX operations_deployment ON operations (deployment_id) WHERE deployment_id IS NOT NULL;

CREATE TABLE operation_attempts (
    workspace_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    attempt integer NOT NULL CHECK (attempt > 0),
    agent_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'leased'
        CHECK (state IN ('leased', 'expired', 'succeeded', 'failed', 'cancelled')),
    code text,
    message text,
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    PRIMARY KEY (operation_id, attempt),
    CHECK ((state = 'leased') = (finished_at IS NULL)),
    FOREIGN KEY (workspace_id, operation_id) REFERENCES operations (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id)
);

-- The primary key makes redelivered events harmless.
CREATE TABLE operation_events (
    workspace_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    attempt integer NOT NULL,
    sequence integer NOT NULL,
    stage text NOT NULL,
    message text NOT NULL,
    at timestamptz NOT NULL,
    PRIMARY KEY (operation_id, attempt, sequence),
    FOREIGN KEY (operation_id, attempt) REFERENCES operation_attempts (operation_id, attempt) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, operation_id) REFERENCES operations (workspace_id, id) ON DELETE CASCADE
);

CREATE TABLE deployment_steps (
    workspace_id uuid NOT NULL,
    deployment_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    operation_id uuid,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'running', 'succeeded', 'failed', 'cancelled')),
    message text,
    PRIMARY KEY (deployment_id, instance_id),
    FOREIGN KEY (workspace_id, deployment_id) REFERENCES deployments (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, operation_id) REFERENCES operations (workspace_id, id) ON DELETE CASCADE
);

-- History and delivery

CREATE TABLE idempotency_keys (
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    principal_id uuid NOT NULL,
    action text NOT NULL,
    key text NOT NULL,
    digest bytea NOT NULL,
    resource_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, principal_id, action, key)
);

CREATE INDEX idempotency_keys_age ON idempotency_keys (created_at);

-- Records outlive what they describe, so nothing here is a foreign key and the lineage is copied. Sealing will write
-- its sequence and hash to a separate table because these rows never change. The transaction gives it a safe commit
-- order.
CREATE TABLE audits (
    id uuid PRIMARY KEY,
    transaction xid8 NOT NULL DEFAULT pg_current_xact_id(),
    -- Null for installation-level actions such as setup and sign-in.
    workspace_id uuid,
    at timestamptz NOT NULL DEFAULT now(),
    actor_kind text NOT NULL
        CHECK (actor_kind IN ('user', 'token', 'agent', 'integration', 'system', 'unknown')),
    actor_id uuid,
    actor_name text NOT NULL,
    -- The user a token acts for.
    owner_id uuid,
    owner_name text,
    -- The agent that found a change whose actor is unknown.
    reporter_id uuid,
    action text NOT NULL,
    outcome text NOT NULL CHECK (outcome IN ('succeeded', 'failed', 'denied')),
    code text,
    occurrences integer NOT NULL DEFAULT 1 CHECK (occurrences > 0),
    repeats_id uuid,
    resource_kind text NOT NULL,
    resource_id uuid,
    scope_id uuid,
    lineage uuid[],
    environment_id uuid,
    revision bigint,
    release_id uuid,
    operation_id uuid,
    policies jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(policies) = 'array'),
    request_id text,
    details jsonb NOT NULL DEFAULT '{}',
    CHECK (workspace_id IS NULL OR (scope_id IS NOT NULL AND lineage IS NOT NULL)),
    CHECK (actor_kind <> 'unknown' OR actor_id IS NULL),
    CHECK ((actor_kind = 'token') = (owner_id IS NOT NULL))
);

CREATE INDEX audits_workspace ON audits (workspace_id, id);
CREATE INDEX audits_resource ON audits (workspace_id, resource_id, id) WHERE resource_id IS NOT NULL;

-- The only exception is a retention pruner that names the workspace in the transaction-local setting
-- runtime.audit_prune. It may delete that workspace's rows. Updates and truncation have no exception.
-- +goose StatementBegin
CREATE FUNCTION protect_audits() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.workspace_id::text = current_setting('runtime.audit_prune', true) THEN
            RETURN OLD;
        END IF;
    END IF;

    RAISE EXCEPTION 'audit records cannot be changed' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audits_rows BEFORE UPDATE OR DELETE ON audits FOR EACH ROW EXECUTE FUNCTION protect_audits();
CREATE TRIGGER audits_table BEFORE TRUNCATE ON audits FOR EACH STATEMENT EXECUTE FUNCTION protect_audits();

-- Counts repeats of a refused attempt while its window is open. The first attempt is already in audits.
CREATE TABLE audit_repeats (
    key bytea PRIMARY KEY,
    source bytea NOT NULL,
    audit_id uuid NOT NULL,
    occurrences integer NOT NULL DEFAULT 0,
    window_start timestamptz NOT NULL DEFAULT now(),
    last_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX audit_repeats_source ON audit_repeats (source);
CREATE INDEX audit_repeats_window ON audit_repeats (window_start);

-- Identity values are allocated before commit, so ordering by id alone could skip an event that commits late. Readers
-- order by transaction and stop at the oldest one still running.
CREATE TABLE events (
    transaction xid8 NOT NULL DEFAULT pg_current_xact_id(),
    id bigint GENERATED ALWAYS AS IDENTITY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    type text NOT NULL,
    resource_id uuid,
    scope_id uuid,
    environment_id uuid,
    at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, transaction, id),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE INDEX events_age ON events (at);

-- The newest pruned transaction. A reader positioned at or before it may have missed events.
CREATE TABLE event_horizon (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    transaction xid8 NOT NULL
);

INSERT INTO event_horizon (transaction) VALUES ('0');

-- +goose Down

DROP TABLE event_horizon, events, audit_repeats, audits, idempotency_keys, deployment_steps,
    operation_events, operation_attempts,
    operations, instance_observations, instances, deployments, targets, enrolments, agent_providers, agents,
    release_secrets, release_files, releases, draft_changes, draft_contributors, entry_versions, entries, revisions,
    drafts, secret_versions, secrets, blobs, grants, tokens, members, environments, scopes, workspaces,
    sign_in_failures,
    sessions, users CASCADE;
DROP FUNCTION scope_path, protect_audits;
