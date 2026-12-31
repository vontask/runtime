-- +goose Up

-- The most instances a provider can hold, or null when nothing limits their number.
ALTER TABLE agent_providers ADD COLUMN instance_limit integer CHECK (instance_limit >= 0);

-- +goose Down

ALTER TABLE agent_providers DROP COLUMN instance_limit;
