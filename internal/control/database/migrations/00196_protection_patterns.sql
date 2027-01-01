-- +goose Up

-- A protected policy covers every place of an instance (*), its live directory (empty), or one volume.
ALTER TABLE policies ADD COLUMN volume text NOT NULL DEFAULT '*',
    ADD COLUMN note text CHECK (length(note) BETWEEN 1 AND 500);
ALTER TABLE policies ADD CONSTRAINT policies_volume CHECK (
    volume = '*' OR (kind = 'protected' AND volume ~ '^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)?$')
);

DROP INDEX policies_place;
CREATE UNIQUE INDEX policies_place
    ON policies (workspace_id, kind, scope_id, environment_id, instance_id, volume, path)
    NULLS NOT DISTINCT WHERE deleted_at IS NULL;
CREATE INDEX policies_protected ON policies (workspace_id, scope_id) WHERE kind = 'protected' AND deleted_at IS NULL;

-- +goose Down

-- An older server would apply a rule for one place to all of them, and two such rules can collide.
DROP INDEX policies_protected;
DROP INDEX policies_place;
CREATE UNIQUE INDEX policies_place ON policies (workspace_id, kind, scope_id, environment_id, instance_id, path)
    NULLS NOT DISTINCT WHERE deleted_at IS NULL;
ALTER TABLE policies DROP CONSTRAINT policies_volume;
ALTER TABLE policies DROP COLUMN note, DROP COLUMN volume;
