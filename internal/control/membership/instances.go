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

// managed keeps instances and applications, a, whose access the caller manages. The parameters are whether they manage
// all of it, their ID, and the roles that manage access.
func managed(ctx context.Context) string {
	return "($2::boolean OR " + access.ScopedClause(ctx, "a.application_id", "a.environment_id", 3) + ")"
}

// supervise requires that the caller manages somebody's access, and reports whether they manage everybody's.
func supervise(ctx context.Context, source database.Source, workspace uuid.UUID) (bool, error) {
	if err := access.Anywhere(ctx, source, workspace, access.AccessManage); err != nil {
		return false, err
	}

	held, err := access.Held(ctx, source, access.Request{Workspace: workspace})

	return slices.Contains(held, access.AccessManage), err
}

func (handler *Handler) ListInstanceGrants(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListInstanceGrantsParams,
) {
	ctx := r.Context()
	everything, err := supervise(ctx, handler.pool, workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	condition := managed(ctx) + ` AND ($5::uuid IS NULL OR g.id > $5) AND ($6::uuid IS NULL OR g.instance_id = $6)
		AND ($7::uuid IS NULL OR g.subject_id = $7)`

	limit := httpapi.Limit(params.Limit)

	grants, err := readInstanceGrants(
		ctx, handler.pool, workspace, condition, limit+1, everything, access.Subject(ctx),
		access.Allowed(ctx, access.AccessManage), after, params.InstanceID, params.SubjectID,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(grants, limit, func(grant generated.InstanceGrant) uuid.UUID {
		return grant.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstanceGrantPage{Items: items, NextCursor: next})
}

// readInstanceGrants returns the grants, g, by a condition whose parameters start at $2.
func readInstanceGrants(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	condition string,
	limit int,
	arguments ...any,
) ([]generated.InstanceGrant, error) {
	statement := `
		SELECT g.id, a.id, a.name, a.application_id, a.environment_id, g.role, g.role_id, c.name, g.created_at,
			g.subject_id, CASE WHEN g.user_id IS NULL THEN 'token' ELSE 'user' END, coalesce(u.name, t.name),
			coalesce(c.permissions, ARRAY[g.role])
		FROM instance_grants g JOIN instances a ON a.id = g.instance_id
		LEFT JOIN users u ON u.id = g.user_id LEFT JOIN tokens t ON t.id = g.token_id
		LEFT JOIN roles c ON c.id = g.role_id
		WHERE g.workspace_id = $1 AND t.revoked_at IS NULL AND ` + condition + `
		ORDER BY g.id LIMIT ` + fmt.Sprint(limit)

	scan := func(row pgx.CollectableRow) (grant generated.InstanceGrant, err error) {
		instance := &grant.Instance

		var authority []string

		err = row.Scan(
			&grant.ID, &instance.InstanceID, &instance.Name, &instance.ApplicationID, &instance.EnvironmentID,
			&grant.Role, &grant.RoleID, &grant.RoleName, &grant.CreatedAt, &grant.Subject.ID, &grant.Subject.Kind,
			&grant.Subject.Name, &authority,
		)

		grant.Warnings = warnings(access.Shareable(authority))

		return grant, err
	}

	return query(ctx, source, scan, statement, append([]any{workspace}, arguments...)...)
}

func (handler *Handler) CreateInstanceGrant(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.InstanceGrantCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var grant generated.InstanceGrant

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		grant, err = handler.AddInstanceGrant(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, grant)
}

// AddInstanceGrant gives a member or token a role on one instance, as the context's principal.
func (handler *Handler) AddInstanceGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.InstanceGrantCreate,
) (generated.InstanceGrant, error) {
	grant, _, err := handler.addInstanceGrant(ctx, tx, workspace, body, false)

	return grant, err
}

func (handler *Handler) addInstanceGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.InstanceGrantCreate,
	preview bool,
) (generated.InstanceGrant, bool, error) {
	const insert = `
		INSERT INTO instance_grants (id, workspace_id, instance_id, user_id, token_id, role, role_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	var none generated.InstanceGrant

	held := false

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return none, held, err
	}

	place, err := findPlace(ctx, tx, workspace, body.InstanceID)

	if err != nil {
		return none, held, err
	}

	chosen, err := offer(ctx, tx, place, body.Role, body.RoleID)

	if err != nil {
		return none, held, conceal(err, "instance")
	}

	if !slices.ContainsFunc(chosen.permissions, access.Shared) {
		return none, held, fault.Unprocessable(
			"role_ineffective", "This role allows nothing that concerns an instance, so it would have no effect on one.",
		)
	}

	subject := generated.GrantCreate{SubjectID: body.SubjectID, SubjectKind: body.SubjectKind}

	if _, err := find(ctx, tx, workspace, subject); err != nil {
		return none, held, err
	}

	details := chosen.describe(map[string]any{"subjectId": body.SubjectID, "instanceId": body.InstanceID})

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "instance_grant.create",
		Resource:  body.SubjectID,
		Places:    []access.Place{{Scope: place.Scope, Environment: place.Environment}},
		Content:   details,
	})

	if err != nil {
		if !preview || !isApprovalRequired(err) {
			return none, held, err
		}

		held = true
	}

	if err := keepMember(ctx, tx, workspace, body.SubjectID); err != nil {
		return none, held, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return none, held, fmt.Errorf("create grant ID: %w", err)
	}

	var user, token *uuid.UUID

	if body.SubjectKind == access.KindToken {
		token = &body.SubjectID
	} else {
		user = &body.SubjectID
	}

	_, err = tx.Exec(ctx, insert, id, workspace, body.InstanceID, user, token, body.Role, body.RoleID)

	if database.Constraint(err) == "instance_grants_unique" {
		return none, held, fault.Conflict("grant_exists", "This access already exists.")
	}

	if err != nil {
		return none, held, fmt.Errorf("create grant: %w", err)
	}

	if err := recordGrant(ctx, tx, place, "instance_grant.created", id, details); err != nil {
		return none, held, err
	}

	grants, err := readInstanceGrants(ctx, tx, workspace, "g.id = $2", 1, id)

	if err != nil || len(grants) == 0 {
		return none, held, errors.Join(err, errors.New("read the new grant"))
	}

	return grants[0], held, nil
}

// findPlace returns where an instance is, as a request to manage access there.
func findPlace(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, instance uuid.UUID) (access.Request, error) {
	const statement = `
		SELECT application_id, environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`

	place := access.Request{Workspace: workspace, Permission: access.AccessManage}
	err := tx.QueryRow(ctx, statement, workspace, instance).Scan(&place.Scope, &place.Environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return place, fault.Missing("instance")
	}

	if err != nil {
		return place, fmt.Errorf("read instance: %w", err)
	}

	return place, nil
}

// keepMember lets a direct grant keep the membership when the provider's groups no longer do.
func keepMember(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, subject uuid.UUID) error {
	const statement = `
		UPDATE members SET provider_id = NULL
		WHERE workspace_id = $1 AND user_id = $2 AND provider_id IS NOT NULL`

	if _, err := tx.Exec(ctx, statement, workspace, subject); err != nil {
		return fmt.Errorf("keep member: %w", err)
	}

	return nil
}

func recordGrant(
	ctx context.Context,
	tx pgx.Tx,
	place access.Request,
	action string,
	id uuid.UUID,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: place.Workspace, Action: action, Kind: "instance_grant", Resource: id, Scope: place.Scope,
		Environment: place.Environment, Details: details,
	})
}

func (handler *Handler) DeleteInstanceGrant(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RemoveInstanceGrant(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// RemoveInstanceGrant ends a grant on one instance, as the context's principal.
func (handler *Handler) RemoveInstanceGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) error {
	_, err := handler.removeInstanceGrant(ctx, tx, workspace, id, false)

	return err
}

func (handler *Handler) removeInstanceGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	preview bool,
) (bool, error) {
	const read = "SELECT instance_id, subject_id, role FROM instance_grants WHERE workspace_id = $1 AND id = $2"

	held := false

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return held, err
	}

	var instance, subject uuid.UUID
	var role string

	err := tx.QueryRow(ctx, read, workspace, id).Scan(&instance, &subject, &role)

	if errors.Is(err, pgx.ErrNoRows) {
		return held, fault.Missing("grant")
	}

	if err != nil {
		return held, fmt.Errorf("read grant: %w", err)
	}

	place, err := findPlace(ctx, tx, workspace, instance)

	if err == nil {
		err = access.Require(ctx, tx, place)
	}

	if err != nil {
		return held, conceal(err, "grant")
	}

	details := map[string]any{"subjectId": subject, "role": role, "instanceId": instance}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "instance_grant.delete",
		Resource:  id,
		Places:    []access.Place{{Scope: place.Scope, Environment: place.Environment}},
		Content:   details,
	})

	if err != nil {
		if !preview || !isApprovalRequired(err) {
			return held, err
		}

		held = true
	}

	if _, err := tx.Exec(ctx, "DELETE FROM instance_grants WHERE id = $1", id); err != nil {
		return held, fmt.Errorf("remove grant: %w", err)
	}

	return held, recordGrant(ctx, tx, place, "instance_grant.deleted", id, details)
}
