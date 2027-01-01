-- +goose Up

-- A request for a credential that an agent found, and its value until the change that needs it is published. The value
-- becomes a version of a secret then, and disappears with the row when the change is rejected or superseded.
CREATE TABLE secret_stages (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    change_id uuid NOT NULL REFERENCES loop_changes ON DELETE CASCADE,
    reference text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    answered_at timestamptz,
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,
    secret_id uuid,
    name text,
    draft_id uuid REFERENCES drafts ON DELETE SET NULL,
    UNIQUE (change_id, reference),
    FOREIGN KEY (workspace_id, secret_id) REFERENCES secrets (workspace_id, id),
    CHECK ((answered_at IS NULL) = (ciphertext IS NULL)),
    CHECK (num_nulls(ciphertext, nonce, wrapped_key, key_nonce, key_id) IN (0, 5)),
    CHECK (draft_id IS NULL OR (secret_id IS NOT NULL AND name IS NOT NULL AND ciphertext IS NOT NULL))
);

CREATE INDEX secret_stages_draft ON secret_stages (draft_id) WHERE draft_id IS NOT NULL;
CREATE INDEX secret_stages_secret ON secret_stages (secret_id) WHERE secret_id IS NOT NULL;

-- +goose Down

DROP TABLE secret_stages;
