package governance

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// ProposeDraft opens a proposal for a draft as the context's principal and returns its ID.
func (handler *Handler) ProposeDraft(
	ctx context.Context,
	workspace uuid.UUID,
	draft uuid.UUID,
	reason string,
) (uuid.UUID, error) {
	return handler.submitProposal(ctx, workspace, generated.ProposalCreate{DraftID: &draft, Reason: reason})
}

// ExtendProposal announces that Loop changed a draft under review. Earlier approvals name the former content, so they no
// longer count.
func (handler *Handler) ExtendProposal(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, draft uuid.UUID) error {
	extended, err := lockLive(ctx, tx, workspace, draft)

	if err != nil || extended.proposal == uuid.Nil {
		return err
	}

	record := extended.auditRecord(noticeProposal)

	return events.Append(ctx, tx, events.Event{
		Workspace:   workspace,
		Type:        noticeProposal,
		Resource:    record.Resource,
		Scope:       record.Scope,
		Environment: record.Environment,
	})
}

// RetractProposal cancels Loop's own proposal once nothing in it is wanted any more. Its draft ends with it.
func (handler *Handler) RetractProposal(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	draft uuid.UUID,
	comment string,
) error {
	const finish = "UPDATE proposals SET state = 'cancelled', closed_at = now() WHERE id = $1"

	ctx = access.Attach(ctx, configuration.Loop)
	closed, err := lockLive(ctx, tx, workspace, draft)

	if err != nil || closed.proposal == uuid.Nil {
		return err
	}

	if _, err := tx.Exec(ctx, finish, closed.proposal); err != nil {
		return fmt.Errorf("cancel proposal: %w", err)
	}

	if err := handler.drafts.ReopenDraft(ctx, tx, workspace, draft); err != nil {
		return err
	}

	if _, err := storeDecision(ctx, tx, closed, generated.DecisionCancelled, comment, nil); err != nil {
		return err
	}

	return audit.Write(ctx, tx, closed.auditRecord("proposal.cancelled"))
}

// lockLive locks the open proposal of a draft that Loop wrote. The result has no proposal when there is none.
func lockLive(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, draft uuid.UUID) (matter, error) {
	const find = `
		SELECT p.id FROM proposals p JOIN drafts d ON d.id = p.draft_id
		WHERE p.workspace_id = $1 AND p.draft_id = $2 AND p.state = 'open' AND d.loop_application_id IS NOT NULL`

	found := matter{workspace: workspace}
	err := tx.QueryRow(ctx, find, workspace, draft).Scan(&found.proposal)

	if errors.Is(err, pgx.ErrNoRows) {
		return found, nil
	}

	if err != nil {
		return found, fmt.Errorf("read proposal of draft: %w", err)
	}

	if err := lockProposal(ctx, tx, found); err != nil {
		return found, err
	}

	found.places, err = readPlaces(ctx, tx, found)

	return found, err
}
