-- +goose Up

-- What the gate judged. It is never read from the release again, so later changes there cannot reach an agent.
ALTER TABLE deployments ADD COLUMN release_digest text;
UPDATE deployments d SET release_digest = r.digest FROM releases r WHERE r.id = d.release_id;
ALTER TABLE deployments ALTER COLUMN release_digest SET NOT NULL;
ALTER TABLE deployments ADD CONSTRAINT deployments_binding UNIQUE (id, release_id, release_digest);

ALTER TABLE operations ADD COLUMN release_digest text;
UPDATE operations o SET release_digest = r.digest FROM releases r WHERE r.id = o.release_id;
ALTER TABLE operations ADD CONSTRAINT operations_digest_check CHECK ((release_id IS NULL) = (release_digest IS NULL));

-- An operation can only carry the release and digest its deployment was started with.
ALTER TABLE operations ADD CONSTRAINT operations_binding FOREIGN KEY (deployment_id, release_id, release_digest)
    REFERENCES deployments (id, release_id, release_digest) ON DELETE CASCADE;

-- +goose Down

ALTER TABLE operations DROP COLUMN release_digest;
ALTER TABLE deployments DROP COLUMN release_digest;
