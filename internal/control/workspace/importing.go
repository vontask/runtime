package workspace

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// AddScope creates a child scope as the context's principal, for callers inside the control plane.
func (handler *Handler) AddScope(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.ScopeCreate,
) (generated.Scope, error) {
	var created generated.Scope

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = createScope(ctx, tx, workspace, body)

		return err
	})

	return created, err
}
