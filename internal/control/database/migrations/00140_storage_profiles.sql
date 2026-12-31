-- +goose Up

-- Names this installation to others that could share a bucket or directory with it.
CREATE TABLE installation (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    single boolean NOT NULL DEFAULT true UNIQUE CHECK (single)
);

INSERT INTO installation DEFAULT VALUES;

-- Where each profile was when it was first used. The settings of a server must agree with it. Credentials never appear
-- here.
CREATE TABLE storage_profiles (
    name text PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('local', 's3')),
    directory text NOT NULL DEFAULT '',
    endpoint text NOT NULL DEFAULT '',
    bucket text NOT NULL DEFAULT '',
    prefix text NOT NULL DEFAULT '',
    recorded_at timestamptz NOT NULL DEFAULT now()
);

-- Until now there was one store, whose settings define the profile named assets. Its keys have no purpose in them.
ALTER TABLE asset_objects
    ADD COLUMN profile text NOT NULL DEFAULT 'assets',
    ADD COLUMN key text;

UPDATE asset_objects SET key = concat_ws('/', workspace_id, left(digest, 2), digest, id);

ALTER TABLE asset_objects
    ALTER COLUMN profile DROP DEFAULT,
    ALTER COLUMN key SET NOT NULL;

CREATE UNIQUE INDEX asset_objects_key ON asset_objects (profile, key);

ALTER TABLE asset_uploads
    ADD COLUMN profile text NOT NULL DEFAULT 'assets',
    ADD COLUMN key text;

UPDATE asset_uploads SET key = concat_ws('/', workspace_id, left(digest, 2), digest, id);

ALTER TABLE asset_uploads
    ALTER COLUMN profile DROP DEFAULT,
    ALTER COLUMN key SET NOT NULL;

CREATE UNIQUE INDEX asset_uploads_key ON asset_uploads (profile, key);

-- +goose Down

ALTER TABLE asset_uploads DROP COLUMN profile, DROP COLUMN key;
ALTER TABLE asset_objects DROP COLUMN profile, DROP COLUMN key;

DROP TABLE storage_profiles, installation;
