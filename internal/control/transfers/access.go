package transfers

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

const codeForbidden = "forbidden"

// visible is true for a transfer, t, whose author is the caller, or for which the caller has the permission of every
// end. The parameters are the caller's ID, and the permissions of each role in pairs.
const visible = `(
	t.author_id = $1 OR (
		EXISTS (SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.permission IS NOT NULL)
		AND NOT EXISTS (
			SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.permission IS NOT NULL AND NOT EXISTS (
				SELECT 1 FROM grants g JOIN scopes s ON s.workspace_id = g.workspace_id AND s.id = e.scope_id
				JOIN unnest($2::text[], $3::text[]) AS allowed (permission, holder)
					ON allowed.permission = e.permission AND allowed.holder = ANY (g.authority)
				WHERE g.subject_id = $1 AND g.scope_id = ANY (s.lineage)
					AND (g.environment_id IS NULL OR g.environment_id = e.environment_id)))))`

// holders lists every pair of a permission and an element of authority that includes it.
var holders = func() [2][]string {
	var pairs [2][]string

	for _, permission := range access.Permissions("admin") {
		for _, holder := range access.Roles(permission) {
			pairs[0] = append(pairs[0], string(permission))
			pairs[1] = append(pairs[1], holder)
		}
	}

	return pairs
}()

func admit(ctx context.Context, source database.Source, workspace uuid.UUID, end *End) error {
	if end.Permission == "" {
		return nil
	}

	return access.Require(ctx, source, access.Request{
		Workspace: workspace, Permission: end.Permission, Scope: end.Scope, Environment: end.Environment,
	})
}

// authorise repeats the checks that began the transfer in the name of its author, because the grant may have ended.
func authorise(ctx context.Context, source database.Source, transfer *Transfer) error {
	const alive = `
		SELECT EXISTS (
			SELECT 1 FROM tokens WHERE id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now()))`

	if transfer.Author.Kind == access.KindToken {
		var usable bool

		if err := source.QueryRow(ctx, alive, transfer.Author.ID).Scan(&usable); err != nil {
			return fmt.Errorf("read token: %w", err)
		}

		if !usable {
			return fault.Forbidden("The token that began this transfer has been revoked or has expired.")
		}
	}

	ctx = access.Attach(ctx, transfer.Author)

	for _, end := range []*End{&transfer.Source, &transfer.Target} {
		if err := admit(ctx, source, transfer.Workspace, end); err != nil {
			return err
		}
	}

	return nil
}

// withdrawn reports whether an error of authorise means that the author has lost the permission.
func withdrawn(err error) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && (failure.Status == http.StatusForbidden || failure.Status == http.StatusNotFound)
}

// confirm authorises a request about a transfer, and cancels the transfer when its author has lost the permission. The
// error is still returned.
func (handler *Handler) confirm(ctx context.Context, transfer *Transfer) error {
	refused := authorise(ctx, handler.pool, transfer)

	if !withdrawn(refused) || transfer.Ended() || transfer.State == statePlacing {
		return refused
	}

	ctx = context.WithoutCancel(ctx)

	err := handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() || transfer.State == statePlacing {
			return nil
		}

		return revoke(ctx, tx, transfer)
	})

	return errors.Join(refused, err)
}

// revoke cancels a transfer whose author has lost the permission. Nobody asked for that, so the system did it.
func revoke(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	return finish(access.Attach(ctx, access.System), tx, transfer, stateCancelled, codeForbidden)
}

// observe returns a transfer that the caller may see.
func (handler *Handler) observe(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (*Transfer, error) {
	const statement = "SELECT EXISTS (SELECT 1 FROM transfers t WHERE t.workspace_id = $4 AND t.id = $5 AND " + visible + ")"

	if err := handler.enter(ctx, workspace); err != nil {
		return nil, err
	}

	var seen bool

	row := handler.pool.QueryRow(ctx, statement, access.Current(ctx).ID, holders[0], holders[1], workspace, id)

	if err := row.Scan(&seen); err != nil {
		return nil, fmt.Errorf("read visibility of transfer: %w", err)
	}

	if !seen {
		return nil, fault.Missing("transfer")
	}

	return find(ctx, handler.pool, workspace, id, false)
}

// possess returns a transfer that the caller began. Nobody else can send its content.
func (handler *Handler) possess(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (*Transfer, error) {
	found, err := find(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return nil, err
	}

	if found.Author.ID != access.Current(ctx).ID {
		return nil, fault.Missing("transfer")
	}

	return found, nil
}

// enter requires any grant in the workspace.
func (handler *Handler) enter(ctx context.Context, workspace uuid.UUID) error {
	const statement = "SELECT EXISTS (SELECT 1 FROM grants WHERE workspace_id = $1 AND subject_id = $2)"

	var member bool

	if err := handler.pool.QueryRow(ctx, statement, workspace, access.Current(ctx).ID).Scan(&member); err != nil {
		return fmt.Errorf("read grants: %w", err)
	}

	if !member {
		return fault.Missing("workspace")
	}

	return nil
}

// ended explains why a finished or paused transfer accepts nothing, and returns nil for any other.
func ended(transfer *Transfer) error {
	if transfer.State == statePaused {
		return fault.Conflict("transfer_paused", "The transfer is paused. Resume it first.")
	}

	if !transfer.Ended() {
		return nil
	}

	details := map[string]any{"state": transfer.State}

	if transfer.Code != nil {
		details["code"] = *transfer.Code
	}

	return fault.Conflict("transfer_ended", "The transfer has already ended.").Detailed(details)
}
