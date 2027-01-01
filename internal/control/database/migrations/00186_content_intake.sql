-- +goose Up

-- The places whose value somebody allowed to stay readable although it looks like a credential. An ID stands for a place
-- in the content of its own row and says nothing about the value.
ALTER TABLE draft_changes ADD COLUMN allowed text[] NOT NULL DEFAULT '{}';
ALTER TABLE entry_versions ADD COLUMN allowed text[] NOT NULL DEFAULT '{}';
ALTER TABLE template_versions ADD COLUMN allowed text[] NOT NULL DEFAULT '{}';

-- Versions from before examinations existed have no examination and stay usable.
ALTER TABLE asset_versions
    ADD COLUMN examination text CHECK (examination IN ('pending', 'clear', 'held', 'allowed')),
    ADD COLUMN findings json,
    -- The IDs of findings that somebody allowed.
    ADD COLUMN allowed text[] NOT NULL DEFAULT '{}',
    ADD COLUMN partial boolean NOT NULL DEFAULT false,
    -- A server that examines the version, or waits after a failure, keeps others away until then.
    ADD COLUMN examined_after timestamptz;

CREATE INDEX asset_versions_pending ON asset_versions (examined_after) WHERE examination = 'pending';

-- +goose Down

DROP INDEX asset_versions_pending;

ALTER TABLE asset_versions
    DROP COLUMN examined_after,
    DROP COLUMN partial,
    DROP COLUMN allowed,
    DROP COLUMN findings,
    DROP COLUMN examination;

ALTER TABLE template_versions DROP COLUMN allowed;
ALTER TABLE entry_versions DROP COLUMN allowed;
ALTER TABLE draft_changes DROP COLUMN allowed;
