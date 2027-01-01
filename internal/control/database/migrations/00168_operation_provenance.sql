-- +goose Up

-- Procedure events carry the procedure name and phase, so output from an installation or upgrade is distinct from
-- deployment progress and hook output.
ALTER TABLE operation_events ADD COLUMN procedure jsonb CHECK (jsonb_typeof(procedure) = 'object');

-- Each volume a takeover adopted records what Runtime knew about its source and how far the exchange was verified.
CREATE TABLE volume_takeovers (
    workspace_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    volume text NOT NULL,
    source_volume text NOT NULL,
    source_instance_id uuid,
    source_instance_name text,
    source_application_id uuid,
    source_environment_id uuid,
    source_agent_id uuid,
    source_placement bigint CHECK (source_placement IS NULL OR source_placement >= 0),
    source_provider text,
    captured_at timestamptz NOT NULL,
    verification text NOT NULL CHECK (verification IN ('pending', 'verified', 'unverified', 'unavailable')),
    verified_at timestamptz,
    PRIMARY KEY (operation_id, volume),
    FOREIGN KEY (workspace_id, operation_id) REFERENCES operations (workspace_id, id) ON DELETE CASCADE,
    CHECK (verification <> 'verified' OR verified_at IS NOT NULL),
    CHECK ((source_instance_id IS NOT NULL AND source_agent_id IS NOT NULL AND source_placement IS NOT NULL)
        OR verification = 'unavailable')
);

CREATE INDEX volume_takeovers_workspace ON volume_takeovers (workspace_id, operation_id);

-- Older takeover operations keep the source identity that their request named, marked unverified because no exchange
-- evidence confirms them. A request whose source instance is no longer recorded is marked unavailable.
INSERT INTO volume_takeovers (workspace_id, operation_id, volume, source_volume, source_instance_id,
    source_instance_name, source_application_id, source_environment_id, source_agent_id, source_placement,
    source_provider, captured_at, verification, verified_at)
SELECT o.workspace_id, o.id,
    coalesce(nullif(o.takeover ->> 'name', ''), o.takeover ->> 'volume', ''),
    coalesce(nullif(o.takeover ->> 'volume', ''), o.takeover ->> 'name', ''),
    CASE WHEN i.agent_id IS NOT NULL THEN i.id END,
    CASE WHEN i.agent_id IS NOT NULL THEN i.name END,
    CASE WHEN i.agent_id IS NOT NULL THEN i.application_id END,
    CASE WHEN i.agent_id IS NOT NULL THEN i.environment_id END,
    i.agent_id,
    CASE WHEN i.agent_id IS NOT NULL THEN i.placement END,
    CASE WHEN i.agent_id IS NOT NULL THEN i.provider END,
    o.created_at,
    CASE WHEN i.agent_id IS NOT NULL THEN 'unverified' ELSE 'unavailable' END,
    NULL
FROM operations o
LEFT JOIN instances i ON i.workspace_id = o.workspace_id AND i.id::text = (o.takeover ->> 'instanceId')
WHERE o.kind = 'takeover';

-- +goose Down

DROP TABLE volume_takeovers;

ALTER TABLE operation_events DROP COLUMN procedure;
