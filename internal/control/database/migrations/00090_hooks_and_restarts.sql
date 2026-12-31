-- +goose Up

-- A restart runs the active release again and changes no release, so it needs no approval.
ALTER TABLE deployments ADD COLUMN kind text NOT NULL DEFAULT 'release' CHECK (kind IN ('release', 'restart'));

-- How many failed instances stop the deployment, and whether the previous release then returns by itself. Both are copied
-- from the release, so a later change to them cannot affect a deployment that has started.
ALTER TABLE deployments ADD COLUMN failure_threshold integer NOT NULL DEFAULT 1 CHECK (failure_threshold > 0);
ALTER TABLE deployments ADD COLUMN automatic_rollback boolean NOT NULL DEFAULT false;

-- The failed deployment that this one undoes. A deployment that has one never causes another.
ALTER TABLE deployments ADD COLUMN rollback_of uuid REFERENCES deployments ON DELETE SET NULL;
CREATE UNIQUE INDEX deployments_rollback ON deployments (rollback_of) WHERE rollback_of IS NOT NULL;

-- What one run of a lifecycle hook did, when the event describes one.
ALTER TABLE operation_events ADD COLUMN hook jsonb CHECK (jsonb_typeof(hook) = 'object');

-- +goose Down

ALTER TABLE operation_events DROP COLUMN hook;
UPDATE deployments SET state = 'cancelled', finished_at = now()
WHERE kind = 'restart' AND state IN ('pending', 'running');
ALTER TABLE deployments DROP COLUMN rollback_of, DROP COLUMN automatic_rollback, DROP COLUMN failure_threshold,
    DROP COLUMN kind;
