package governance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Types of the events that tell a reviewer outside Runtime to look. They only announce: whether an approval is missing
// is always calculated again when somebody reads or carries out the matter. A held deployment has deployment.held.
const (
	noticeRequired = "proposal.approval_required"

	noticeProposal = "proposal.approvals_changed"

	noticeDeployment = "deployment.approvals_changed"
)

// demandChange reports whether carrying out an administrative change takes an approval.
func (handler *Handler) demandChange(ctx context.Context, change access.Change) (bool, error) {
	return handler.demandPolicies(ctx, func(tx pgx.Tx) ([]policy, error) {
		return ruleChange(ctx, tx, change)
	})
}

// demandReview reports whether publishing the draft takes an approval. It measures the draft only in a workspace that
// has publication policies. A draft that cannot be measured counts, so that somebody looks at it.
func (handler *Handler) demandReview(ctx context.Context, workspace uuid.UUID, draft uuid.UUID) (bool, error) {
	book, err := loadRules(ctx, handler.pool, workspace, nil, generated.PolicyPublication)

	if err != nil || len(book.policies) == 0 {
		return false, err
	}

	var demanded bool

	review, err := handler.drafts.ReviewDraft(ctx, workspace, draft)

	if err == nil {
		demanded, err = handler.demandPolicies(ctx, func(tx pgx.Tx) ([]policy, error) {
			return rulePublication(ctx, tx, review.Publication)
		})
	}

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		return true, nil
	}

	return demanded, err
}

func (handler *Handler) demandPolicies(
	ctx context.Context,
	judge func(tx pgx.Tx) ([]policy, error),
) (bool, error) {
	var policies []policy

	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	err := pgx.BeginTxFunc(ctx, handler.pool, options, func(tx pgx.Tx) (err error) {
		policies, err = judge(tx)

		return err
	})

	return demandsApproval(policies), err
}

// announceDemand tells reviewers that a submitted proposal waits for them.
func announceDemand(ctx context.Context, tx pgx.Tx, matter matter) error {
	record := matter.auditRecord(noticeRequired)

	return events.Append(ctx, tx, events.Event{
		Workspace:   record.Workspace,
		Type:        noticeRequired,
		Resource:    record.Resource,
		Scope:       record.Scope,
		Environment: record.Environment,
	})
}

// announceLapses names every other open proposal and waiting deployment whose approvals may no longer count after what
// this transaction does. A publication changes only the impact of proposals.
func announceLapses(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, carried uuid.UUID, everything bool) error {
	const statement = `
		SELECT $3::text, p.id, p.scope_id, p.environment_id FROM proposals p
		WHERE p.workspace_id = $1 AND p.state = 'open' AND p.id <> $2
			AND EXISTS (SELECT 1 FROM decisions d WHERE d.proposal_id = p.id AND d.action = 'approved')
		UNION ALL
		SELECT $4::text, w.id, w.application_id, w.environment_id FROM deployments w
		WHERE $5 AND w.workspace_id = $1 AND w.state = 'awaiting_approval'
			AND EXISTS (SELECT 1 FROM decisions d WHERE d.deployment_id = w.id AND d.action = 'approved')`

	rows, err := tx.Query(ctx, statement, workspace, carried, noticeProposal, noticeDeployment, everything)

	if err != nil {
		return fmt.Errorf("find lapsed approvals: %w", err)
	}

	lapses, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (events.Event, error) {
		var scope *uuid.UUID

		lapse := events.Event{Workspace: workspace}
		err := row.Scan(&lapse.Type, &lapse.Resource, &scope, &lapse.Environment)

		if scope != nil {
			lapse.Scope = *scope
		}

		return lapse, err
	})

	if err != nil {
		return fmt.Errorf("find lapsed approvals: %w", err)
	}

	for _, lapse := range lapses {
		if err := events.Append(ctx, tx, lapse); err != nil {
			return err
		}
	}

	return nil
}

// affectsReview reports whether a change can alter which approvals are needed or who may give them.
func affectsReview(change access.Change) bool {
	family, _, _ := strings.Cut(change.Action, ".")

	switch family {
	case "policy", "grant", "member", "role", "group_mapping", "scope":
		return true
	default:
		return false
	}
}
