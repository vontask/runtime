-- +goose Up

-- Only a loop policy can be limited to one instance. Its scope and environment are then those of the instance.
ALTER TABLE policies ADD COLUMN instance_id uuid;
ALTER TABLE policies ADD FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id);
ALTER TABLE policies DROP CONSTRAINT policies_kind_check;
ALTER TABLE policies ADD CONSTRAINT policies_kind_check
    CHECK (kind IN ('publication', 'deployment', 'administration', 'loop'));
ALTER TABLE policies DROP CONSTRAINT policies_check;
ALTER TABLE policies ADD CONSTRAINT policies_check CHECK (path = '' OR kind IN ('publication', 'loop'));
ALTER TABLE policies ADD CONSTRAINT policies_instance
    CHECK (instance_id IS NULL OR (kind = 'loop' AND environment_id IS NOT NULL));

DROP INDEX policies_place;
CREATE UNIQUE INDEX policies_place ON policies (workspace_id, kind, scope_id, environment_id, instance_id, path)
    NULLS NOT DISTINCT WHERE deleted_at IS NULL;
CREATE INDEX policies_instance_id ON policies (instance_id) WHERE instance_id IS NOT NULL;

-- The complete settings of a loop policy, so that a later default never changes an earlier version.
ALTER TABLE policy_versions ADD COLUMN loop jsonb CHECK (jsonb_typeof(loop) = 'object');

-- +goose Down

-- The older version cannot represent these policies. Their versions go with them.
DELETE FROM policies WHERE kind = 'loop';
SET CONSTRAINTS ALL IMMEDIATE;

ALTER TABLE policy_versions DROP COLUMN loop;
DROP INDEX policies_instance_id;
DROP INDEX policies_place;
CREATE UNIQUE INDEX policies_place ON policies (workspace_id, kind, scope_id, environment_id, path)
    NULLS NOT DISTINCT WHERE deleted_at IS NULL;
ALTER TABLE policies DROP CONSTRAINT policies_instance;
ALTER TABLE policies DROP CONSTRAINT policies_check;
ALTER TABLE policies ADD CONSTRAINT policies_check CHECK (path = '' OR kind = 'publication');
ALTER TABLE policies DROP CONSTRAINT policies_kind_check;
ALTER TABLE policies ADD CONSTRAINT policies_kind_check
    CHECK (kind IN ('publication', 'deployment', 'administration'));
ALTER TABLE policies DROP COLUMN instance_id;
