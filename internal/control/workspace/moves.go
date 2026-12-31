package workspace

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (handler *Handler) PreviewMove(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
	params generated.PreviewMoveParams,
) {
	position, err := httpapi.Position[configuration.PreviewPosition](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var movement configuration.Movement

	relocation := configuration.Relocation{Workspace: workspaceID, Scope: scopeID, Parent: params.ParentID}

	err = handler.examineMove(r.Context(), relocation, func(ctx context.Context, tx pgx.Tx) (err error) {
		movement, err = configuration.MeasureMove(ctx, tx, relocation)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	preview := generated.Preview{
		Items: movement.Items, Violations: movement.Violations, Conflicts: []generated.Conflict{},
	}

	configuration.RespondPreview(w, r, preview, position, httpapi.Limit(params.Limit))
}

func (handler *Handler) DiffMove(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
	params generated.DiffMoveParams,
) {
	var difference generated.Diff

	relocation := configuration.Relocation{Workspace: workspaceID, Scope: scopeID, Parent: params.ParentID}

	err := handler.examineMove(r.Context(), relocation, func(ctx context.Context, tx pgx.Tx) error {
		err := configuration.RequireApplication(ctx, tx, access.Request{
			Workspace:   workspaceID,
			Permission:  access.ConfigRead,
			Scope:       params.ApplicationID,
			Environment: &params.EnvironmentID,
		})

		if err != nil {
			return err
		}

		difference, err = configuration.CompareMove(ctx, tx, relocation, params.ApplicationID, params.EnvironmentID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, difference)
}

// examineMove lets work read what a possible move would do, for a caller who may read both places.
func (handler *Handler) examineMove(
	ctx context.Context,
	relocation configuration.Relocation,
	work func(context.Context, pgx.Tx) error,
) error {
	return configuration.ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) error {
		for _, scope := range []uuid.UUID{relocation.Scope, relocation.Parent} {
			if err := requireScope(ctx, tx, relocation.Workspace, scope, access.ConfigRead); err != nil {
				return err
			}
		}

		current, err := readScope(ctx, tx, relocation.Workspace, relocation.Scope)

		if err != nil {
			return err
		}

		if _, err := placeScope(ctx, tx, relocation.Workspace, current, relocation.Parent); err != nil {
			return err
		}

		return work(ctx, tx)
	})
}

// MoveScope moves a scope as the context's principal. It fails when the scope already has that parent.
func (handler *Handler) MoveScope(ctx context.Context, workspace uuid.UUID, scope uuid.UUID, parent uuid.UUID) error {
	return configuration.Retry(func() error {
		movement, err := handler.planMove(ctx, workspace, scope, parent)

		if err != nil {
			return err
		}

		if movement == nil {
			return fault.Unprocessable("nothing_to_change", "The scope already belongs to this parent.")
		}

		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			_, err := handler.applyUpdate(ctx, tx, workspace, scope, generated.ScopeUpdate{ParentID: &parent}, movement)

			return err
		})
	})
}

// planMove validates a move without holding a lock, because resolving a large subtree takes a while. The result is nil
// when the scope already has that parent.
func (handler *Handler) planMove(
	ctx context.Context,
	workspace uuid.UUID,
	scope uuid.UUID,
	parent uuid.UUID,
) (*configuration.Movement, error) {
	var planned *configuration.Movement

	err := configuration.ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := requireScope(ctx, tx, workspace, scope, access.ScopeManage); err != nil {
			return err
		}

		current, err := readScope(ctx, tx, workspace, scope)

		if err != nil {
			return err
		}

		if current.ParentID != nil && *current.ParentID == parent {
			return nil
		}

		if _, err := admitMove(ctx, tx, workspace, current, parent); err != nil {
			return err
		}

		relocation := configuration.Relocation{Workspace: workspace, Scope: scope, Parent: parent}
		movement, err := configuration.MeasureMove(ctx, tx, relocation)

		if err != nil {
			return err
		}

		planned = &movement

		return movement.RefuseIntroduced()
	})

	return planned, err
}

// admitMove needs permission at both parents: descendants stop inheriting from one and start inheriting from the other.
// It also needs permission to publish what moves, in every environment. It returns the new parent.
func admitMove(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	current scopeRecord,
	parent uuid.UUID,
) (scopeRecord, error) {
	if current.ParentID == nil {
		return scopeRecord{}, refuseRoot()
	}

	for _, scope := range []uuid.UUID{*current.ParentID, parent} {
		if err := requireScope(ctx, tx, workspace, scope, access.ScopeManage); err != nil {
			return scopeRecord{}, err
		}
	}

	if err := requireScope(ctx, tx, workspace, current.ID, access.ConfigPublish); err != nil {
		return scopeRecord{}, err
	}

	return placeScope(ctx, tx, workspace, current, parent)
}

// placeScope returns the new parent if the tree allows the move.
func placeScope(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	current scopeRecord,
	parent uuid.UUID,
) (scopeRecord, error) {
	const measureTree = "SELECT max(cardinality(lineage)) FROM scopes WHERE workspace_id = $1 AND $2 = ANY (lineage)"

	if current.ParentID == nil {
		return scopeRecord{}, refuseRoot()
	}

	parentScope, err := readParent(ctx, tx, workspace, parent)

	if err != nil {
		return scopeRecord{}, err
	}

	if slices.Contains(parentScope.lineage, current.ID) {
		return scopeRecord{}, fault.Conflict("scope_cycle", "A scope cannot move beneath itself.")
	}

	var deepest int

	if err := tx.QueryRow(ctx, measureTree, workspace, current.ID).Scan(&deepest); err != nil {
		return scopeRecord{}, fmt.Errorf("measure scope tree: %w", err)
	}

	if len(parentScope.lineage)+deepest-len(current.lineage)+1 > depthLimit {
		return scopeRecord{}, exceedDepth()
	}

	return parentScope, nil
}

// requireScope rejects a zero ID, which would otherwise mean the root.
func requireScope(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	permission access.Permission,
) error {
	if scope == uuid.Nil {
		return fault.Missing("scope")
	}

	return access.Require(ctx, tx, access.Request{Workspace: workspace, Permission: permission, Scope: scope})
}

func refuseRoot() error {
	return fault.Conflict("root_scope", "The root scope cannot be renamed or moved.")
}
