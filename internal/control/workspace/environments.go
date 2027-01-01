package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/quotas"
)

const environmentColumns = "e.id, e.slug, e.name, e.created_at, e.archived_at"

// ListEnvironments returns every environment to anyone with a grant, because names are needed to explain a limited one.
func (handler *Handler) ListEnvironments(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListEnvironmentsParams,
) {
	const statement = `
		SELECT ` + environmentColumns + ` FROM environments e
		WHERE e.workspace_id = $1 AND ($2::uuid IS NULL OR e.id > $2) AND ($3 OR e.archived_at IS NULL)
		ORDER BY e.id LIMIT $4`

	ctx := r.Context()

	if err := access.Enter(ctx, handler.pool, workspaceID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	archived := params.Archived != nil && *params.Archived

	rows, err := handler.pool.Query(ctx, statement, workspaceID, after, archived, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list environments: %w", err))

		return
	}

	environments, err := pgx.CollectRows(rows, scanEnvironment)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list environments: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(environments, limit, func(environment generated.Environment) uuid.UUID {
		return environment.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.EnvironmentPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateEnvironment(w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.EnvironmentCreate
	var environment generated.Environment

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		environment, err = handler.AddEnvironment(ctx, tx, workspaceID, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, environment)
}

// AddEnvironment creates an environment as the context's principal.
func (handler *Handler) AddEnvironment(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.EnvironmentCreate,
) (generated.Environment, error) {
	const statement = `
		INSERT INTO environments AS e (id, workspace_id, slug, name, creator_kind, creator_id)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING ` + environmentColumns

	var root uuid.UUID
	var empty generated.Environment

	request := access.Request{Workspace: workspace, Permission: access.EnvironmentManage}

	if err := access.Require(ctx, tx, request); err != nil {
		return empty, err
	}

	err := tx.QueryRow(ctx, "SELECT id FROM scopes WHERE workspace_id = $1 AND kind = 'root'", workspace).Scan(&root)

	if err != nil {
		return empty, fmt.Errorf("read root scope: %w", err)
	}

	if err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: workspace, Resource: quotas.ResourceEnvironments, Scope: root, Amount: 1,
	}); err != nil {
		return empty, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return empty, fmt.Errorf("create environment ID: %w", err)
	}

	author := access.Current(ctx)
	rows, err := tx.Query(ctx, statement, id, workspace, body.Slug, body.Name, author.Kind, author.Identifier())

	if err != nil {
		return empty, fmt.Errorf("create environment: %w", err)
	}

	environment, err := pgx.CollectExactlyOneRow(rows, scanEnvironment)

	if err != nil {
		return empty, translateSlug(err, "create environment")
	}

	return environment, recordEnvironment(ctx, tx, workspace, environment, "environment.created")
}

func (handler *Handler) UpdateEnvironment(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	environmentID generated.EnvironmentPath,
) {
	ctx := r.Context()

	var body generated.EnvironmentUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var environment generated.Environment

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		environment, err = updateEnvironment(ctx, tx, workspaceID, environmentID, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, environment)
}

func updateEnvironment(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	environmentID uuid.UUID,
	requestBody generated.EnvironmentUpdate,
) (generated.Environment, error) {
	const updateRow = `
		UPDATE environments e SET slug = coalesce($3, e.slug), name = coalesce($4, e.name),
			archived_at = CASE WHEN $5::boolean IS NULL THEN e.archived_at
				WHEN $5 THEN coalesce(e.archived_at, now()) END
		WHERE e.workspace_id = $1 AND e.id = $2 RETURNING ` + environmentColumns

	const countReplicas = `
		SELECT EXISTS (
			SELECT 1 FROM targets WHERE workspace_id = $1 AND environment_id = $2 AND replicas > 0
		) OR EXISTS (
			SELECT 1 FROM instances WHERE workspace_id = $1 AND environment_id = $2 AND removed_at IS NULL
		)`

	request := access.Request{Workspace: workspaceID, Permission: access.EnvironmentManage}

	if err := access.Require(ctx, tx, request); err != nil {
		return generated.Environment{}, err
	}

	rows, err := tx.Query(
		ctx, updateRow, workspaceID, environmentID, requestBody.Slug, requestBody.Name, requestBody.Archived,
	)

	if err != nil {
		return generated.Environment{}, fmt.Errorf("update environment: %w", err)
	}

	environment, err := pgx.CollectExactlyOneRow(rows, scanEnvironment)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Environment{}, fault.Missing("environment")
	}

	if err != nil {
		return generated.Environment{}, translateSlug(err, "update environment")
	}

	eventAction := "environment.updated"

	if requestBody.Archived != nil && *requestBody.Archived {
		var inUse bool

		// The update above holds the row, so a target that locks its environment cannot gain replicas meanwhile.
		if err := tx.QueryRow(ctx, countReplicas, workspaceID, environmentID).Scan(&inUse); err != nil {
			return generated.Environment{}, fmt.Errorf("read environment use: %w", err)
		}

		if inUse {
			return generated.Environment{}, fault.Conflict(
				"environment_in_use", "Scale every application in this environment to zero before archiving it.",
			)
		}

		eventAction = "environment.archived"
	}

	return environment, recordEnvironment(ctx, tx, workspaceID, environment, eventAction)
}

func recordEnvironment(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	environment generated.Environment,
	action string,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    action,
		Kind:      "environment",
		Resource:  environment.ID,
		Details:   map[string]any{"slug": environment.Slug, "name": environment.Name},
	})
}

func scanEnvironment(row pgx.CollectableRow) (generated.Environment, error) {
	var environment generated.Environment

	err := row.Scan(
		&environment.ID,
		&environment.Slug,
		&environment.Name,
		&environment.CreatedAt,
		&environment.ArchivedAt,
	)

	return environment, err
}
