-- +goose Up

-- One row holds the installation's identity. Every field is optional, and its absence means the product default.
CREATE TABLE branding (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    application_name text,
    short_name text,
    accent_light text,
    accent_dark text,
    support_url text,
    support_label text,
    sign_in_message text,
    updated_at timestamptz,
    author_kind text,
    author_id uuid,
    author_name text
);

INSERT INTO branding (singleton) VALUES (true);

-- +goose Down

DROP TABLE branding;
