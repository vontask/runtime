-- +goose Up

-- Existing grants could reference a secret wherever they could read its name.
-- The roles_authority trigger updates their grants in this transaction.
UPDATE roles
SET permissions = array_append(permissions, 'secret.use'),
    version = version + 1,
    updated_at = now()
WHERE 'secret.read' = ANY (permissions) AND NOT ('secret.use' = ANY (permissions));
