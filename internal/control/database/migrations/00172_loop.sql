-- +goose Up

-- The row of an application and environment schedules its reconciliation. A server that works on it holds a claim, so
-- others leave it alone, and a claim that outlives its server ends by itself.
CREATE TABLE loop_targets (
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    -- Null when nothing waits for a time. A new revision, policy, or proposal decision also makes the target due.
    due_at timestamptz,
    claim_id uuid,
    claimed_until timestamptz,
    -- Increases with every observation and decision, so that one which arrives during reconciliation is not missed.
    touched bigint NOT NULL DEFAULT 1,
    -- The configuration and policies that the latest reconciliation used.
    revision bigint NOT NULL DEFAULT 0,
    policies bigint NOT NULL DEFAULT 0,
    -- Consecutive reconciliations that failed for a reason unrelated to the changes.
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    suspended_at timestamptz,
    suspension_code text CHECK (suspension_code IN ('loss', 'unmarked')),
    suspension_missing integer,
    suspension_managed integer,
    suspension_instance_id uuid,
    suspension_message text,
    PRIMARY KEY (application_id, environment_id),
    CHECK ((claim_id IS NULL) = (claimed_until IS NULL)),
    CHECK (num_nonnulls(suspended_at, suspension_code, suspension_missing, suspension_managed, suspension_instance_id,
        suspension_message) IN (0, 6)),
    FOREIGN KEY (workspace_id, application_id) REFERENCES scopes (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX loop_targets_workspace ON loop_targets (workspace_id);
CREATE INDEX loop_targets_due ON loop_targets (due_at) WHERE due_at IS NOT NULL;

-- What an instance last reported, and the last state of its files that counts as healthy.
CREATE TABLE loop_instances (
    instance_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    placement bigint NOT NULL,
    release_id uuid NOT NULL,
    policy_version bigint NOT NULL,
    managed integer NOT NULL CHECK (managed >= 0),
    missing integer NOT NULL CHECK (missing >= 0),
    unmarked boolean NOT NULL,
    diagnostics jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(diagnostics) = 'array'),
    observed_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    -- How many managed files were present. A damaged state never replaces it.
    healthy integer,
    -- When files began to disappear since then. Losses add up from here.
    losing_since timestamptz,
    -- A person released the target for good although the directory carries no marker.
    exempt boolean NOT NULL DEFAULT false,
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX loop_instances_workspace ON loop_instances (workspace_id);

-- One path of one instance with one content.
CREATE TABLE loop_changes (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    placement bigint NOT NULL,
    release_id uuid NOT NULL,
    path text NOT NULL,
    form text NOT NULL CHECK (form IN ('patch', 'content', 'asset', 'missing', 'withheld')),
    -- Empty for a missing file.
    digest text NOT NULL,
    baseline text NOT NULL,
    size bigint NOT NULL,
    executable boolean NOT NULL,
    template boolean NOT NULL,
    -- Identifies what the change does, whatever the values on its instance are.
    payload text NOT NULL,
    patch json,
    content bytea CHECK (octet_length(content) <= 262144),
    withheld jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(withheld) = 'array'),
    -- Credentials that stayed on the machine, by place and without their values.
    findings jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(findings) = 'array'),
    first_at timestamptz NOT NULL,
    latest_at timestamptz NOT NULL,
    count integer NOT NULL CHECK (count > 0),
    received_at timestamptz NOT NULL,
    origin_kind text NOT NULL CHECK (origin_kind IN ('session', 'unknown')),
    session_id uuid,
    actor_kind text NOT NULL,
    actor_id uuid,
    actor_name text NOT NULL,
    policy_id uuid,
    policy_version integer,
    mode text NOT NULL,
    drift text NOT NULL,
    -- What the agent did to the file, and when it will act on a tolerated one.
    action text CHECK (action IN ('tolerate', 'restore', 'escalate')),
    due_at timestamptz,
    -- False once the path has newer content or agrees with its release again.
    current boolean NOT NULL DEFAULT true,
    -- The change of the same file that this one replaced, unless the file agreed with its release in between. The row may
    -- be gone.
    ancestor_id uuid,
    state text NOT NULL CHECK (state IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'published', 'restored',
        'rejected', 'kept', 'withheld', 'suppressed', 'superseded')),
    reason text,
    message text,
    violations jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(violations) = 'array'),
    conflicts text[] NOT NULL DEFAULT '{}',
    -- The digest of the source that the change led to.
    result text,
    draft_id uuid,
    proposal_id uuid,
    revision bigint,
    -- Set when Loop created the revision, and not when it already contained the change.
    published_at timestamptz,
    -- What the agent must do with exactly this content, whatever policy says.
    ruling text CHECK (ruling IN ('tolerate', 'restore')),
    decided_kind text,
    decided_id uuid,
    decided_name text,
    decided_at timestamptz,
    -- When the content was removed.
    purged_at timestamptz,
    updated_at timestamptz NOT NULL,
    CHECK ((patch IS NOT NULL) = (form = 'patch' AND purged_at IS NULL)),
    CHECK ((content IS NOT NULL) = (form = 'content' AND purged_at IS NULL)),
    CHECK ((digest = '') = (form = 'missing')),
    CHECK (num_nonnulls(decided_kind, decided_name, decided_at) IN (0, 3)),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (application_id, environment_id) REFERENCES loop_targets (application_id, environment_id)
        ON DELETE CASCADE
);

CREATE UNIQUE INDEX loop_changes_current ON loop_changes (instance_id, path) WHERE current;
CREATE INDEX loop_changes_workspace ON loop_changes (workspace_id, id DESC);
CREATE INDEX loop_changes_target ON loop_changes (application_id, environment_id, path);
CREATE INDEX loop_changes_draft ON loop_changes (draft_id) WHERE draft_id IS NOT NULL;
CREATE INDEX loop_changes_retained ON loop_changes (updated_at)
    WHERE state NOT IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'withheld', 'suppressed');

-- Every transition, once for each content and reason.
CREATE TABLE loop_events (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    change_id uuid REFERENCES loop_changes ON DELETE CASCADE,
    state text NOT NULL,
    reason text,
    message text,
    actor_kind text NOT NULL,
    actor_id uuid,
    actor_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (application_id, environment_id) REFERENCES loop_targets (application_id, environment_id)
        ON DELETE CASCADE
);

CREATE INDEX loop_events_workspace ON loop_events (workspace_id, id DESC);
CREATE INDEX loop_events_change ON loop_events (change_id, id) WHERE change_id IS NOT NULL;

-- What somebody should look at. A row lasts as long as its condition, so that attention is raised once for each and only
-- for one that persists.
CREATE TABLE loop_conditions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    application_id uuid NOT NULL,
    environment_id uuid NOT NULL,
    code text NOT NULL,
    -- Empty when it concerns the whole target.
    path text NOT NULL,
    resource_id uuid NOT NULL,
    since timestamptz NOT NULL DEFAULT now(),
    raised_at timestamptz,
    UNIQUE (application_id, environment_id, code, path),
    FOREIGN KEY (application_id, environment_id) REFERENCES loop_targets (application_id, environment_id)
        ON DELETE CASCADE
);

-- A draft that holds live changes says where they came from. One that Loop wrote itself also names its target.
ALTER TABLE drafts ADD COLUMN provenance jsonb CHECK (jsonb_typeof(provenance) = 'object');
ALTER TABLE drafts ADD COLUMN loop_application_id uuid;
ALTER TABLE drafts ADD COLUMN loop_environment_id uuid;
ALTER TABLE drafts ADD CONSTRAINT drafts_loop
    CHECK (num_nonnulls(loop_application_id, loop_environment_id) IN (0, 2));

-- Loop prepares at most one draft and has at most one under review for each target, however many servers there are.
CREATE UNIQUE INDEX drafts_loop_target ON drafts (loop_application_id, loop_environment_id, state)
    WHERE loop_application_id IS NOT NULL AND state IN ('open', 'submitted');

-- +goose Down

DROP INDEX drafts_loop_target;
ALTER TABLE drafts DROP CONSTRAINT drafts_loop;
ALTER TABLE drafts DROP COLUMN loop_environment_id, DROP COLUMN loop_application_id, DROP COLUMN provenance;
DROP TABLE loop_conditions, loop_events, loop_changes, loop_instances, loop_targets;
