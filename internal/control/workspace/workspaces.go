// Package workspace owns workspaces, their environments, and the scope tree.
package workspace

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/membership"
)

// Handler serves workspaces, environments, and scopes.
type Handler struct {
	pool *pgxpool.Pool

	gate access.Gate

	fleet Fleet
}

// NewHandler takes the gate that moving and archiving a scope must pass.
func NewHandler(pool *pgxpool.Pool, gate access.Gate, fleet Fleet) *Handler {
	return &Handler{pool: pool, gate: gate, fleet: fleet}
}

const workspaceColumns = "w.id, w.slug, w.name, w.root_scope_id, w.revision, w.created_at"

func (handler *Handler) ListWorkspaces(
	w http.ResponseWriter,
	r *http.Request,
	params generated.ListWorkspacesParams,
) {
	const statement = `
		SELECT ` + workspaceColumns + ` FROM workspaces w
		WHERE (EXISTS (SELECT 1 FROM grants g WHERE g.workspace_id = w.id AND g.subject_id = $1)
				OR EXISTS (SELECT 1 FROM instance_grants g WHERE g.workspace_id = w.id AND g.subject_id = $1))
			AND ($2::uuid IS NULL OR w.id > $2)
			AND ($4::uuid IS NULL OR w.id = $4)
		ORDER BY w.id LIMIT $3`

	ctx := r.Context()

	var activation *uuid.UUID

	if current := access.Current(ctx); current.Kind == access.KindPlugin {
		workspace := current.Workspace
		activation = &workspace
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(ctx, statement, access.Subject(ctx), after, limit+1, activation)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list workspaces: %w", err))

		return
	}

	workspaces, err := pgx.CollectRows(rows, scanWorkspace)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list workspaces: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(workspaces, limit, func(workspace generated.Workspace) uuid.UUID {
		return workspace.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WorkspacePage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateWorkspace(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if !access.Current(ctx).Administrator {
		httpapi.Fail(w, r, fault.Forbidden("Only an installation administrator can create workspaces."))

		return
	}

	var body generated.WorkspaceCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var workspace generated.Workspace

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		workspace, err = createWorkspace(ctx, tx, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, workspace)
}

func createWorkspace(ctx context.Context, tx pgx.Tx, body generated.WorkspaceCreate) (generated.Workspace, error) {
	const insertWorkspace = `
		INSERT INTO workspaces AS w (id, slug, name, root_scope_id) VALUES ($1, $2, $3, $4)
		RETURNING ` + workspaceColumns

	const insertRoot = `
		INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
		VALUES ($1, $2, 'root', '', $3, ARRAY[$1::uuid])`

	workspaceID, err := uuid.NewV7()

	if err != nil {
		return generated.Workspace{}, fmt.Errorf("create workspace ID: %w", err)
	}

	rootID, err := uuid.NewV7()

	if err != nil {
		return generated.Workspace{}, fmt.Errorf("create scope ID: %w", err)
	}

	rows, err := tx.Query(ctx, insertWorkspace, workspaceID, body.Slug, body.Name, rootID)

	if err != nil {
		return generated.Workspace{}, fmt.Errorf("create workspace: %w", err)
	}

	workspace, err := pgx.CollectExactlyOneRow(rows, scanWorkspace)

	if err != nil {
		return generated.Workspace{}, translateSlug(err, "create workspace")
	}

	if _, err := tx.Exec(ctx, insertRoot, rootID, workspaceID, body.Name); err != nil {
		return generated.Workspace{}, fmt.Errorf("create root scope: %w", err)
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace: workspaceID,
		Action:    "workspace.created",
		Kind:      "workspace",
		Resource:  workspaceID,
		Details:   map[string]any{"slug": body.Slug, "name": body.Name},
	})

	if err != nil {
		return generated.Workspace{}, err
	}

	creator := access.Current(ctx)

	if _, err := membership.Join(ctx, tx, workspaceID, generated.User{ID: creator.ID, Name: creator.Name}); err != nil {
		return generated.Workspace{}, err
	}

	_, err = membership.Award(ctx, tx, workspaceID, generated.Grant{
		Subject: generated.Subject{Kind: access.KindUser, ID: creator.ID},
		Role:    generated.Admin,
		ScopeID: rootID,
	})

	return workspace, err
}

func (handler *Handler) GetWorkspace(w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID) {
	const statement = "SELECT " + workspaceColumns + " FROM workspaces w WHERE w.id = $1"

	ctx := r.Context()

	if err := access.Enter(ctx, handler.pool, workspaceID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, statement, workspaceID)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read workspace: %w", err))

		return
	}

	workspace, err := pgx.CollectExactlyOneRow(rows, scanWorkspace)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read workspace: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, workspace)
}

func (handler *Handler) UpdateWorkspace(w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID) {
	const statement = `
		UPDATE workspaces w SET slug = coalesce($2, w.slug), name = coalesce($3, w.name)
		WHERE w.id = $1 RETURNING ` + workspaceColumns

	ctx := r.Context()

	var body generated.WorkspaceUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var workspace generated.Workspace

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspaceID, Permission: access.WorkspaceManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, statement, workspaceID, body.Slug, body.Name)

		if err != nil {
			return fmt.Errorf("rename workspace: %w", err)
		}

		workspace, err = pgx.CollectExactlyOneRow(rows, scanWorkspace)

		if err != nil {
			return translateSlug(err, "rename workspace")
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID,
			Action:    "workspace.updated",
			Kind:      "workspace",
			Resource:  workspaceID,
			Details:   map[string]any{"slug": workspace.Slug, "name": workspace.Name},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, workspace)
}

func scanWorkspace(row pgx.CollectableRow) (generated.Workspace, error) {
	var workspace generated.Workspace

	err := row.Scan(
		&workspace.ID,
		&workspace.Slug,
		&workspace.Name,
		&workspace.RootScopeID,
		&workspace.Revision,
		&workspace.CreatedAt,
	)

	return workspace, err
}

// translateSlug turns a violated slug constraint into slug_taken and adds the action to any other error.
func translateSlug(err error, action string) error {
	switch database.Constraint(err) {
	case "workspaces_slug_key", "environments_workspace_id_slug_key", "scopes_slug":
		return fault.Conflict("slug_taken", "This slug is already in use here.")
	}

	return fmt.Errorf("%s: %w", action, err)
}
