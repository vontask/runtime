package configuration

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Review is what publishing a draft now would do, and what would stop it besides permissions and approvals.
type Review struct {
	Publication

	Conflicts []generated.Conflict

	Violations []generated.Violation
}

// ReviewDraft measures an unpublished draft that the current principal may read. It needs no permission to publish.
func (handler *Handler) ReviewDraft(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (Review, error) {
	var review Review

	err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) error {
		changes, err := openChanges(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		review.Conflicts, err = findConflicts(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		measured, err := measureImpact(ctx, tx, workspace, changes)

		if err != nil {
			return err
		}

		moved, err := traceMoves(ctx, tx, workspace, id, changes, measured)

		if err != nil {
			return err
		}

		review.Conflicts = append(review.Conflicts, moved...)

		review.Violations = slices.DeleteFunc(measured.violations, func(violation generated.Violation) bool {
			return !violation.Introduced
		})

		obstacles, err := traceConversions(ctx, tx, measured.snapshot, changes)

		if err != nil {
			return err
		}

		undecided, err := handler.traceCredentials(ctx, tx, workspace, changes)

		if err != nil {
			return err
		}

		review.Violations = slices.Concat(review.Violations, obstacles, undecided)

		validated := proposal{changes: changes, impact: measured}

		review.Publication, err = validated.describePublication(Request{Workspace: workspace, Draft: id})

		return err
	})

	return review, err
}

// SubmitDraft closes an open draft to edits while it is under review. The caller records why.
func (handler *Handler) SubmitDraft(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const statement = "UPDATE drafts SET state = 'submitted' WHERE id = $1"

	draft, err := lockDraft(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if err := requireChanges(ctx, tx, workspace, id, access.ConfigWrite); err != nil {
		return err
	}

	if draft.State != generated.Open {
		return closedDraft()
	}

	if draft.ChangeCount == 0 {
		return fault.Unprocessable("empty_draft", "This draft has no changes to submit.")
	}

	if _, err := tx.Exec(ctx, statement, id); err != nil {
		return fmt.Errorf("submit draft: %w", err)
	}

	return nil
}

// ReopenDraft returns a submitted draft to its author. The caller has authorised it. One of Loop's ends instead, because
// Loop composes another from what is still changed.
func (handler *Handler) ReopenDraft(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const statement = `
		UPDATE drafts SET state = CASE WHEN loop_application_id IS NULL THEN 'open' ELSE 'discarded' END
		WHERE workspace_id = $1 AND id = $2 AND state = 'submitted'`

	if _, err := tx.Exec(ctx, statement, workspace, id); err != nil {
		return fmt.Errorf("reopen draft: %w", err)
	}

	return nil
}
