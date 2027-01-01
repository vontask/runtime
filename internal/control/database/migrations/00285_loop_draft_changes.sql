-- +goose Up

-- What a draft leaves undecided in each live change that it was made from, recorded with the draft. Whichever server learns
-- that the draft was published knows from this which keys are still open. Keys are named, and values never stored.
CREATE TABLE loop_draft_changes (
    workspace_id uuid NOT NULL,
    draft_id uuid NOT NULL,
    change_id uuid NOT NULL REFERENCES loop_changes ON DELETE CASCADE,
    reason text,
    message text,
    conflicts text[] NOT NULL,
    PRIMARY KEY (draft_id, change_id),
    FOREIGN KEY (workspace_id, draft_id) REFERENCES drafts (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX loop_draft_changes_change ON loop_draft_changes (change_id);

-- When a draft was last composed from live changes. It equals updated_at until somebody edits the draft.
ALTER TABLE drafts ADD COLUMN composed_at timestamptz;

-- +goose Down

ALTER TABLE drafts DROP COLUMN composed_at;
DROP TABLE loop_draft_changes;
