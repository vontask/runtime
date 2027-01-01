-- +goose Up
-- When the silence of an agent was announced. It is cleared when the agent reports again and that is announced too.
ALTER TABLE agents ADD COLUMN announced_offline_at timestamptz;

-- +goose Down
ALTER TABLE agents DROP COLUMN announced_offline_at;
