package fleet

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// ConfigureTarget stores a target and reconciles its instances as the context's principal. It is the work behind
// PutTarget, for callers inside the control plane.
func (handler *Handler) ConfigureTarget(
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
		id, err = handler.storeTarget(ctx, tx, workspace, application, environment, body)

		return err
	})

	if err != nil {
		return generated.Target{}, err
	}

	handler.settleTarget(ctx, id)

	return handler.readTarget(ctx, workspace, application, environment)
}
