-- +goose Up

-- Other servers learn promptly when extensions are switched off or an activation changes. Each notification names only
-- a fixed channel or an activation ID, never a setting, workspace name or secret.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION extension_notify() RETURNS trigger AS $$
BEGIN
    IF TG_TABLE_NAME = 'extension_settings' THEN
        PERFORM pg_notify('runtime_extensions', 'settings');
    ELSIF TG_OP = 'DELETE' THEN
        PERFORM pg_notify('runtime_extensions', 'activation:' || OLD.id::text);
    ELSE
        PERFORM pg_notify('runtime_extensions', 'activation:' || NEW.id::text);
    END IF;

    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER extension_settings_notify
    AFTER INSERT OR UPDATE ON extension_settings
    FOR EACH ROW EXECUTE FUNCTION extension_notify();

CREATE TRIGGER extension_activations_notify
    AFTER INSERT OR UPDATE OR DELETE ON extension_activations
    FOR EACH ROW EXECUTE FUNCTION extension_notify();

-- +goose Down

DROP TRIGGER extension_activations_notify ON extension_activations;
DROP TRIGGER extension_settings_notify ON extension_settings;
DROP FUNCTION extension_notify();
