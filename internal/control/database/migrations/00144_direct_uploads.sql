-- +goose Up

ALTER TABLE transfers
    -- How far the server has read back an object whose parts did not all pass through it. Null until it has to.
    ADD COLUMN verified bigint,
    -- When the last address that was given out stops working. Until then a part can still arrive after the end.
    ADD COLUMN addressed_until timestamptz,
    ADD CONSTRAINT transfers_verified CHECK (verified IS NULL OR (route = 'storage' AND verified BETWEEN 0 AND size));

CREATE INDEX transfers_unverified ON transfers (id) WHERE state = 'verifying' AND verified IS NOT NULL;

-- A declared version has no object yet. The transfer keeps it, so nothing can share, deliver, or collect it.
ALTER TABLE asset_versions
    ADD COLUMN verification text NOT NULL DEFAULT 'confirmed'
        CHECK (verification IN ('confirmed', 'declared', 'failed')),
    ADD COLUMN failure text,
    ADD CONSTRAINT asset_versions_verification
        CHECK ((verification = 'confirmed' OR object_id IS NULL) AND (verification = 'failed') = (failure IS NOT NULL));

CREATE INDEX asset_uploads_version ON asset_uploads (asset_id, version) WHERE asset_id IS NOT NULL;

-- +goose Down

-- An earlier version cannot verify an object that it did not receive itself, so it must not wait for that.
UPDATE transfers SET state = 'failed', code = 'digest_mismatch', reason = NULL, finished_at = now()
WHERE verified IS NOT NULL AND finished_at IS NULL;

DROP INDEX asset_uploads_version;

ALTER TABLE asset_versions
    DROP CONSTRAINT asset_versions_verification, DROP COLUMN verification, DROP COLUMN failure;

ALTER TABLE transfers DROP CONSTRAINT transfers_verified, DROP COLUMN verified, DROP COLUMN addressed_until;
