-- +goose Up

-- Each activation remembers the last event it examined, so a settled event is turned into a delivery once even when
-- several servers run the collector. The unique key on extension_event_deliveries remains the final safeguard.
CREATE TABLE extension_event_cursors (
    activation_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    event_transaction xid8 NOT NULL DEFAULT '0'::xid8,
    event_id bigint NOT NULL DEFAULT 0,
    CONSTRAINT extension_event_cursors_activation
        FOREIGN KEY (workspace_id, activation_id) REFERENCES extension_activations (workspace_id, id) ON DELETE CASCADE
);

-- +goose Down

DROP TABLE extension_event_cursors;
