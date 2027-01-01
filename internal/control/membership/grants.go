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
	ctx := r.Context()

	condition := `
		g.workspace_id = $1 AND ($2::uuid IS NULL OR g.id > $2) AND t.revoked_at IS NULL
			AND ($3::uuid IS NULL OR g.subject_id = $3) AND ($4::uuid IS NULL OR g.scope_id = $4)
			AND ` + access.ScopedClause(ctx, "g.scope_id", "g.environment_id", 5)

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
	roles := access.Allowed(ctx, access.AccessManage)

	grants, err := readGrants(
		ctx, handler.pool, condition, limit+1, workspace, after, params.SubjectID, params.ScopeID, subject, roles,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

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

// readGrants returns the grants, g, that meet the condition, in the order of their IDs. The counts read only the rows
// of these grants.
func readGrants(
	ctx context.Context,
	source database.Source,
	condition string,
	limit int,
	arguments ...any,
) ([]generated.Grant, error) {
	statement := `
		SELECT g.id, g.role, g.role_id, c.name, g.mapping_id, g.scope_id, g.environment_id, g.created_at, g.included,
			(SELECT count(*) FROM instance_access a WHERE a.grant_id = g.id AND a.state = 'approved'),
			(SELECT count(*) FROM instance_access a WHERE a.grant_id = g.id AND a.state = 'waiting'),
			g.subject_id, CASE WHEN g.user_id IS NULL THEN 'token' ELSE 'user' END, coalesce(u.name, t.name), g.authority
		FROM grants g
		LEFT JOIN users u ON u.id = g.user_id
		LEFT JOIN tokens t ON t.id = g.token_id
		LEFT JOIN roles c ON c.id = g.role_id
		WHERE ` + condition + ` ORDER BY g.id LIMIT ` + fmt.Sprint(limit)

	return query(ctx, source, func(row pgx.CollectableRow) (grant generated.Grant, err error) {
		var authority []string

		err = row.Scan(
			&grant.ID,
			&grant.Role,
			&grant.RoleID,
			&grant.RoleName,
			&grant.MappingID,
			&grant.ScopeID,
			&grant.EnvironmentID,
			&grant.CreatedAt,
			&grant.Included,
			&grant.Approved,
			&grant.Waiting,
			&grant.Subject.ID,
			&grant.Subject.Kind,
			&grant.Subject.Name,
			&authority,
		)

		grant.Warnings = warnings(access.Expand(authority))

		return grant, err
	}, statement, arguments...)
}

func readGrant(ctx context.Context, tx pgx.Tx, id uuid.UUID) (generated.Grant, error) {
	grants, err := readGrants(ctx, tx, "g.id = $1", 1, id)

	if err != nil || len(grants) == 0 {
		return generated.Grant{}, errors.Join(err, errors.New("read the changed grant"))
	}

	return grants[0], nil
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
	grant, _, err := handler.addGrant(ctx, tx, workspace, body, false)

	return grant, err
}

// addGrant is AddGrant, optionally continuing past an approval requirement so a preview can show its effect.
func (handler *Handler) addGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.GrantCreate,
	preview bool,
) (generated.Grant, bool, error) {
	held := false

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return generated.Grant{}, held, err
	}

	place := access.Request{Workspace: workspace, Scope: body.ScopeID, Environment: body.EnvironmentID}
	chosen, err := offer(ctx, tx, place, body.Role, body.RoleID)

	if err != nil {
		return generated.Grant{}, held, err
	}

	subject, err := find(ctx, tx, workspace, body)

	if err != nil {
		return generated.Grant{}, held, err
	}

	included, err := chooseIncluded(ctx, tx, body)

	if err != nil {
		return generated.Grant{}, held, err
	}

	members, err := cover(ctx, tx, body, included, workspace, chosen)

	if err != nil {
		return generated.Grant{}, held, err
	}

	places := append([]access.Place{{Scope: body.ScopeID, Environment: body.EnvironmentID}}, listPlaces(members)...)

	if included == generated.IncludedAutomatic {
		places = append(places, access.Place{Environment: body.EnvironmentID})
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "grant.create",
		Resource:  body.SubjectID,
		Places:    places,
		Content: chosen.describe(map[string]any{
			"subjectKind": body.SubjectKind, "included": included, "applicationIds": identify(members, true),
			"instanceIds": identify(members, false),
		}),
	})

	if err != nil {
		if !preview || !isApprovalRequired(err) {
			return generated.Grant{}, held, err
		}

		held = true
	}

	if err := keepMember(ctx, tx, workspace, body.SubjectID); err != nil {
		return generated.Grant{}, held, err
	}

	created, err := Award(ctx, tx, workspace, generated.Grant{
		Subject:       subject,
		Role:          body.Role,
		RoleID:        body.RoleID,
		RoleName:      chosen.name,
		Warnings:      warnings(chosen.permissions),
		ScopeID:       body.ScopeID,
		EnvironmentID: body.EnvironmentID,
		Included:      included,
	})

	if err != nil || included == generated.IncludedNone {
		return created, held, err
	}

	if err := access.SettleGroups(ctx, tx, workspace, body.ScopeID); err != nil {
		return generated.Grant{}, held, err
	}

	if err := markApproved(ctx, tx, created.ID, members); err != nil {
		return generated.Grant{}, held, err
	}

	grant, err := readGrant(ctx, tx, created.ID)

	return grant, held, err
}

func isApprovalRequired(err error) bool {
	var refused *fault.Error

	return errors.As(err, &refused) && refused.Code == "approval_required"
}

// chooseIncluded completes the request. Only a group can have included members.
func chooseIncluded(
	ctx context.Context,
	tx pgx.Tx,
	body generated.GrantCreate,
) (generated.IncludedAccess, error) {
	var kind generated.ScopeKind

	if err := tx.QueryRow(ctx, "SELECT kind FROM scopes WHERE id = $1", body.ScopeID).Scan(&kind); err != nil {
		return "", fmt.Errorf("read kind of scope: %w", err)
	}

	group := kind == generated.ScopeKindGroup
	included := generated.IncludedNone

	if group {
		included = generated.IncludedApproval
	}

	if body.Included != nil {
		included = *body.Included
	}

	if !group && included != generated.IncludedNone {
		return "", fault.Unprocessable("group_required", "Only a group can have included members.")
	}

	if body.Members != nil && included != generated.IncludedApproval {
		return "", fault.Invalid("Members can be chosen only when later ones wait for approval.")
	}

	return included, nil
}

// cover returns the included members that a new grant opens at once, and checks that the caller may grant the role on
// each of them. An automatic grant can open an instance of any application, so it needs the whole workspace.
func cover(
	ctx context.Context,
	tx pgx.Tx,
	body generated.GrantCreate,
	included generated.IncludedAccess,
	workspace uuid.UUID,
	chosen award,
) ([]member, error) {
	if included == generated.IncludedNone {
		return nil, nil
	}

	members, err := findPresent(ctx, tx, body.ScopeID, body.EnvironmentID)

	if err != nil {
		return nil, err
	}

	if included == generated.IncludedAutomatic {
		request := access.Request{Workspace: workspace, Environment: body.EnvironmentID}

		return members, delegate(ctx, tx, request, chosen.permissions)
	}

	if body.Members != nil {
		picked, complete := choose(body.Members.ApplicationIds, body.Members.InstanceIds).pick(members)

		if !complete {
			return nil, fault.Conflict("members_changed", "A chosen member is not included in this group. Read it again.")
		}

		members = picked
	}

	return members, warrant(ctx, tx, workspace, access.Warrants{}, members, chosen.permissions)
}

func (handler *Handler) UpdateGrant(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	var body generated.GrantUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var grant generated.Grant

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		grant, err = handler.ChangeGrant(ctx, tx, workspace, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, grant)
}

// ChangeGrant changes what a grant on a group does with included members, as the context's principal.
func (handler *Handler) ChangeGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.GrantUpdate,
) (generated.Grant, error) {
	grant, _, err := handler.changeGrant(ctx, tx, workspace, id, body, false)

	return grant, err
}

func (handler *Handler) changeGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.GrantUpdate,
	preview bool,
) (generated.Grant, bool, error) {
	var none generated.Grant

	held := false

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return none, held, err
	}

	found, err := readHoldings(ctx, tx, workspace, []uuid.UUID{id})

	if err != nil {
		return none, held, err
	}

	grant, exists := found[id]

	if !exists {
		return none, held, fault.Missing("grant")
	}

	request := access.Request{
		Workspace: workspace, Permission: access.AccessManage, Scope: grant.Scope, Environment: grant.Environment,
	}

	if err := conceal(access.Require(ctx, tx, request), "grant"); err != nil {
		return none, held, err
	}

	if grant.Mapped {
		return none, held, mappedGrant()
	}

	if grant.Included == body.Included {
		unchanged, err := readGrant(ctx, tx, id)

		return unchanged, held, err
	}

	target := generated.GrantCreate{
		ScopeID: grant.Scope, EnvironmentID: grant.Environment, Included: &body.Included,
	}

	if _, err := chooseIncluded(ctx, tx, target); err != nil {
		return none, held, err
	}

	places, err := listAffected(ctx, tx, request, grant.Included != generated.IncludedNone)

	if err != nil {
		return none, held, err
	}

	details := grant.describe()
	details["previousIncluded"] = grant.Included
	details["included"] = body.Included

	if body.Included == generated.IncludedAutomatic {
		everywhere := access.Request{Workspace: workspace, Environment: grant.Environment}

		if err := delegate(ctx, tx, everywhere, access.Expand(grant.Authority)); err != nil {
			return none, held, err
		}

		places = append(places, access.Place{Environment: grant.Environment})
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: "grant.update", Resource: id, Places: places, Content: details,
	})

	if err != nil {
		if !preview || !isApprovalRequired(err) {
			return none, held, err
		}

		held = true
	}

	if err := switchIncluded(ctx, tx, workspace, grant, body.Included); err != nil {
		return none, held, err
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: "grant.updated", Kind: "grant", Resource: id, Scope: grant.Scope,
		Environment: grant.Environment, Details: details,
	})

	if err != nil {
		return none, held, err
	}

	changed, err := readGrant(ctx, tx, id)

	return changed, held, err
}

// listAffected returns where a change to a grant can end access: its scope, and the included members that it reaches.
func listAffected(ctx context.Context, tx pgx.Tx, request access.Request, reaching bool) ([]access.Place, error) {
	places := []access.Place{{Scope: request.Scope, Environment: request.Environment}}

	if !reaching {
		return places, nil
	}

	members, err := findPresent(ctx, tx, request.Scope, request.Environment)

	return append(places, listPlaces(members)...), err
}

func switchIncluded(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	grant holding,
	included generated.IncludedAccess,
) error {
	const single = "DELETE FROM instance_access WHERE grant_id = $1"

	const whole = "DELETE FROM application_access WHERE grant_id = $1"

	if _, err := tx.Exec(ctx, "UPDATE grants SET included = $2 WHERE id = $1", grant.ID, included); err != nil {
		return fmt.Errorf("change included members of grant: %w", err)
	}

	if included == generated.IncludedNone {
		for _, statement := range []string{single, whole} {
			if _, err := tx.Exec(ctx, statement, grant.ID); err != nil {
				return fmt.Errorf("end access to included members: %w", err)
			}
		}

		if _, err := tx.Exec(ctx, "SELECT announce_instance_access($1, $2)", workspace, grant.Scope); err != nil {
			return fmt.Errorf("announce changed access: %w", err)
		}

		return nil
	}

	if err := access.SettleGroups(ctx, tx, workspace, grant.Scope); err != nil {
		return err
	}

	if included != generated.IncludedAutomatic {
		return nil
	}

	members, err := findPresent(ctx, tx, grant.Scope, grant.Environment)

	if err != nil {
		return err
	}

	return markApproved(ctx, tx, grant.ID, members)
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
		INSERT INTO grants (id, workspace_id, user_id, token_id, role, role_id, scope_id, environment_id, mapping_id,
			included)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING created_at`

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

	if grant.Included == "" {
		grant.Included = generated.IncludedNone
	}

	err = tx.QueryRow(
		ctx, statement, id, workspace, user, token, grant.Role, grant.RoleID, grant.ScopeID, grant.EnvironmentID,
		grant.MappingID, grant.Included,
	).Scan(&grant.CreatedAt)

	if database.Constraint(err) == "grants_unique" {
		return generated.Grant{}, fault.Conflict("grant_exists", "This grant already exists.")
	}

	if err != nil {
		return generated.Grant{}, fmt.Errorf("create grant: %w", err)
	}

	details := map[string]any{"subjectId": grant.Subject.ID, "role": grant.Role, "included": grant.Included}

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
	_, err := handler.removeGrant(ctx, tx, workspace, id, false)

	return err
}

func (handler *Handler) removeGrant(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	preview bool,
) (bool, error) {
	const read = `
		SELECT scope_id, environment_id, subject_id, role, mapping_id IS NOT NULL, included <> 'none' FROM grants
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	held := false

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return held, err
	}

	var subject uuid.UUID
	var role string
	var mapped, reaching bool

	request := access.Request{Workspace: workspace, Permission: access.AccessManage}

	err := tx.QueryRow(ctx, read, workspace, id).Scan(
		&request.Scope, &request.Environment, &subject, &role, &mapped, &reaching,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return held, fault.Missing("grant")
	}

	if err != nil {
		return held, fmt.Errorf("read grant: %w", err)
	}

	if err := conceal(access.Require(ctx, tx, request), "grant"); err != nil {
		return held, err
	}

	if mapped {
		return held, mappedGrant()
	}

	places, err := listAffected(ctx, tx, request, reaching)

	if err != nil {
		return held, err
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "grant.delete",
		Resource:  id,
		Places:    places,
		Content:   map[string]any{"subjectId": subject, "role": role},
	})

	if err != nil {
		if !preview || !isApprovalRequired(err) {
			return held, err
		}

		held = true
	}

	if _, err := tx.Exec(ctx, "DELETE FROM grants WHERE id = $1", id); err != nil {
		return held, fmt.Errorf("remove grant: %w", err)
	}

	if role == "admin" {
		if err := retain(ctx, tx, workspace); err != nil {
			return held, err
		}
	}

	return held, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "grant.deleted",
		Kind:        "grant",
		Resource:    id,
		Scope:       request.Scope,
		Environment: request.Environment,
		Details:     map[string]any{"subjectId": subject, "role": role},
	})
}

func mappedGrant() error {
	return fault.Conflict(
		"grant_mapped", "This grant comes from an identity provider's group. Delete the group mapping instead.",
	)
}

// conceal names what the caller asked about instead of a scope that they cannot see.
func conceal(err error, resource string) error {
	var refused *fault.Error

	if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
		return fault.Missing(resource)
	}

	return err
}
