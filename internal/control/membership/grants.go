package membership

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
)

func (handler *Handler) ListGrants(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListGrantsParams,
) {
	statement := `
		SELECT g.id, g.role, g.role_id, c.name, g.mapping_id, g.scope_id, g.environment_id, g.created_at, g.subject_id,
			CASE WHEN g.user_id IS NULL THEN 'token' ELSE 'user' END, coalesce(u.name, t.name)
		FROM grants g
		LEFT JOIN users u ON u.id = g.user_id
		LEFT JOIN tokens t ON t.id = g.token_id
		LEFT JOIN roles c ON c.id = g.role_id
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
			&grant.RoleID,
			&grant.RoleName,
			&grant.MappingID,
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
	const settle = `
		UPDATE members SET provider_id = NULL
		WHERE workspace_id = $1 AND user_id = $2 AND provider_id IS NOT NULL`

	if err := serialise(ctx, tx, workspace); err != nil {
		return generated.Grant{}, err
	}

	place := access.Request{Workspace: workspace, Scope: body.ScopeID, Environment: body.EnvironmentID}
	chosen, err := offer(ctx, tx, place, body.Role, body.RoleID)

	if err != nil {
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
		Content:   chosen.describe(map[string]any{"subjectKind": body.SubjectKind}),
	})

	if err != nil {
		return generated.Grant{}, err
	}

	// A direct grant keeps the membership when the provider's groups no longer do.
	if _, err := tx.Exec(ctx, settle, workspace, body.SubjectID); err != nil {
		return generated.Grant{}, fmt.Errorf("keep member: %w", err)
	}

	return Award(ctx, tx, workspace, generated.Grant{
		Subject:       subject,
		Role:          body.Role,
		RoleID:        body.RoleID,
		RoleName:      chosen.name,
		ScopeID:       body.ScopeID,
		EnvironmentID: body.EnvironmentID,
	})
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
		INSERT INTO grants (id, workspace_id, user_id, token_id, role, role_id, scope_id, environment_id, mapping_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING created_at`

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

	err = tx.QueryRow(
		ctx, statement, id, workspace, user, token, grant.Role, grant.RoleID, grant.ScopeID, grant.EnvironmentID,
		grant.MappingID,
	).Scan(&grant.CreatedAt)

	if database.Constraint(err) == "grants_unique" {
		return generated.Grant{}, fault.Conflict("grant_exists", "This grant already exists.")
	}

	if err != nil {
		return generated.Grant{}, fmt.Errorf("create grant: %w", err)
	}

	details := map[string]any{"subjectId": grant.Subject.ID, "role": grant.Role}

	if grant.RoleID != nil {
		details["roleId"] = grant.RoleID
	}

	if grant.MappingID != nil {
		details["mappingId"] = grant.MappingID
	}

	return grant, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "grant.created",
		Kind:        "grant",
		Resource:    id,
		Scope:       grant.ScopeID,
		Environment: grant.EnvironmentID,
		Details:     details,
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
		SELECT scope_id, environment_id, subject_id, role, mapping_id IS NOT NULL FROM grants
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	if err := serialise(ctx, tx, workspace); err != nil {
		return err
	}

	var subject uuid.UUID
	var role string
	var mapped bool

	request := access.Request{Workspace: workspace, Permission: access.AccessManage}

	err := tx.QueryRow(ctx, read, workspace, id).Scan(&request.Scope, &request.Environment, &subject, &role, &mapped)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("grant")
	}

	if err != nil {
		return fmt.Errorf("read grant: %w", err)
	}

	if err := conceal(access.Require(ctx, tx, request), "grant"); err != nil {
		return err
	}

	if mapped {
		return fault.Conflict(
			"grant_mapped", "This grant comes from an identity provider's group. Delete the group mapping instead.",
		)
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

// conceal names what the caller asked about instead of a scope that they cannot see.
func conceal(err error, resource string) error {
	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return fault.Missing(resource)
	}

	return err
}
