-- +goose Up

-- Personal SSH public keys authenticate people to the SFTP gateway. The public key is stored in its canonical
-- OpenSSH form, with the SHA-256 fingerprint that identifies the credential.
CREATE TABLE ssh_keys (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    name text NOT NULL,
    algorithm text NOT NULL,
    fingerprint text NOT NULL,
    public_key text NOT NULL,
    comment text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    last_used_at timestamptz,
    UNIQUE (user_id, fingerprint)
);

CREATE INDEX ssh_keys_user ON ssh_keys (user_id, id);

-- +goose Down

DROP TABLE ssh_keys;
