-- +goose Up

CREATE TABLE roles (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces ON DELETE CASCADE,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    permissions text[] NOT NULL CHECK (cardinality(permissions) > 0 AND array_position(permissions, NULL) IS NULL),
    version integer NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id)
);

CREATE UNIQUE INDEX roles_name ON roles (workspace_id, lower(name));

ALTER TABLE grants
    ADD COLUMN role_id uuid,
    -- What access checks compare: the name of a built-in role, whose permissions are defined in code, or every
    -- permission of a custom one. Triggers keep it equal to the role.
    ADD COLUMN authority text[] NOT NULL DEFAULT '{}',
    DROP CONSTRAINT grants_role_check,
    ADD CONSTRAINT grants_role_check
        CHECK (role IN ('viewer', 'developer', 'operator', 'admin', 'auditor', 'custom')),
    ADD CONSTRAINT grants_custom_check CHECK ((role = 'custom') = (role_id IS NOT NULL)),
    ADD CONSTRAINT grants_custom FOREIGN KEY (workspace_id, role_id) REFERENCES roles (workspace_id, id);

UPDATE grants SET authority = ARRAY[role];

CREATE INDEX grants_role ON grants (role_id) WHERE role_id IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION derive_authority() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.role_id IS NULL THEN
        NEW.authority := ARRAY[NEW.role];
    ELSE
        -- The lock makes a concurrent edit of the role wait, so its trigger sees this grant.
        SELECT permissions INTO NEW.authority FROM roles
        WHERE id = NEW.role_id AND workspace_id = NEW.workspace_id FOR SHARE;

        NEW.authority := coalesce(NEW.authority, '{}');
    END IF;

    RETURN NEW;
END
$$;

CREATE FUNCTION spread_authority() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE grants SET authority = NEW.permissions WHERE role_id = NEW.id;

    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER grants_authority BEFORE INSERT OR UPDATE ON grants
    FOR EACH ROW EXECUTE FUNCTION derive_authority();

CREATE TRIGGER roles_authority AFTER UPDATE OF permissions ON roles
    FOR EACH ROW EXECUTE FUNCTION spread_authority();

-- An empty list accepts every address.
ALTER TABLE tokens ADD COLUMN networks cidr[] NOT NULL DEFAULT '{}';

-- +goose Down

-- Without its networks a token would work from everywhere.
UPDATE tokens SET revoked_at = coalesce(revoked_at, now()) WHERE cardinality(networks) > 0;

ALTER TABLE tokens DROP COLUMN networks;

DROP TRIGGER grants_authority ON grants;
DROP TRIGGER roles_authority ON roles;
DROP FUNCTION derive_authority, spread_authority;

DELETE FROM grants WHERE role = 'custom';

ALTER TABLE grants
    DROP COLUMN role_id,
    DROP COLUMN authority,
    DROP CONSTRAINT grants_role_check,
    ADD CONSTRAINT grants_role_check CHECK (role IN ('viewer', 'developer', 'operator', 'admin', 'auditor'));

DROP TABLE roles;
