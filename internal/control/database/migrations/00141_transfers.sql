-- +goose Up

-- What an agent can do itself, whichever provider holds an instance.
ALTER TABLE agents ADD COLUMN capabilities text[] NOT NULL DEFAULT '{}';

-- One row for every large file on its way. Whoever changes a transfer locks its row first, then the rows below it.
CREATE TABLE transfers (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces,
    purpose text NOT NULL,
    -- 0 for assets of a deployment, 1 for the final pass of a move, 2 for a person who waits, 3 for everything else.
    class smallint NOT NULL CHECK (class BETWEEN 0 AND 3),
    state text NOT NULL DEFAULT 'waiting' CHECK (state IN (
        'waiting', 'running', 'paused', 'verifying', 'placing', 'succeeded', 'failed', 'cancelled', 'expired'
    )),
    reason text CHECK (reason IN ('participant_away', 'no_slot', 'insufficient_space', 'retrying')),
    code text,
    route text NOT NULL DEFAULT 'relay' CHECK (route IN ('relay', 'storage', 'direct')),
    -- Both are null until the source has reported how large the content is.
    size bigint CHECK (size >= 0),
    part_size bigint CHECK (part_size > 0),
    -- The digest that the source declared, and the one that the receiver calculated.
    digest text CHECK (digest ~ '^[0-9a-f]{64}$'),
    calculated text CHECK (calculated ~ '^[0-9a-f]{64}$'),
    received bigint NOT NULL DEFAULT 0 CHECK (received >= 0),
    rate bigint NOT NULL DEFAULT 0 CHECK (rate >= 0),
    -- What an agent holds, in runs of bytes. For an object, transfer_parts says more.
    spans jsonb NOT NULL DEFAULT '[]',
    -- The SHA-256 state after the received bytes of an object, so that nothing has to be read back.
    progress bytea,
    progress_format text,
    -- Set before anything is stored under the key, and cleared once the store has deleted it or something else owns it.
    object_key text,
    -- The storage profile that holds the object, whatever later transfers use.
    profile text,
    session text,
    author_kind text NOT NULL,
    author_id uuid NOT NULL,
    author_name text NOT NULL,
    owner_id uuid,
    owner_name text,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    progressed_at timestamptz NOT NULL DEFAULT now(),
    -- When an agent was last offered the transfer. Those of one class take turns by it.
    served_at timestamptz,
    expires_at timestamptz NOT NULL,
    finished_at timestamptz,
    UNIQUE (workspace_id, id),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded', 'failed', 'cancelled', 'expired'))),
    CHECK ((state = 'waiting') = (reason IS NOT NULL)),
    CHECK (object_key IS NULL OR profile IS NOT NULL),
    CHECK (num_nonnulls(size, part_size) IN (0, 2)),
    CHECK (received <= coalesce(size, 0))
);

CREATE UNIQUE INDEX transfers_object ON transfers (profile, object_key) WHERE object_key IS NOT NULL;
CREATE INDEX transfers_open ON transfers (workspace_id) WHERE finished_at IS NULL;
CREATE INDEX transfers_expiry ON transfers (expires_at) WHERE finished_at IS NULL;
CREATE INDEX transfers_finished ON transfers (finished_at) WHERE finished_at IS NOT NULL;
CREATE INDEX transfers_remains ON transfers (finished_at) WHERE finished_at IS NOT NULL AND object_key IS NOT NULL;

-- The permission of each end is checked again and again, because it may end before the transfer does.
CREATE TABLE transfer_ends (
    transfer_id uuid NOT NULL REFERENCES transfers ON DELETE CASCADE,
    side text NOT NULL CHECK (side IN ('source', 'target')),
    workspace_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('client', 'agent', 'object')),
    scope_id uuid,
    environment_id uuid,
    permission text,
    agent_id uuid,
    instance_id uuid,
    placement bigint,
    -- The file or object as the domain that began the transfer describes it.
    details jsonb NOT NULL DEFAULT '{}',
    -- Every claim increases the attempt, which refuses the requests of an earlier one.
    attempt bigint NOT NULL DEFAULT 0,
    claimed_at timestamptz,
    claimed_until timestamptz,
    retry_at timestamptz,
    PRIMARY KEY (transfer_id, side),
    FOREIGN KEY (workspace_id, scope_id) REFERENCES scopes (workspace_id, id),
    FOREIGN KEY (workspace_id, environment_id) REFERENCES environments (workspace_id, id),
    FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id),
    FOREIGN KEY (workspace_id, instance_id) REFERENCES instances (workspace_id, id),
    CHECK ((permission IS NULL) = (scope_id IS NULL)),
    CHECK ((kind = 'agent') = (num_nonnulls(agent_id, instance_id, placement) = 3)),
    CHECK (kind = 'agent' OR num_nonnulls(agent_id, instance_id, placement) = 0)
);

CREATE INDEX transfer_ends_agent ON transfer_ends (agent_id) WHERE agent_id IS NOT NULL;

-- The parts of an object. The digest is null for parts received before parts had one.
CREATE TABLE transfer_parts (
    transfer_id uuid NOT NULL REFERENCES transfers ON DELETE CASCADE,
    position bigint NOT NULL CHECK (position >= 0),
    size bigint NOT NULL CHECK (size > 0),
    digest text CHECK (digest ~ '^[0-9a-f]{64}$'),
    tag text NOT NULL,
    PRIMARY KEY (transfer_id, position)
);

-- Receivers that wait for a part, and the server that each of them waits at. A row that nobody renewed is stale.
CREATE TABLE transfer_relays (
    transfer_id uuid NOT NULL REFERENCES transfers ON DELETE CASCADE,
    position bigint NOT NULL,
    token uuid NOT NULL,
    -- Where other servers reach the holder. Empty when it has no such address.
    address text NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (transfer_id, position)
);

INSERT INTO transfers (id, workspace_id, purpose, class, state, reason, size, part_size, digest, calculated, received,
    progress, progress_format, object_key, profile, session, author_kind, author_id, author_name, created_at, started_at,
    progressed_at, expires_at, finished_at)
SELECT u.id, u.workspace_id, 'asset', 2,
    CASE WHEN u.asset_id IS NOT NULL THEN 'succeeded' WHEN u.expires_at <= now() THEN 'expired' ELSE 'waiting' END,
    CASE WHEN u.asset_id IS NULL AND u.expires_at > now() THEN 'participant_away' END,
    u.size, u.part_size, u.digest, CASE WHEN u.asset_id IS NOT NULL THEN u.digest END, u.received,
    u.progress, CASE WHEN u.progress IS NOT NULL THEN 'go-sha256' END,
    CASE WHEN o.id IS NULL THEN u.key END, u.profile, u.session, u.author_kind, u.author_id, u.author_name, u.created_at,
    CASE WHEN u.received > 0 THEN u.created_at END, u.created_at, u.expires_at,
    CASE WHEN u.asset_id IS NOT NULL OR u.expires_at <= now() THEN now() END
FROM asset_uploads u LEFT JOIN asset_objects o ON o.id = u.id;

INSERT INTO transfer_ends (transfer_id, side, workspace_id, kind, scope_id, permission, details)
SELECT u.id, side, u.workspace_id, CASE side WHEN 'source' THEN 'client' ELSE 'object' END,
    CASE side WHEN 'target' THEN u.scope_id END, CASE side WHEN 'target' THEN 'config.write' END,
    CASE side WHEN 'target' THEN jsonb_build_object('path', u.name) ELSE '{}' END
FROM asset_uploads u CROSS JOIN (VALUES ('source'), ('target')) AS sides (side);

INSERT INTO transfer_parts (transfer_id, position, size, tag)
SELECT u.id, (number - 1) * u.part_size, least(u.part_size, u.size - (number - 1) * u.part_size), tag
FROM asset_uploads u, unnest(u.tags) WITH ORDINALITY AS stored (tag, number);

-- An upload keeps only what a transfer does not know.
ALTER TABLE asset_uploads
    DROP COLUMN digest, DROP COLUMN size, DROP COLUMN part_size, DROP COLUMN received, DROP COLUMN session,
    DROP COLUMN tags, DROP COLUMN progress, DROP COLUMN claim, DROP COLUMN claimed_until, DROP COLUMN author_kind,
    DROP COLUMN author_id, DROP COLUMN author_name, DROP COLUMN created_at, DROP COLUMN expires_at,
    DROP COLUMN profile, DROP COLUMN key,
    ADD CONSTRAINT asset_uploads_transfer FOREIGN KEY (workspace_id, id)
        REFERENCES transfers (workspace_id, id) ON DELETE CASCADE;

-- +goose Down

ALTER TABLE asset_uploads
    DROP CONSTRAINT asset_uploads_transfer,
    ADD COLUMN digest text, ADD COLUMN size bigint, ADD COLUMN part_size bigint,
    ADD COLUMN received bigint NOT NULL DEFAULT 0, ADD COLUMN session text,
    ADD COLUMN tags text[] NOT NULL DEFAULT '{}', ADD COLUMN progress bytea, ADD COLUMN claim uuid,
    ADD COLUMN claimed_until timestamptz, ADD COLUMN author_kind text, ADD COLUMN author_id uuid,
    ADD COLUMN author_name text, ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN expires_at timestamptz, ADD COLUMN profile text, ADD COLUMN key text;

UPDATE asset_uploads u SET digest = t.digest, size = t.size, part_size = t.part_size, received = t.received,
    session = t.session, progress = t.progress, author_kind = t.author_kind, author_id = t.author_id,
    author_name = t.author_name, created_at = t.created_at,
    expires_at = CASE WHEN t.finished_at IS NULL THEN t.expires_at ELSE now() END, profile = t.profile,
    -- An object that something else owns keeps the key it has there. Otherwise nothing is stored under this one.
    key = coalesce(t.object_key, (SELECT o.key FROM asset_objects o WHERE o.id = t.id),
        concat_ws('/', t.workspace_id::text, left(t.digest, 2), t.digest, t.id::text)),
    tags = coalesce((SELECT array_agg(p.tag ORDER BY p.position) FROM transfer_parts p WHERE p.transfer_id = t.id), '{}')
FROM transfers t WHERE t.id = u.id;

ALTER TABLE asset_uploads
    ALTER COLUMN digest SET NOT NULL, ALTER COLUMN size SET NOT NULL, ALTER COLUMN part_size SET NOT NULL,
    ALTER COLUMN author_kind SET NOT NULL, ALTER COLUMN author_id SET NOT NULL, ALTER COLUMN author_name SET NOT NULL,
    ALTER COLUMN expires_at SET NOT NULL, ALTER COLUMN profile SET NOT NULL, ALTER COLUMN key SET NOT NULL,
    ADD CHECK (digest ~ '^[0-9a-f]{64}$'), ADD CHECK (size > 0), ADD CHECK (part_size > 0),
    ADD CHECK (received >= 0 AND received <= size);

CREATE INDEX asset_uploads_author ON asset_uploads (workspace_id, author_id, id);
CREATE INDEX asset_uploads_expiry ON asset_uploads (expires_at);
CREATE UNIQUE INDEX asset_uploads_key ON asset_uploads (profile, key);

DROP TABLE transfer_relays, transfer_parts, transfer_ends, transfers;

ALTER TABLE agents DROP COLUMN capabilities;
