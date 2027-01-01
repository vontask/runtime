-- +goose Up

-- Claim indexes for background deliveries and schedule occurrences.
CREATE INDEX extension_event_deliveries_claim ON extension_event_deliveries (next_at, id)
    WHERE state = 'pending';
CREATE INDEX extension_event_deliveries_lease ON extension_event_deliveries (leased_until)
    WHERE lease_id IS NOT NULL;
CREATE INDEX extension_schedule_occurrences_claim ON extension_schedule_occurrences (state, scheduled_for, id)
    WHERE state IN ('pending', 'running');

-- Pruning logs by age uses this index.
CREATE INDEX extension_logs_prune ON extension_logs (at);

-- Removing an activation deletes everything beneath it except storage, which remains for a future activation unless
-- removal explicitly asked to delete it.
ALTER TABLE extension_activation_versions DROP CONSTRAINT extension_activation_versions_activation;
ALTER TABLE extension_activation_versions ADD CONSTRAINT extension_activation_versions_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE;

ALTER TABLE extension_approvals DROP CONSTRAINT extension_approvals_activation;
ALTER TABLE extension_approvals ADD CONSTRAINT extension_approvals_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE;

ALTER TABLE extension_activation_settings DROP CONSTRAINT extension_activation_settings_activation;
ALTER TABLE extension_activation_settings ADD CONSTRAINT extension_activation_settings_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE;

ALTER TABLE extension_event_deliveries DROP CONSTRAINT extension_event_deliveries_activation;
ALTER TABLE extension_event_deliveries ADD CONSTRAINT extension_event_deliveries_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE;

ALTER TABLE extension_schedules DROP CONSTRAINT extension_schedules_activation;
ALTER TABLE extension_schedules ADD CONSTRAINT extension_schedules_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE;

ALTER TABLE extension_logs DROP CONSTRAINT extension_logs_activation;
ALTER TABLE extension_logs ADD CONSTRAINT extension_logs_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE;

-- +goose Down

ALTER TABLE extension_logs DROP CONSTRAINT extension_logs_activation;
ALTER TABLE extension_logs ADD CONSTRAINT extension_logs_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id);

ALTER TABLE extension_schedules DROP CONSTRAINT extension_schedules_activation;
ALTER TABLE extension_schedules ADD CONSTRAINT extension_schedules_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id);

ALTER TABLE extension_event_deliveries DROP CONSTRAINT extension_event_deliveries_activation;
ALTER TABLE extension_event_deliveries ADD CONSTRAINT extension_event_deliveries_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id);

ALTER TABLE extension_activation_settings DROP CONSTRAINT extension_activation_settings_activation;
ALTER TABLE extension_activation_settings ADD CONSTRAINT extension_activation_settings_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id);

ALTER TABLE extension_approvals DROP CONSTRAINT extension_approvals_activation;
ALTER TABLE extension_approvals ADD CONSTRAINT extension_approvals_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id);

ALTER TABLE extension_activation_versions DROP CONSTRAINT extension_activation_versions_activation;
ALTER TABLE extension_activation_versions ADD CONSTRAINT extension_activation_versions_activation
    FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id);

DROP INDEX extension_logs_prune;
DROP INDEX extension_schedule_occurrences_claim;
DROP INDEX extension_event_deliveries_lease;
DROP INDEX extension_event_deliveries_claim;
