-- +goose Up

-- What an agent's journal says about an attempt whose result came too late to count.
ALTER TABLE operation_attempts
    ADD COLUMN evidence_phase text CHECK (evidence_phase IN ('announced', 'ended')),
    ADD COLUMN evidence_status text CHECK (evidence_status IN ('succeeded', 'failed', 'cancelled')),
    ADD COLUMN evidence_code text,
    ADD COLUMN evidence_at timestamptz,
    ADD CONSTRAINT operation_attempts_evidence CHECK (
        (evidence_phase IS NULL) = (evidence_at IS NULL)
        AND (evidence_phase IS NOT DISTINCT FROM 'ended') = (evidence_status IS NOT NULL));

-- +goose Down

ALTER TABLE operation_attempts
    DROP CONSTRAINT operation_attempts_evidence,
    DROP COLUMN evidence_at,
    DROP COLUMN evidence_code,
    DROP COLUMN evidence_status,
    DROP COLUMN evidence_phase;
