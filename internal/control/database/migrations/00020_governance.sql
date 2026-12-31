-- +goose Up

-- The current content is the version that the policy names. Path is empty when the policy covers every path.
CREATE TABLE policies (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('publication', 'deployment', 'administration')),
    scope_id uuid NOT NULL,
    environment_id uuid,
    path text NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    UNIQUE (workspace_id, id),
    CHECK (path = '' OR kind = 'publication'),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id)
);

CREATE UNIQUE INDEX policies_place ON policies (workspace_id, kind, scope_id, environment_id, path)
    NULLS NOT DISTINCT WHERE deleted_at IS NULL;

CREATE TABLE policy_versions (
    policy_id uuid NOT NULL REFERENCES policies ON DELETE CASCADE,
    version integer NOT NULL CHECK (version > 0),
    mandatory boolean NOT NULL,
    approvals integer NOT NULL CHECK (approvals BETWEEN 0 AND 20),
    reviewers uuid[] NOT NULL DEFAULT '{}',
    separate_authors boolean NOT NULL,
    separate_publisher boolean NOT NULL,
    -- The last version of a deleted policy repeats the content it ended with.
    deleted boolean NOT NULL DEFAULT false,
    author_kind text NOT NULL,
    author_id uuid,
    author_name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (policy_id, version)
);

ALTER TABLE policies ADD CONSTRAINT policies_current FOREIGN KEY (id, version)
    REFERENCES policy_versions (policy_id, version) DEFERRABLE INITIALLY DEFERRED;

CREATE TABLE proposals (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('publication', 'administration')),
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'published', 'rejected', 'cancelled')),
    reason text NOT NULL,
    tickets text[] NOT NULL DEFAULT '{}',
    draft_id uuid,
    -- An administrative change as it was requested. Its place decides who may read the proposal.
    change jsonb,
    scope_id uuid,
    environment_id uuid,
    submitter_kind text NOT NULL,
    submitter_id uuid NOT NULL,
    submitter_name text NOT NULL,
    -- The user behind the submitter, who is the submitter unless that is a token.
    submitter_person uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    UNIQUE (workspace_id, id),
    CHECK ((kind = 'publication') = (draft_id IS NOT NULL)),
    CHECK ((kind = 'administration') = (change IS NOT NULL)),
    CHECK ((kind = 'administration') = (scope_id IS NOT NULL)),
    CHECK ((state = 'open') = (closed_at IS NULL)),
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id)
);

CREATE INDEX proposals_workspace ON proposals (workspace_id, id DESC);
CREATE UNIQUE INDEX proposals_draft ON proposals (draft_id) WHERE state = 'open';

-- Everything anyone decided about a proposal or a deployment. Whether an approval still counts is always calculated.
CREATE TABLE decisions (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    proposal_id uuid REFERENCES proposals ON DELETE CASCADE,
    deployment_id uuid REFERENCES deployments ON DELETE CASCADE,
    action text NOT NULL CHECK (
        action IN ('submitted', 'approved', 'rejected', 'commented', 'cancelled', 'published', 'overridden')
    ),
    actor_kind text NOT NULL,
    actor_id uuid NOT NULL,
    actor_name text NOT NULL,
    person_id uuid NOT NULL,
    content text,
    impact text,
    comment text,
    requirements jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(requirements) = 'array'),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(proposal_id, deployment_id) = 1),
    CHECK (action <> 'approved' OR (content IS NOT NULL AND impact IS NOT NULL))
);

CREATE INDEX decisions_proposal ON decisions (proposal_id, id) WHERE proposal_id IS NOT NULL;
CREATE INDEX decisions_deployment ON decisions (deployment_id, id) WHERE deployment_id IS NOT NULL;

-- History goes only with the workspace, proposal, or deployment that owns it.
-- +goose StatementBegin
CREATE FUNCTION protect_history() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND pg_trigger_depth() > 1 THEN
        RETURN OLD;
    END IF;

    RAISE EXCEPTION 'governance history cannot be changed' USING ERRCODE = 'insufficient_privilege';
END
$$;
-- +goose StatementEnd

CREATE TRIGGER decisions_rows BEFORE UPDATE OR DELETE ON decisions FOR EACH ROW EXECUTE FUNCTION protect_history();
CREATE TRIGGER decisions_table BEFORE TRUNCATE ON decisions FOR EACH STATEMENT EXECUTE FUNCTION protect_history();
CREATE TRIGGER policy_versions_rows BEFORE UPDATE OR DELETE ON policy_versions
    FOR EACH ROW EXECUTE FUNCTION protect_history();
CREATE TRIGGER policy_versions_table BEFORE TRUNCATE ON policy_versions
    FOR EACH STATEMENT EXECUTE FUNCTION protect_history();

-- +goose Down

DROP TABLE decisions, proposals;
ALTER TABLE policies DROP CONSTRAINT policies_current;
DROP TABLE policy_versions, policies;
DROP FUNCTION protect_history;
