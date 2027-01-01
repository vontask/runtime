package fleet

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// deviationColumn explains why instance i runs a release that is not wanted. The latest deployment that succeeded there
// decides, whether Runtime recorded its result or only the evidence of its agent.
const deviationColumn = `
	CASE WHEN o.release_id IS DISTINCT FROM i.desired_release_id AND o.release_id IS NOT NULL THEN (
		SELECT CASE WHEN late.state IN ('failed', 'cancelled') AND late.release_id = o.release_id THEN
			jsonb_strip_nulls(jsonb_build_object('releaseId', late.release_id, 'operationId', late.id,
				'deploymentId', late.deployment_id, 'state', late.state, 'code', late.code)) END
		FROM operations late
		WHERE late.instance_id = i.id AND late.kind = 'deploy' AND (late.state = 'succeeded' OR EXISTS (
			SELECT 1 FROM operation_attempts tried WHERE tried.operation_id = late.id AND tried.state = 'expired'
				AND tried.evidence_status = 'succeeded'))
		ORDER BY late.created_at DESC, late.id DESC LIMIT 1) END`

// attest keeps what the journal says about an attempt that has not ended with a result. The first outcome is final.
func (intake *intake) attest(ctx context.Context, record protocol.Record, operation uuid.UUID) error {
	const store = `
		UPDATE operation_attempts SET evidence_phase = $4, evidence_status = $5, evidence_code = $6, evidence_at = $7
		WHERE operation_id = $1 AND attempt = $2 AND agent_id = $3 AND state IN ('leased', 'expired')
			AND evidence_phase IS DISTINCT FROM 'ended'
		RETURNING state = 'expired'`

	if operation == uuid.Nil || record.Attempt < 1 || !strings.HasPrefix(record.Action, protocol.ActionOperation) {
		return nil
	}

	var status *string

	if record.Phase == protocol.PhaseEnded {
		status = optionalText(string(record.Outcome))
	}

	var expired bool

	err := intake.tx.QueryRow(
		ctx, store, operation, record.Attempt, intake.caller.id, record.Phase, status,
		optionalText(checkCode(record.Code)), intake.now,
	).Scan(&expired)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("store attempt evidence: %w", err)
	}

	if !expired {
		return nil
	}

	if err := announceOperation(ctx, intake.tx, operation); err != nil {
		return err
	}

	return reportContradiction(ctx, intake.tx, operation)
}

// reportContradiction asks for attention when an operation ended without success although its agent finished it. Both
// the evidence and the end of the operation can come last, so each calls it after storing its part.
func reportContradiction(ctx context.Context, tx pgx.Tx, operation uuid.UUID) error {
	const find = `
		SELECT o.workspace_id, i.application_id, i.environment_id, i.id, o.kind, o.state, coalesce(o.code, ''),
			o.release_id, o.deployment_id, a.agent_id, a.attempt
		FROM operations o JOIN instances i ON i.id = o.instance_id
		JOIN operation_attempts a ON a.operation_id = o.id AND a.state = 'expired' AND a.evidence_status = 'succeeded'
		WHERE o.id = $1 AND o.state IN ('failed', 'cancelled') ORDER BY a.attempt DESC LIMIT 1`

	var about ending
	var state, code string
	var attempt int

	err := tx.QueryRow(ctx, find, operation).Scan(
		&about.workspace,
		&about.application,
		&about.environment,
		&about.instance,
		&about.kind,
		&state,
		&code,
		&about.release,
		&about.deployment,
		&about.agent,
		&attempt,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("compare operation with evidence: %w", err)
	}

	record := audit.Record{
		Workspace:   about.workspace,
		Action:      "operation.contradicted",
		Kind:        "operation",
		Resource:    operation,
		Scope:       about.application,
		Environment: &about.environment,
		Outcome:     audit.Failed,
		Code:        checkCode(code),
		Operation:   operation,
		Reporter:    about.agent,
		Details: map[string]any{
			"kind":         about.kind,
			"status":       state,
			"reported":     protocol.StatusSucceeded,
			"attempt":      attempt,
			"instanceId":   about.instance,
			"deploymentId": about.deployment,
		},
	}

	if about.release != nil {
		record.Release = *about.release
	}

	// Runtime compared the two. Neither the agent nor whoever ended the operation did.
	if err := audit.Write(access.Attach(ctx, access.System), tx, record); err != nil {
		return err
	}

	return events.Append(ctx, tx, events.Event{
		Workspace:   about.workspace,
		Type:        "attention.raised",
		Resource:    operation,
		Scope:       about.application,
		Environment: &about.environment,
	})
}

// describeEvidence returns nil while the attempt can still end with a result, which says more.
func describeEvidence(attempt generated.OperationAttempt, found generated.AttemptEvidence) *generated.AttemptEvidence {
	if attempt.State != generated.OperationAttemptStateExpired || found.Phase == "" {
		return nil
	}

	return &found
}
