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

	var draft generated.Draft

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		draft, err = handler.DraftChanges(ctx, tx, workspace, title, changes, func(_ int, err error) error {
			return err
		})

		return err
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

// DraftChanges creates a draft with the changes as the current principal. Refuse decides about a change that cannot be
// used. The draft goes on without the change when it returns nil.
func (handler *Handler) DraftChanges(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	title string,
	changes []generated.ChangePut,
	refuse func(position int, err error) error,
) (generated.Draft, error) {
	if err := checkText("title", title); err != nil {
		return generated.Draft{}, err
	}

	draft, err := startDraft(ctx, tx, workspace, title)

	if err != nil {
		return draft, err
	}

	if err := recordDraft(ctx, tx, workspace, draft.ID, "draft.created", nil); err != nil {
		return draft, err
	}

	for position, body := range changes {
		// A savepoint takes back what a refused change may already have written.
		err := pgx.BeginFunc(ctx, tx, func(nested pgx.Tx) error {
			_, err := handler.putChange(ctx, nested, workspace, draft.ID, body)

			return err
		})

		if err == nil {
			continue
		}

		if err := refuse(position, err); err != nil {
			return draft, err
		}
	}

	return draft, nil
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
