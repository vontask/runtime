-- +goose Up

ALTER TABLE policies DROP CONSTRAINT policies_kind_check;
ALTER TABLE policies DROP CONSTRAINT policies_check;
ALTER TABLE policies DROP CONSTRAINT policies_instance;
ALTER TABLE policies ADD CONSTRAINT policies_kind_check
    CHECK (kind IN ('publication', 'deployment', 'administration', 'loop', 'detection', 'protected'));
ALTER TABLE policies ADD CONSTRAINT policies_check CHECK (
    (path = '' AND kind <> 'protected') OR (path <> '' AND kind IN ('publication', 'loop', 'protected'))
);
ALTER TABLE policies ADD CONSTRAINT policies_instance
    CHECK (instance_id IS NULL OR (kind IN ('loop', 'protected') AND environment_id IS NOT NULL));

-- +goose Down

-- An older server cannot enforce a protected path. Refuse a downgrade while any such policy remains.
ALTER TABLE policies DROP CONSTRAINT policies_kind_check;
ALTER TABLE policies DROP CONSTRAINT policies_check;
ALTER TABLE policies DROP CONSTRAINT policies_instance;
ALTER TABLE policies ADD CONSTRAINT policies_kind_check
    CHECK (kind IN ('publication', 'deployment', 'administration', 'loop', 'detection'));
ALTER TABLE policies ADD CONSTRAINT policies_check CHECK (path = '' OR kind IN ('publication', 'loop'));
ALTER TABLE policies ADD CONSTRAINT policies_instance
    CHECK (instance_id IS NULL OR (kind = 'loop' AND environment_id IS NOT NULL));
