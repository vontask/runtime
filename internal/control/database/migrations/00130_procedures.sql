-- +goose Up

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'reinstall', 'takeover', 'remove', 'erase'));

-- Which volume a takeover gives to the instance, in the form that the agent receives.
ALTER TABLE operations ADD COLUMN takeover jsonb,
    ADD CONSTRAINT operations_takeover_check CHECK ((kind = 'takeover') = (takeover IS NOT NULL));

-- +goose Down

DELETE FROM operations WHERE kind IN ('reinstall', 'takeover');

ALTER TABLE operations DROP COLUMN takeover;

ALTER TABLE operations DROP CONSTRAINT operations_kind_check;
ALTER TABLE operations ADD CONSTRAINT operations_kind_check
    CHECK (kind IN ('deploy', 'start', 'stop', 'restart', 'remove', 'erase'));
