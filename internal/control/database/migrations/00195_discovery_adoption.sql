-- +goose Up

-- What became of the import that a policy asks for without a person. Everything is null when none does. The draft is kept
-- here as well, because draft_id is cleared as soon as the draft no longer holds the file.
ALTER TABLE discovery_files
    ADD COLUMN adoption text CHECK (adoption IN ('waiting', 'held', 'proposed', 'published', 'rejected')),
    ADD COLUMN adoption_code text,
    ADD COLUMN adoption_message text,
    ADD COLUMN adoption_draft_id uuid,
    ADD FOREIGN KEY (workspace_id, adoption_draft_id) REFERENCES drafts (workspace_id, id)
        ON DELETE SET NULL (adoption_draft_id),
    ADD CHECK (adoption IS NOT NULL OR num_nonnulls(adoption_code, adoption_message, adoption_draft_id) = 0);

CREATE INDEX discovery_files_adoption ON discovery_files (instance_id) WHERE adoption IN ('waiting', 'held', 'proposed');
CREATE INDEX discovery_files_adoption_draft ON discovery_files (adoption_draft_id) WHERE adoption_draft_id IS NOT NULL;

-- +goose Down

ALTER TABLE discovery_files DROP COLUMN adoption, DROP COLUMN adoption_code, DROP COLUMN adoption_message,
    DROP COLUMN adoption_draft_id;
