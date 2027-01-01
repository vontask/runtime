-- +goose Up

-- Whether a failure or divergence was announced and no copy has succeeded since. The count of attempts cannot tell,
-- because a change to the mirror resets it so that the next attempt is not delayed.
ALTER TABLE mirrors ADD COLUMN announced boolean NOT NULL DEFAULT false;

UPDATE mirrors SET announced = true WHERE attempts >= 3 OR divergence IS NOT NULL;

-- +goose Down
ALTER TABLE mirrors DROP COLUMN announced;
