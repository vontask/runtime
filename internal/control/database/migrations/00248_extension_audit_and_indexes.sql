-- +goose Up

-- A plugin acts as its own principal, with a person as owner when that person triggered the call.
ALTER TABLE audits DROP CONSTRAINT IF EXISTS audits_actor_kind_check;
ALTER TABLE audits DROP CONSTRAINT IF EXISTS audits_check2;
ALTER TABLE audits DROP CONSTRAINT IF EXISTS audits_owner_check;
ALTER TABLE audits DROP CONSTRAINT IF EXISTS audits_plugin_actor;
ALTER TABLE audits ADD CONSTRAINT audits_actor_kind_check CHECK (actor_kind IN (
    'user', 'token', 'agent', 'integration', 'system', 'unknown', 'plugin'
));
ALTER TABLE audits ADD CONSTRAINT audits_owner_check CHECK (actor_kind <> 'token' OR owner_id IS NOT NULL);
ALTER TABLE audits ADD CONSTRAINT audits_plugin_actor CHECK (actor_kind <> 'plugin' OR actor_id IS NOT NULL);

-- Access checks read approved permissions for one activation, and find active activations along a scope lineage.
CREATE INDEX extension_approvals_granted ON extension_approvals (activation_id, kind, value)
    WHERE state = 'approved';
CREATE INDEX extension_activations_running ON extension_activations (workspace_id, package_id, scope_id)
    WHERE state IN ('active', 'degraded', 'update_pending');
CREATE INDEX extension_activations_scope_list ON extension_activations (workspace_id, scope_id, created_at DESC);

-- +goose Down

DROP INDEX extension_activations_scope_list;
DROP INDEX extension_activations_running;
DROP INDEX extension_approvals_granted;

-- The widened actor kinds and relaxed owner rule stay, because audit records are never deleted and existing plugin
-- records would violate the older constraints.
