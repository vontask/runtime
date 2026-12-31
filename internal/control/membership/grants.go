package membership

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (handler *Handler) ListGrants(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListGrantsParams,
) {
	statement := `
		SELECT g.id, g.role, g.scope_id, g.environment_id, g.created_at, g.subject_id,
			CASE WHEN g.user_id IS NULL THEN 'token' ELSE 'user' END, coalesce(u.name, t.name)
		FROM grants g
		LEFT JOIN users u ON u.id = g.user_id
		LEFT JOIN tokens t ON t.id = g.token_id
		WHERE g.workspace_id = $1 AND ($2::uuid IS NULL OR g.id > $2) AND t.revoked_at IS NULL
			AND ($3::uuid IS NULL OR g.subject_id = $3) AND ($4::uuid IS NULL OR g.scope_id = $4)
			AND ` + access.Clause("g.scope_id", "g.environment_id", 5) + `
		ORDER BY g.id LIMIT $7`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.AccessManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Current(ctx).ID
	roles := access.Roles(access.AccessManage)

	rows, err := handler.pool.Query(
		ctx, statement, workspace, after, params.SubjectID, params.ScopeID, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list grants: %w", err))

		return
	}

	grants, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (grant generated.Grant, err error) {
		err = row.Scan(
			&grant.ID,
			&grant.Role,
			&grant.ScopeID,
			&grant.EnvironmentID,
			&grant.CreatedAt,
			&grant.Subject.ID,
			&grant.Subject.Kind,
			&grant.Subject.Name,
		)

		return grant, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list grants: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(grants, limit, func(grant generated.Grant) uuid.UUID {
		return grant.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.GrantPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateGrant(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.GrantCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var grant generated.Grant

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		grant, err = handler.AddGrant(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, grant)
}

// AddGrant gives a member or token a role, as the context's principal.
func (handler *Handler) AddGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.GrantCreate,
) (generated.Grant, error) {
	if err := serialise(ctx, tx, workspace); err != nil {
		return generated.Grant{}, err
	}

	if err := delegate(ctx, tx, workspace, body); err != nil {
		return generated.Grant{}, err
	}

	subject, err := find(ctx, tx, workspace, body)

	if err != nil {
		return generated.Grant{}, err
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "grant.create",
		Resource:  body.SubjectID,
		Places:    []access.Place{{Scope: body.ScopeID, Environment: body.EnvironmentID}},
		Content:   map[string]any{"subjectKind": body.SubjectKind, "role": body.Role},
	})

	if err != nil {
		return generated.Grant{}, err
	}

	return Award(ctx, tx, workspace, generated.Grant{
		Subject:       subject,
		Role:          body.Role,
		ScopeID:       body.ScopeID,
		EnvironmentID: body.EnvironmentID,
	})
}

// delegate allows a grant only when the caller manages access there and holds everything the role includes.
func delegate(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, body generated.GrantCreate) error {
	request := access.Request{
		Workspace:   workspace,
		Permission:  access.AccessManage,
		Scope:       body.ScopeID,
		Environment: body.EnvironmentID,
	}

	if body.ScopeID == uuid.Nil {
		return fault.Missing("scope")
	}

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	held, err := access.Held(ctx, tx, request)

	if err != nil {
		return err
	}

	for _, permission := range access.Permissions(string(body.Role)) {
		if !slices.Contains(held, permission) {
			return fault.Forbidden("You cannot grant " + string(permission) + " because you do not hold it here.")
		}
	}

	return nil
}

func find(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.GrantCreate,
) (generated.Subject, error) {
	const user = `
		SELECT u.name FROM members m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND m.user_id = $2 FOR SHARE OF m`

	const token = `
		SELECT name FROM tokens
		WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL FOR SHARE`

	subject := generated.Subject{ID: body.SubjectID, Kind: body.SubjectKind}
	statement := user

	if body.SubjectKind == access.KindToken {
		statement = token
	}

	err := tx.QueryRow(ctx, statement, workspace, body.SubjectID).Scan(&subject.Name)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Subject{}, fault.Missing(string(body.SubjectKind))
	}

	if err != nil {
		return generated.Subject{}, fmt.Errorf("read subject: %w", err)
	}

	return subject, nil
}

// Award inserts a grant with a new ID. The caller has already authorised it.
func Award(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, grant generated.Grant) (generated.Grant, error) {
	const statement = `
		INSERT INTO grants (id, workspace_id, user_id, token_id, role, scope_id, environment_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING created_at`

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Grant{}, fmt.Errorf("create grant ID: %w", err)
	}

	var user, token *uuid.UUID

	if grant.Subject.Kind == access.KindToken {
		token = &grant.Subject.ID
	} else {
		user = &grant.Subject.ID
	}

	grant.ID = id

	row := tx.QueryRow(ctx, statement, id, workspace, user, token, grant.Role, grant.ScopeID, grant.EnvironmentID)
	err = row.Scan(&grant.CreatedAt)

	if database.Constraint(err) == "grants_unique" {
		return generated.Grant{}, fault.Conflict("grant_exists", "This grant already exists.")
	}

	if err != nil {
		return generated.Grant{}, fmt.Errorf("create grant: %w", err)
	}

	return grant, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "grant.created",
		Kind:        "grant",
		Resource:    id,
		Scope:       grant.ScopeID,
		Environment: grant.EnvironmentID,
		Details:     map[string]any{"subjectId": grant.Subject.ID, "role": grant.Role},
	})
}

func (handler *Handler) DeleteGrant(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RemoveGrant(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// RemoveGrant takes a role away, as the context's principal.
func (handler *Handler) RemoveGrant(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const read = `
		SELECT scope_id, environment_id, subject_id, role FROM grants
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	if err := serialise(ctx, tx, workspace); err != nil {
		return err
	}

	var subject uuid.UUID
	var role string

	request := access.Request{Workspace: workspace, Permission: access.AccessManage}

	err := tx.QueryRow(ctx, read, workspace, id).Scan(&request.Scope, &request.Environment, &subject, &role)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("grant")
	}

	if err != nil {
		return fmt.Errorf("read grant: %w", err)
	}

	if err := access.Require(ctx, tx, request); err != nil {
		var refused *fault.Error

		// The caller asked about a grant, so a scope they cannot see must not be named instead.
		if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
			return fault.Missing("grant")
		}

		return err
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "grant.delete",
		Resource:  id,
		Places:    []access.Place{{Scope: request.Scope, Environment: request.Environment}},
		Content:   map[string]any{"subjectId": subject, "role": role},
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM grants WHERE id = $1", id); err != nil {
		return fmt.Errorf("remove grant: %w", err)
	}

	if role == "admin" {
		if err := retain(ctx, tx, workspace); err != nil {
			return err
		}
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "grant.deleted",
		Kind:        "grant",
		Resource:    id,
		Scope:       request.Scope,
		Environment: request.Environment,
		Details:     map[string]any{"subjectId": subject, "role": role},
	})
}
