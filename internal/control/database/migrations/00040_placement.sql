-- +goose Up

-- The placement number fences agents. It increases whenever an instance is given to an agent, and an agent that holds an
-- older one may neither run nor write the instance. Zero means that no agent was ever chosen.
ALTER TABLE instances ADD COLUMN placement bigint NOT NULL DEFAULT 0 CHECK (placement >= 0);
UPDATE instances SET placement = 1 WHERE agent_id IS NOT NULL;

ALTER TABLE operations ADD COLUMN placement bigint NOT NULL DEFAULT 0 CHECK (placement >= 0);
UPDATE operations o SET placement = i.placement FROM instances i WHERE i.id = o.instance_id;

-- +goose Down

ALTER TABLE operations DROP COLUMN placement;
ALTER TABLE instances DROP COLUMN placement;
