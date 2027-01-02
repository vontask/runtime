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

const (
	roleLimit = 100

	describeRole = "SELECT id, name, description, permissions, version, updated_at FROM roles WHERE workspace_id = $1"
)

func (handler *Handler) ListRoles(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.AccessManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, describeRole+" ORDER BY lower(name)", workspace)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list roles: %w", err))

		return
	}

	custom, err := pgx.CollectRows(rows, scan)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list roles: %w", err))

		return
	}

	items := []generated.RoleDefinition{}

	for _, name := range access.Builtin() {
		permissions := access.Permissions(name)

		items = append(items, generated.RoleDefinition{
			Role: generated.Role(name), Name: name, Permissions: permissions, Warnings: warnings(permissions),
		})
	}

	httpapi.Respond(w, r, http.StatusOK, generated.RoleList{Items: append(items, custom...), Warnings: &risks})
}

func warnings(permissions []access.Permission) *generated.AccessWarnings {
	var found generated.AccessWarnings

	for _, warning := range risks {
		if slices.Contains(permissions, warning.Permission) {
			found = append(found, warning)
		}
	}

	if len(found) == 0 {
		return nil
	}

	return &found
}

var risks = generated.AccessWarnings{
	{Permission: access.ConfigWrite, Message: "A change to startup commands can expose credentials when deployed."},
	{Permission: access.ConfigPublish, Message: "Published code can read application credentials when deployed."},
	{Permission: access.FileWrite, Message: "Uploaded programs can read credentials if the application runs them."},
	{Permission: access.ConsoleWrite, Message: "Console commands may let someone run code with application credentials."},
}

func scan(row pgx.CollectableRow) (generated.RoleDefinition, error) {
	role := generated.RoleDefinition{Role: generated.Custom}

	err := row.Scan(&role.ID, &role.Name, &role.Description, &role.Permissions, &role.Version, &role.UpdatedAt)

	role.Warnings = warnings(role.Permissions)

	return role, err
}

func (handler *Handler) CreateRole(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	const count = "SELECT count(*) FROM roles WHERE workspace_id = $1"

	const statement = `
		INSERT INTO roles (id, workspace_id, name, description, permissions) VALUES ($1, $2, $3, $4, $5)
		RETURNING version, updated_at`

	ctx := r.Context()

	var body generated.RoleCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	id, err := uuid.NewV7()

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	slices.Sort(body.Permissions)

	role := generated.RoleDefinition{
		Role: generated.Custom, ID: &id, Name: body.Name, Description: body.Description, Permissions: body.Permissions,
	}

	if role.Description == nil {
		role.Description = new(string)
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := serialise(ctx, tx, workspace); err != nil {
			return err
		}

		// A role can be granted anywhere, so whoever defines one needs its permissions everywhere.
		if err := delegate(ctx, tx, access.Request{Workspace: workspace}, role.Permissions); err != nil {
			return err
		}

		var defined int

		if err := tx.QueryRow(ctx, count, workspace).Scan(&defined); err != nil {
			return fmt.Errorf("count roles: %w", err)
		}

		if defined >= roleLimit {
			return fault.Conflict("role_limit", fmt.Sprintf("A workspace can define up to %d roles.", roleLimit))
		}

		row := tx.QueryRow(ctx, statement, id, workspace, role.Name, *role.Description, role.Permissions)

		if err := explain(row.Scan(&role.Version, &role.UpdatedAt)); err != nil {
			return err
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "role.created",
			Kind:      "role",
			Resource:  id,
			Details:   map[string]any{"name": role.Name, "permissions": role.Permissions},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	role.Warnings = warnings(role.Permissions)

	httpapi.Respond(w, r, http.StatusCreated, role)
}

func explain(err error) error {
	if database.Constraint(err) == "roles_name" {
		return fault.Conflict("role_exists", "Another role already has this name.")
	}

	if err != nil {
		return fmt.Errorf("store role: %w", err)
	}

	return nil
}

func (handler *Handler) UpdateRole(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	var body generated.RoleUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var role generated.RoleDefinition

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		role, err = handler.ChangeRole(ctx, tx, workspace, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	role.Warnings = warnings(role.Permissions)

	httpapi.Respond(w, r, http.StatusOK, role)
}

// ChangeRole edits a custom role and every grant that names it, as the context's principal.
func (handler *Handler) ChangeRole(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.RoleUpdate,
) (generated.RoleDefinition, error) {
	const update = `
		UPDATE roles SET name = $2, description = $3, permissions = $4, version = version + 1, updated_at = now()
		WHERE id = $1 RETURNING version, updated_at`

	var none generated.RoleDefinition

	if err := serialise(ctx, tx, workspace); err != nil {
		return none, err
	}

	if err := access.Require(ctx, tx, access.Request{Workspace: workspace, Permission: access.AccessManage}); err != nil {
		return none, err
	}

	rows, err := tx.Query(ctx, describeRole+" AND id = $2 FOR UPDATE", workspace, id)

	if err != nil {
		return none, fmt.Errorf("read role: %w", err)
	}

	role, err := pgx.CollectExactlyOneRow(rows, scan)

	if errors.Is(err, pgx.ErrNoRows) {
		return none, fault.Missing("role")
	}

	if err != nil {
		return none, fmt.Errorf("read role: %w", err)
	}

	if *role.Version != body.Version {
		return none, fault.Conflict("role_changed", "Someone else changed this role. Read it again.")
	}

	previous := role.Permissions

	if body.Name != nil {
		role.Name = *body.Name
	}

	if body.Description != nil {
		role.Description = body.Description
	}

	if body.Permissions != nil {
		slices.Sort(*body.Permissions)

		role.Permissions = *body.Permissions
	}

	if !slices.Equal(previous, role.Permissions) {
		if err := delegate(ctx, tx, access.Request{Workspace: workspace}, role.Permissions); err != nil {
			return none, err
		}

		if err := handler.spreadRole(ctx, tx, workspace, role, previous); err != nil {
			return none, err
		}
	}

	row := tx.QueryRow(ctx, update, id, role.Name, role.Description, role.Permissions)

	if err := explain(row.Scan(&role.Version, &role.UpdatedAt)); err != nil {
		return none, err
	}

	return role, audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "role.updated",
		Kind:      "role",
		Resource:  id,
		Details:   map[string]any{"name": role.Name, "permissions": role.Permissions, "previous": previous},
	})
}

// spreadRole asks the gate about every place where the role is held. A role that nobody holds changes no access.
func (handler *Handler) spreadRole(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	role generated.RoleDefinition,
	previous []access.Permission,
) error {
	const statement = `
		SELECT scope_id, environment_id FROM grants WHERE role_id = $1
		UNION SELECT scope_id, environment_id FROM group_mappings WHERE role_id = $1
		UNION SELECT i.application_id, i.environment_id FROM instance_grants g JOIN instances i ON i.id = g.instance_id
			WHERE g.role_id = $1
		UNION SELECT i.application_id, i.environment_id FROM grants g
			JOIN instance_access a ON a.grant_id = g.id AND a.state = 'approved' JOIN instances i ON i.id = a.instance_id
			WHERE g.role_id = $1
		ORDER BY 1, 2`

	rows, err := tx.Query(ctx, statement, role.ID)

	if err != nil {
		return fmt.Errorf("read places of role: %w", err)
	}

	places, err := pgx.CollectRows(rows, pgx.RowToStructByPos[access.Place])

	if err != nil {
		return fmt.Errorf("read places of role: %w", err)
	}

	if len(places) == 0 {
		return nil
	}

	return handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "role.update",
		Resource:  *role.ID,
		Places:    places,
		Content:   map[string]any{"permissions": role.Permissions, "previous": previous},
	})
}

func (handler *Handler) DeleteRole(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspace, Permission: access.AccessManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, "DELETE FROM roles WHERE workspace_id = $1 AND id = $2", workspace, id)

		switch database.Constraint(err) {
		case "grants_custom", "group_mappings_role", "instance_grants_role":
			return fault.Conflict("role_in_use", "Remove every access entry and group mapping of this role first.")
		}

		if err != nil {
			return fmt.Errorf("delete role: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return fault.Missing("role")
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "role.deleted",
			Kind:      "role",
			Resource:  id,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// award is a role as a grant or mapping names it, with what it allows now.
type award struct {
	role generated.Role

	id *uuid.UUID

	name *string

	permissions []access.Permission
}

// describe adds what an approval must cover. A custom role is approved with the permissions it has at that time.
func (award award) describe(content map[string]any) map[string]any {
	content["role"] = award.role

	if award.id != nil {
		content["roleId"] = award.id
		content["permissions"] = award.permissions
	}

	return content
}

// offer resolves a role that the caller wants to hand out and checks that they may.
func offer(
	ctx context.Context,
	tx pgx.Tx,
	place access.Request,
	role generated.Role,
	id *uuid.UUID,
) (award, error) {
	if place.Scope == uuid.Nil {
		return award{}, fault.Missing("scope")
	}

	place.Permission = access.AccessManage

	// Checked before the role is read, so that somebody without access cannot learn which roles exist.
	if err := access.Require(ctx, tx, place); err != nil {
		return award{}, err
	}

	chosen, err := resolve(ctx, tx, place.Workspace, role, id)

	if err != nil {
		return award{}, err
	}

	return chosen, delegate(ctx, tx, place, chosen.permissions)
}

// resolve reads the role and keeps a custom one from changing until the transaction ends.
func resolve(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, role generated.Role, id *uuid.UUID) (award, error) {
	const statement = "SELECT name, permissions FROM roles WHERE workspace_id = $1 AND id = $2 FOR SHARE"

	found := award{role: role, id: id}

	if (role == generated.Custom) != (id != nil) {
		return award{}, fault.Invalid("Send roleId with the custom role, and only with that one.")
	}

	if id == nil {
		found.permissions = access.Permissions(string(role))

		return found, nil
	}

	err := tx.QueryRow(ctx, statement, workspace, id).Scan(&found.name, &found.permissions)

	if errors.Is(err, pgx.ErrNoRows) {
		return award{}, fault.Missing("role")
	}

	if err != nil {
		return award{}, fmt.Errorf("read role: %w", err)
	}

	return found, nil
}

// delegate allows handing out permissions only to a caller who manages access there and holds all of them.
func delegate(ctx context.Context, tx pgx.Tx, request access.Request, permissions []access.Permission) error {
	request.Permission = access.AccessManage

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	held, err := access.Held(ctx, tx, request)

	if err != nil {
		return err
	}

	return access.Delegate(held, permissions)
}
