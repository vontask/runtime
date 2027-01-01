-- +goose Up

-- Values entered for one activation's typed settings. Secret values are sealed with the extensionSettings shelf and
-- hold no plaintext; the other values are JSON.
CREATE TABLE extension_activation_settings (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    activation_id uuid NOT NULL,
    key text NOT NULL CHECK (length(key) BETWEEN 1 AND 128),
    value jsonb,
    secret boolean NOT NULL DEFAULT false,
    ciphertext bytea,
    nonce bytea,
    wrapped_key bytea,
    key_nonce bytea,
    key_id text,
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, activation_id, key),
    CONSTRAINT extension_activation_settings_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id),
    CHECK (
        (secret AND value IS NULL AND ciphertext IS NOT NULL AND nonce IS NOT NULL
            AND wrapped_key IS NOT NULL AND key_nonce IS NOT NULL AND key_id IS NOT NULL)
        OR
        (NOT secret AND value IS NOT NULL AND ciphertext IS NULL AND nonce IS NULL
            AND wrapped_key IS NULL AND key_nonce IS NULL AND key_id IS NULL)
    )
);

CREATE INDEX extension_activation_settings_activation ON extension_activation_settings (workspace_id, activation_id);

-- +goose Down

DROP TABLE extension_activation_settings;
