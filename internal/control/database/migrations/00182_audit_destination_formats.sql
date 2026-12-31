-- +goose Up

-- Destinations may be buckets in S3-compatible storage, and HTTPS endpoints may ask for another shape of records.
ALTER TABLE audit_destinations
    ADD COLUMN format text NOT NULL DEFAULT 'ndjson' CHECK (format IN ('ndjson', 'splunk_hec', 'ecs')),
    -- What a bucket destination needs besides its endpoint, which url holds. The secret key is the credential.
    ADD COLUMN storage jsonb,
    DROP CONSTRAINT audit_destinations_kind_check,
    DROP CONSTRAINT audit_destinations_check,
    DROP CONSTRAINT audit_destinations_check1,
    ADD CONSTRAINT audit_destinations_kind_check CHECK (kind IN ('https', 's3', 'stream')),
    ADD CONSTRAINT audit_destinations_address CHECK ((kind <> 'stream') = (url IS NOT NULL)),
    ADD CONSTRAINT audit_destinations_owner CHECK (kind <> 'stream' OR workspace_id IS NULL),
    ADD CONSTRAINT audit_destinations_storage CHECK ((kind = 's3') = (storage IS NOT NULL)),
    ADD CONSTRAINT audit_destinations_format CHECK (kind = 'https' OR format = 'ndjson');

-- The end of the batch that is being written to a bucket. A repeated attempt writes the same range, so it names the same
-- object.
ALTER TABLE audit_positions ADD COLUMN pending bigint;

-- +goose Down

ALTER TABLE audit_positions DROP COLUMN pending;

DELETE FROM audit_destinations WHERE kind = 's3';

ALTER TABLE audit_destinations
    DROP CONSTRAINT audit_destinations_address,
    DROP CONSTRAINT audit_destinations_owner,
    DROP CONSTRAINT audit_destinations_storage,
    DROP CONSTRAINT audit_destinations_format,
    DROP CONSTRAINT audit_destinations_kind_check,
    DROP COLUMN format,
    DROP COLUMN storage,
    ADD CONSTRAINT audit_destinations_kind_check CHECK (kind IN ('https', 'stream')),
    ADD CONSTRAINT audit_destinations_check CHECK ((kind = 'https') = (url IS NOT NULL)),
    ADD CONSTRAINT audit_destinations_check1 CHECK (kind = 'https' OR workspace_id IS NULL);
