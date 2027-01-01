-- +goose Up

-- Activations use an optimistic revision, remember the start of their failure window, and bind each secret setting to
-- its own sealed row identity. The sealed identity uses an integer version for the vault shelf.
ALTER TABLE extension_activations
    ADD COLUMN revision integer NOT NULL DEFAULT 1 CHECK (revision >= 1),
    ADD COLUMN failure_window_at timestamptz;

ALTER TABLE extension_activation_settings
    ADD COLUMN version integer NOT NULL DEFAULT 1 CHECK (version >= 1);

-- +goose Down

ALTER TABLE extension_activation_settings DROP COLUMN version;
ALTER TABLE extension_activations DROP COLUMN failure_window_at, DROP COLUMN revision;
