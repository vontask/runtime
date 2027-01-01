-- +goose Up

-- An imported file can go to a scope above its application, and can become a reference to an asset.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION release_discovered_files() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'drafts' THEN
        UPDATE discovery_files SET draft_id = NULL WHERE draft_id = NEW.id;
    ELSE
        UPDATE discovery_files f SET draft_id = NULL FROM instances i JOIN scopes s ON s.id = i.application_id
        WHERE f.draft_id = OLD.draft_id AND f.path = OLD.path AND i.id = f.instance_id
            AND OLD.scope_id = ANY (s.lineage)
            AND (OLD.environment_id IS NULL OR i.environment_id = OLD.environment_id);
    END IF;

    RETURN NULL;
END
$$;
-- +goose StatementEnd

DROP TRIGGER draft_changes_discovery ON draft_changes;
CREATE TRIGGER draft_changes_discovery AFTER DELETE ON draft_changes FOR EACH ROW
    WHEN (OLD.kind IN ('file', 'asset')) EXECUTE FUNCTION release_discovered_files();

-- +goose Down

DROP TRIGGER draft_changes_discovery ON draft_changes;
CREATE TRIGGER draft_changes_discovery AFTER DELETE ON draft_changes FOR EACH ROW
    WHEN (OLD.kind = 'file') EXECUTE FUNCTION release_discovered_files();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION release_discovered_files() RETURNS trigger LANGUAGE plpgsql AS $$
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
