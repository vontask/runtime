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

func (handler *Handler) ListGroupMappings(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListGroupMappingsParams,
) {
	ctx := r.Context()

	statement := `
		SELECT m.id, m.provider_id, p.name, m.group_name, m.role, m.role_id, c.name, m.scope_id, m.environment_id,
			m.created_at
		FROM group_mappings m JOIN identity_providers p ON p.id = m.provider_id
		LEFT JOIN roles c ON c.id = m.role_id
		WHERE m.workspace_id = $1 AND ($2::uuid IS NULL OR m.id > $2)
			AND ` + access.ScopedClause(ctx, "m.scope_id", "m.environment_id", 3) + `
		ORDER BY m.id LIMIT $5`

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
	subject := access.Subject(ctx)
	authority := access.Allowed(ctx, access.AccessManage)

	rows, err := handler.pool.Query(ctx, statement, workspace, after, subject, authority, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list group mappings: %w", err))

		return
	}

	mappings, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (mapping generated.GroupMapping, err error) {
		err = row.Scan(
			&mapping.ID,
			&mapping.ProviderID,
			&mapping.ProviderName,
			&mapping.Group,
			&mapping.Role,
			&mapping.RoleID,
			&mapping.RoleName,
			&mapping.ScopeID,
			&mapping.EnvironmentID,
			&mapping.CreatedAt,
		)

		return mapping, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list group mappings: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(mappings, limit, func(mapping generated.GroupMapping) uuid.UUID {
		return mapping.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.GroupMappingPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateGroupMapping(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.GroupMappingCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var mapping generated.GroupMapping

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		mapping, err = handler.AddMapping(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, mapping)
}

// AddMapping gives a provider's group a role, as the context's principal. It needs what a grant to everyone who may
// ever join that group would need.
func (handler *Handler) AddMapping(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.GroupMappingCreate,
) (generated.GroupMapping, error) {
	const provider = "SELECT name FROM identity_providers WHERE id = $1 FOR KEY SHARE"

	const statement = `
		INSERT INTO group_mappings (id, workspace_id, provider_id, group_name, role, role_id, scope_id, environment_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING created_at`

	var none generated.GroupMapping

	if err := serialise(ctx, tx, workspace); err != nil {
		return none, err
	}

	place := access.Request{Workspace: workspace, Scope: body.ScopeID, Environment: body.EnvironmentID}
	chosen, err := offer(ctx, tx, place, body.Role, body.RoleID)

	if err != nil {
		return none, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return none, fmt.Errorf("create mapping ID: %w", err)
	}

	mapping := generated.GroupMapping{
		ID:            id,
		ProviderID:    body.ProviderID,
		Group:         body.Group,
		Role:          body.Role,
		RoleID:        body.RoleID,
		RoleName:      chosen.name,
		ScopeID:       body.ScopeID,
		EnvironmentID: body.EnvironmentID,
	}

	err = tx.QueryRow(ctx, provider, body.ProviderID).Scan(&mapping.ProviderName)

	if errors.Is(err, pgx.ErrNoRows) {
		return none, fault.Missing("identity provider")
	}

	if err != nil {
		return none, fmt.Errorf("read identity provider: %w", err)
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "group_mapping.create",
		Resource:  body.ProviderID,
		Places:    []access.Place{{Scope: body.ScopeID, Environment: body.EnvironmentID}},
		Content:   chosen.describe(map[string]any{"group": body.Group}),
	})

	if err != nil {
		return none, err
	}

	err = tx.QueryRow(
		ctx, statement, id, workspace, body.ProviderID, body.Group, body.Role, body.RoleID, body.ScopeID, body.EnvironmentID,
	).Scan(&mapping.CreatedAt)

	if database.Constraint(err) == "group_mappings_unique" {
		return none, fault.Conflict("group_mapping_exists", "This group mapping already exists.")
	}

	if err != nil {
		return none, fmt.Errorf("create group mapping: %w", err)
	}

	return mapping, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "group_mapping.created",
		Kind:        "group_mapping",
		Resource:    id,
		Scope:       body.ScopeID,
		Environment: body.EnvironmentID,
		Details:     chosen.describe(map[string]any{"providerId": body.ProviderID, "group": body.Group}),
	})
}

func (handler *Handler) DeleteGroupMapping(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RemoveMapping(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// RemoveMapping deletes the mapping, its grants, and the memberships that rested on them, as the context's principal.
func (handler *Handler) RemoveMapping(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const read = `
		SELECT m.scope_id, m.environment_id, m.provider_id, m.group_name, m.role,
			(SELECT count(*) FROM grants g WHERE g.mapping_id = m.id)
		FROM group_mappings m WHERE m.workspace_id = $1 AND m.id = $2 FOR UPDATE OF m`

	if err := serialise(ctx, tx, workspace); err != nil {
		return err
	}

	var provider uuid.UUID
	var group, role string
	var count int

	request := access.Request{Workspace: workspace, Permission: access.AccessManage}

	err := tx.QueryRow(ctx, read, workspace, id).Scan(
		&request.Scope, &request.Environment, &provider, &group, &role, &count,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("group mapping")
	}

	if err != nil {
		return fmt.Errorf("read group mapping: %w", err)
	}

	if err := conceal(access.Require(ctx, tx, request), "group mapping"); err != nil {
		return err
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "group_mapping.delete",
		Resource:  id,
		Places:    []access.Place{{Scope: request.Scope, Environment: request.Environment}},
		Content:   map[string]any{"providerId": provider, "group": group, "role": role},
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM group_mappings WHERE id = $1", id); err != nil {
		return fmt.Errorf("delete group mapping: %w", err)
	}

	if err := dismiss(ctx, tx, workspace, nil); err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "group_mapping.deleted",
		Kind:        "group_mapping",
		Resource:    id,
		Scope:       request.Scope,
		Environment: request.Environment,
		Details:     map[string]any{"providerId": provider, "group": group, "role": role, "grants": count},
	})
}

// mapped is one grant that a provider's groups give or take.
type mapped struct {
	workspace uuid.UUID

	grant generated.Grant
}

// Synchronise makes the access that somebody has through a provider match the groups it reported just now. Access they
// were granted directly, or through another provider, stays as it is.
func Synchronise(ctx context.Context, tx pgx.Tx, user generated.User, provider uuid.UUID, groups []string) error {
	const lock = `
		SELECT 1 FROM workspaces WHERE id IN (
			SELECT workspace_id FROM group_mappings WHERE provider_id = $1 AND group_name = ANY ($2)
			UNION SELECT g.workspace_id FROM grants g JOIN group_mappings m ON m.id = g.mapping_id
			WHERE g.user_id = $3 AND m.provider_id = $1
		) ORDER BY id FOR NO KEY UPDATE`

	// An administrator decided this when they made the mapping, not the person who signs in.
	ctx = access.Attach(ctx, access.System)

	if groups == nil {
		groups = []string{}
	}

	if _, err := tx.Exec(ctx, lock, provider, groups, user.ID); err != nil {
		return fmt.Errorf("lock mapped workspaces: %w", err)
	}

	removed, err := withdraw(ctx, tx, user.ID, provider, groups)

	if err != nil {
		return err
	}

	if err := bestow(ctx, tx, user, provider, groups); err != nil {
		return err
	}

	for _, item := range removed {
		if err := dismiss(ctx, tx, item.workspace, &user.ID); err != nil {
			return err
		}
	}

	return nil
}

// withdraw removes the grants of groups that the person is no longer in.
func withdraw(ctx context.Context, tx pgx.Tx, user uuid.UUID, provider uuid.UUID, groups []string) ([]mapped, error) {
	const statement = `
		DELETE FROM grants g USING group_mappings m
		WHERE m.id = g.mapping_id AND g.user_id = $3 AND m.provider_id = $1 AND NOT m.group_name = ANY ($2)
		RETURNING g.workspace_id, g.id, m.id, g.scope_id, g.environment_id, g.role`

	rows, err := tx.Query(ctx, statement, provider, groups, user)

	if err != nil {
		return nil, fmt.Errorf("remove mapped grants: %w", err)
	}

	removed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item mapped, err error) {
		grant := &item.grant

		err = row.Scan(
			&item.workspace, &grant.ID, &grant.MappingID, &grant.ScopeID, &grant.EnvironmentID, &grant.Role,
		)

		return item, err
	})

	if err != nil {
		return nil, fmt.Errorf("remove mapped grants: %w", err)
	}

	for _, item := range removed {
		err := audit.Write(ctx, tx, audit.Record{
			Workspace:   item.workspace,
			Action:      "grant.deleted",
			Kind:        "grant",
			Resource:    item.grant.ID,
			Scope:       item.grant.ScopeID,
			Environment: item.grant.EnvironmentID,
			Details:     map[string]any{"subjectId": user, "role": item.grant.Role, "mappingId": item.grant.MappingID},
		})

		if err != nil {
			return nil, err
		}
	}

	return removed, nil
}

// bestow adds the memberships and grants of groups that the person has joined.
func bestow(ctx context.Context, tx pgx.Tx, user generated.User, provider uuid.UUID, groups []string) error {
	const read = `
		SELECT m.workspace_id, m.id, m.scope_id, m.environment_id, m.role, m.role_id FROM group_mappings m
		WHERE m.provider_id = $1 AND m.group_name = ANY ($2)
			AND NOT EXISTS (SELECT 1 FROM grants g WHERE g.mapping_id = m.id AND g.user_id = $3)
		ORDER BY m.workspace_id, m.id`

	const join = `
		INSERT INTO members (workspace_id, user_id, provider_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`

	rows, err := tx.Query(ctx, read, provider, groups, user.ID)

	if err != nil {
		return fmt.Errorf("read group mappings: %w", err)
	}

	added, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item mapped, err error) {
		grant := &item.grant

		err = row.Scan(
			&item.workspace, &grant.MappingID, &grant.ScopeID, &grant.EnvironmentID, &grant.Role, &grant.RoleID,
		)

		return item, err
	})

	if err != nil {
		return fmt.Errorf("read group mappings: %w", err)
	}

	for _, item := range added {
		tag, err := tx.Exec(ctx, join, item.workspace, user.ID, provider)

		if err != nil {
			return fmt.Errorf("add mapped member: %w", err)
		}

		if tag.RowsAffected() == 1 {
			err := audit.Write(ctx, tx, audit.Record{
				Workspace: item.workspace,
				Action:    "member.created",
				Kind:      "member",
				Resource:  user.ID,
				Details:   map[string]any{"providerId": provider},
			})

			if err != nil {
				return err
			}
		}

		item.grant.Subject = generated.Subject{ID: user.ID, Kind: generated.SubjectKindUser, Name: user.Name}

		if _, err := Award(ctx, tx, item.workspace, item.grant); err != nil {
			return err
		}
	}

	return nil
}

// dismiss ends memberships that existed only because of a provider's groups and have no grant left. A nil user means
// everyone in the workspace.
func dismiss(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, user *uuid.UUID) error {
	const statement = `
		DELETE FROM members m
		WHERE m.workspace_id = $1 AND m.provider_id IS NOT NULL AND ($2::uuid IS NULL OR m.user_id = $2)
			AND NOT EXISTS (SELECT 1 FROM grants g WHERE g.workspace_id = $1 AND g.user_id = m.user_id)
		RETURNING m.user_id`

	rows, err := tx.Query(ctx, statement, workspace, user)

	if err != nil {
		return fmt.Errorf("remove mapped members: %w", err)
	}

	dismissed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("remove mapped members: %w", err)
	}

	for _, member := range dismissed {
		if err := disarm(ctx, tx, workspace, member); err != nil {
			return err
		}

		err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace,
			Action:    "member.deleted",
			Kind:      "member",
			Resource:  member,
		})

		if err != nil {
			return err
		}
	}

	return nil
}
