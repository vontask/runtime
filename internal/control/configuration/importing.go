package configuration

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// PublishChanges creates a draft with the changes, publishes it as the current principal, and returns the revision.
// Nothing is stored when adding or publishing fails.
func (handler *Handler) PublishChanges(
	ctx context.Context,
	workspace uuid.UUID,
	title string,
	changes []generated.ChangePut,
) (generated.Revision, error) {
	if len(changes) == 0 {
		return generated.Revision{}, fault.Invalid("At least one change is required.")
	}

	if err := checkText("title", title); err != nil {
		return generated.Revision{}, err
	}

	var draft generated.Draft

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var err error

		draft, err = startDraft(ctx, tx, workspace, title)

		if err != nil {
			return err
		}

		if err := recordDraft(ctx, tx, workspace, draft.ID, "draft.created", nil); err != nil {
			return err
		}

		for _, body := range changes {
			if _, err := handler.putChange(ctx, tx, workspace, draft.ID, body); err != nil {
				return err
			}
		}

		return nil
	})

	if err != nil {
		return generated.Revision{}, err
	}

	message := title

	revision, err := handler.Publish(ctx, Request{
		Workspace: workspace, Draft: draft.ID, Origin: OriginSystem, Message: &message,
	})

	if err != nil {
		if discardErr := handler.discardImportDraft(ctx, workspace, draft.ID); discardErr != nil {
			return generated.Revision{}, errors.Join(err, fmt.Errorf("discard draft: %w", discardErr))
		}

		return generated.Revision{}, err
	}

	return revision, nil
}

func (handler *Handler) discardImportDraft(ctx context.Context, workspace uuid.UUID, id uuid.UUID) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		draft, err := lockDraft(ctx, tx, workspace, id)

		if err != nil || draft.State != generated.Open {
			return err
		}

		if _, err := tx.Exec(ctx, "UPDATE drafts SET state = 'discarded', updated_at = now() WHERE id = $1", id); err != nil {
			return fmt.Errorf("discard draft: %w", err)
		}

		return recordDraft(ctx, tx, workspace, id, "draft.discarded", nil)
	})
}
