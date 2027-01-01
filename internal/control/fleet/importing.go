package fleet

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// ImportTarget creates a target for an imported server and reconciles its instances as the context's principal. A
// target that exists already keeps its replicas, labels, and rollout settings.
func (handler *Handler) ImportTarget(
	ctx context.Context,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	body generated.TargetPut,
) (generated.Target, error) {
	if body.Labels == nil {
		empty := map[string]string{}
		body.Labels = &empty
	}

	if err := CheckLabels(*body.Labels); err != nil {
		return generated.Target{}, err
	}

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		const known = `
			SELECT provider, replicas, labels, max_unavailable FROM targets
			WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3`

		var provider string
		var replicas, allowance int
		var labels map[string]string

		err = tx.QueryRow(ctx, known, workspace, application, environment).Scan(
			&provider, &replicas, &labels, &allowance,
		)

		// Replicas and labels belong to the operators once the target exists, so a repeated import keeps them.
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return fmt.Errorf("find target: %w", err)
		case provider == body.Provider:
			return nil
		default:
			body.Replicas, body.Labels, body.MaxUnavailable = replicas, &labels, &allowance
		}

		id, err = handler.storeTarget(ctx, tx, workspace, application, environment, body)

		return err
	})

	if err != nil {
		return generated.Target{}, err
	}

	if id != uuid.Nil {
		handler.settleTarget(ctx, id)
	}

	return handler.readTarget(ctx, workspace, application, environment)
}
