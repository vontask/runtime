-- +goose Up

-- The latest search of each instance for files that no release owns, and the latest request for one.
CREATE TABLE discovery_inventories (
    instance_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    -- Every request for another search increases the number, which reaches the agent with its policy.
    request bigint NOT NULL DEFAULT 0,
    -- Null when nobody waits for a search.
    requested_at timestamptz,
    -- Null until the first result.
    searched_at timestamptz,
    placement bigint,
    release_id uuid,
    complete boolean NOT NULL DEFAULT false,
    limited text,
    files integer NOT NULL DEFAULT 0,
    folders jsonb NOT NULL DEFAULT '[]',
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX discovery_inventories_workspace ON discovery_inventories (workspace_id, instance_id);

CREATE TABLE discovery_files (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    instance_id uuid NOT NULL,
    path text NOT NULL,
    digest text CHECK (digest ~ '^[0-9a-f]{64}$'),
    size bigint NOT NULL CHECK (size >= 0),
    modified_at timestamptz NOT NULL,
    first_at timestamptz NOT NULL,
    latest_at timestamptz NOT NULL,
    withheld text,
    managed boolean NOT NULL DEFAULT false,
    gone boolean NOT NULL DEFAULT false,
    dismissed boolean NOT NULL DEFAULT false,
    draft_id uuid,
    state text NOT NULL GENERATED ALWAYS AS (CASE
        WHEN managed THEN 'managed'
        WHEN gone THEN 'gone'
        WHEN draft_id IS NOT NULL THEN 'imported'
        WHEN dismissed THEN 'dismissed'
        ELSE 'candidate'
    END) STORED,
    -- The collected text, encrypted like a secret. The version grows whenever other content replaces it.
    version integer NOT NULL DEFAULT 0,
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,
    expires_at timestamptz,
    UNIQUE (instance_id, path),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id) ON DELETE SET NULL (draft_id),
    CHECK (num_nonnulls(ciphertext, nonce, wrapped_key, key_nonce, key_id, expires_at) IN (0, 6)),
    CHECK (ciphertext IS NULL OR (digest IS NOT NULL AND withheld IS NULL AND NOT managed AND NOT gone))
);

CREATE INDEX discovery_files_workspace ON discovery_files (workspace_id, id);
CREATE INDEX discovery_files_draft ON discovery_files (draft_id) WHERE draft_id IS NOT NULL;
CREATE INDEX discovery_files_expiry ON discovery_files (expires_at) WHERE expires_at IS NOT NULL;

-- A file returns to the candidates when its draft is discarded, or when its change is removed from the draft. Whoever
-- changes a draft holds the lock on it, so a file is always locked after its draft.
-- +goose StatementBegin
CREATE FUNCTION release_discovered_files() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'drafts' THEN
        UPDATE discovery_files SET draft_id = NULL WHERE draft_id = NEW.id;
    ELSE
        UPDATE discovery_files f SET draft_id = NULL FROM instances i
        WHERE f.draft_id = OLD.draft_id AND f.path = OLD.path AND i.id = f.instance_id
            AND i.application_id = OLD.scope_id
            AND (OLD.environment_id IS NULL OR i.environment_id = OLD.environment_id);
    END IF;

    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER drafts_discovery AFTER UPDATE OF state ON drafts FOR EACH ROW
    WHEN (NEW.state = 'discarded' AND OLD.state <> 'discarded') EXECUTE FUNCTION release_discovered_files();
CREATE TRIGGER draft_changes_discovery AFTER DELETE ON draft_changes FOR EACH ROW
    WHEN (OLD.kind = 'file') EXECUTE FUNCTION release_discovered_files();

-- +goose Down

DROP TRIGGER draft_changes_discovery ON draft_changes;
DROP TRIGGER drafts_discovery ON drafts;
DROP FUNCTION release_discovered_files();
DROP TABLE discovery_files, discovery_inventories;
