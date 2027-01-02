package workspace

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
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/groups"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/quotas"
)

const scopeColumns = `
	s.id, s.parent_id, s.kind, s.slug, s.name, scope_path(s.lineage), s.created_at, s.lineage,
	s.kind = 'group' AND (
		EXISTS (SELECT 1 FROM scope_inclusions n WHERE n.group_id = s.id)
		OR EXISTS (SELECT 1 FROM included_instances n WHERE n.group_id = s.id)
		OR EXISTS (SELECT 1 FROM group_rules n WHERE n.group_id = s.id AND n.ruled)
	), s.archived_at, s.archive_id, s.deleted_at`

// scopeRecord adds the ancestry that the public scope leaves out.
type scopeRecord struct {
	generated.Scope

	lineage []uuid.UUID
}

// scopePosition orders parents before children.
type scopePosition struct {
	Depth int `json:"d"`

	ID uuid.UUID `json:"i"`
}

func (handler *Handler) ListScopes(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListScopesParams,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + scopeColumns + ` FROM scopes s
		WHERE s.workspace_id = $1 AND ` + access.ScopedNameable(ctx, "s", 2) + `
			AND ($3::int IS NULL OR (cardinality(s.lineage), s.id) > ($3, $4::uuid))
			AND (s.archived_at IS NULL OR $6) AND (s.deleted_at IS NULL OR $7)
		ORDER BY cardinality(s.lineage), s.id LIMIT $5`

	if err := access.Enter(ctx, handler.pool, workspaceID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	position, err := httpapi.Position[scopePosition](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var depth *int
	var after *uuid.UUID

	if position != nil {
		depth = &position.Depth
		after = &position.ID
	}

	limit := httpapi.Limit(params.Limit)

	deleted := params.Deleted != nil && *params.Deleted
	archived := deleted || params.Archived != nil && *params.Archived

	rows, err := handler.pool.Query(
		ctx, statement, workspaceID, access.Subject(ctx), depth, after, limit+1, archived, deleted,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list scopes: %w", err))

		return
	}

	records, err := pgx.CollectRows(rows, scanScope)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list scopes: %w", err))

		return
	}

	records, next, err := httpapi.Paginate(records, limit, func(record scopeRecord) scopePosition {
		return scopePosition{Depth: len(record.lineage), ID: record.ID}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.Scope, len(records))

	for index, record := range records {
		items[index] = record.Scope
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ScopePage{Items: items, NextCursor: next})
}

func (handler *Handler) GetScope(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + scopeColumns + ` FROM scopes s
		WHERE s.workspace_id = $1 AND s.id = $2 AND ` + access.ScopedNameable(ctx, "s", 3)

	rows, err := handler.pool.Query(ctx, statement, workspaceID, scopeID, access.Subject(ctx))

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read scope: %w", err))

		return
	}

	record, err := pgx.CollectExactlyOneRow(rows, scanScope)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("scope"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read scope: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, record.Scope)
}

func (handler *Handler) CreateScope(w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.ScopeCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.Scope

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = createScope(ctx, tx, workspaceID, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func createScope(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.ScopeCreate,
) (generated.Scope, error) {
	const insertScope = `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage, creator_kind, creator_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	scopeID, err := uuid.NewV7()

	if err != nil {
		return generated.Scope{}, fmt.Errorf("create scope ID: %w", err)
	}

	permissions := []access.Permission{access.ScopeManage}

	// A new group is empty, so it changes no setting of anything that exists.
	if body.Kind == generated.ScopeCreateKindGroup {
		permissions = append(permissions, access.GroupManage)
	}

	parentScope, err := lockParent(ctx, tx, workspace, body.ParentID, permissions...)

	if err != nil {
		return generated.Scope{}, err
	}

	lineage := append(slices.Clone(parentScope.lineage), scopeID)
	resource := quotas.ResourceApplications
	if body.Kind == generated.ScopeCreateKindGroup {
		resource = quotas.ResourceGroups
	}

	if err := quotas.Check(ctx, tx, quotas.Request{
		Workspace: workspace, Resource: resource, Scope: body.ParentID, Amount: 1,
	}); err != nil {
		return generated.Scope{}, err
	}

	author := access.Author(ctx)
	_, err = tx.Exec(ctx, insertScope, scopeID, workspace, body.ParentID, body.Kind, body.Slug, body.Name, lineage,
		author.Kind, author.Identifier())

	if err != nil {
		return generated.Scope{}, translateSlug(err, "create scope")
	}

	return finishScope(ctx, tx, workspace, scopeID, "scope.created")
}

func (handler *Handler) UpdateScope(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
) {
	ctx := r.Context()

	var body generated.ScopeUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	updated, err := handler.changeScope(ctx, workspaceID, scopeID, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated)
}

// changeScope renames or moves a scope, as the context's principal.
func (handler *Handler) changeScope(
	ctx context.Context,
	workspaceID uuid.UUID,
	scopeID uuid.UUID,
	requestBody generated.ScopeUpdate,
) (generated.Scope, error) {
	var updatedScope generated.Scope

	err := configuration.Retry(func() error {
		var plannedMove *configuration.Movement

		if requestBody.ParentID != nil {
			var err error

			plannedMove, err = handler.planMove(ctx, workspaceID, scopeID, *requestBody.ParentID)

			if err != nil {
				return err
			}
		}

		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
			updatedScope, err = handler.applyUpdate(ctx, tx, workspaceID, scopeID, requestBody, plannedMove)

			return err
		})
	})

	return updatedScope, err
}

// applyUpdate returns configuration.ErrMoved when a plan made without the lock no longer fits.
func (handler *Handler) applyUpdate(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	scopeID uuid.UUID,
	requestBody generated.ScopeUpdate,
	plannedMove *configuration.Movement,
) (generated.Scope, error) {
	const renameScope = "UPDATE scopes SET slug = coalesce($2, slug), name = coalesce($3, name) WHERE id = $1"

	if err := lockTree(ctx, tx, workspaceID); err != nil {
		return generated.Scope{}, err
	}

	request := access.Request{Workspace: workspaceID, Permission: access.ScopeManage, Scope: scopeID}

	if err := access.Require(ctx, tx, request); err != nil {
		return generated.Scope{}, err
	}

	current, err := readScope(ctx, tx, workspaceID, scopeID)

	if err != nil {
		return generated.Scope{}, err
	}

	if current.ParentID == nil {
		return generated.Scope{}, refuseRoot()
	}

	if current.ArchivedAt != nil {
		return generated.Scope{}, access.RefuseScope("Restore this application or group before changing it.")
	}

	eventAction := "scope.updated"
	relocates := requestBody.ParentID != nil && *requestBody.ParentID != *current.ParentID

	if relocates != (plannedMove != nil) {
		return generated.Scope{}, configuration.ErrMoved
	}

	if relocates {
		if err := handler.moveScope(ctx, tx, current, *plannedMove); err != nil {
			return generated.Scope{}, err
		}

		eventAction = "scope.moved"
	}

	if _, err := tx.Exec(ctx, renameScope, scopeID, requestBody.Slug, requestBody.Name); err != nil {
		return generated.Scope{}, translateSlug(err, "rename scope")
	}

	updatedScope, err := finishScope(ctx, tx, workspaceID, scopeID, eventAction)

	if err != nil || !relocates {
		return updatedScope, err
	}

	return updatedScope, plannedMove.Publish(ctx, tx, updatedScope.Name)
}

// moveScope changes the tree as planned, if everything that the plan relied on still holds.
func (handler *Handler) moveScope(
	ctx context.Context,
	tx pgx.Tx,
	current scopeRecord,
	movement configuration.Movement,
) error {
	const updateTree = `
		UPDATE scopes SET lineage = $3::uuid[] || lineage[$4::int:],
			parent_id = CASE WHEN id = $2 THEN $5 ELSE parent_id END
		WHERE workspace_id = $1 AND $2 = ANY (lineage)`

	workspace, parent := movement.Workspace, movement.Parent
	parentScope, err := admitMove(ctx, tx, workspace, current, parent)

	if err != nil {
		return err
	}

	if err := groups.AdmitMove(ctx, tx, workspace, current.ID, parent); err != nil {
		return err
	}

	if err := movement.Confirm(ctx, tx); err != nil {
		return err
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "scope.move",
		Resource:  current.ID,
		Places:    []access.Place{{Scope: current.ID}, {Scope: parent}},
		Relocates: true,
		Content:   map[string]any{"from": current.lineage, "to": parentScope.lineage},
		Impact:    movement.Impact,
	})

	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, updateTree, workspace, current.ID, parentScope.lineage, len(current.lineage), parent)

	if err != nil {
		return translateSlug(err, "move scope")
	}

	return nil
}

// lockParent serialises tree changes and returns a scope that the caller may add children to.
func lockParent(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	parent uuid.UUID,
	permissions ...access.Permission,
) (scopeRecord, error) {
	if err := lockTree(ctx, tx, workspace); err != nil {
		return scopeRecord{}, err
	}

	if parent == uuid.Nil {
		return scopeRecord{}, fault.Missing("scope")
	}

	request := access.Request{Workspace: workspace, Scope: parent}

	if err := access.RequireEither(ctx, tx, request, permissions...); err != nil {
		return scopeRecord{}, err
	}

	return readParent(ctx, tx, workspace, parent)
}

func readParent(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, parent uuid.UUID) (scopeRecord, error) {
	record, err := readScope(ctx, tx, workspace, parent)

	if err != nil {
		return scopeRecord{}, err
	}

	if record.Kind == generated.ScopeKindApplication {
		return scopeRecord{}, fault.Unprocessable("invalid_parent", "An application cannot contain other groups or applications.")
	}

	if record.ArchivedAt != nil {
		return scopeRecord{}, access.RefuseScope("Nothing can be placed in an archived group. Restore it first.")
	}

	return record, nil
}

// lockTree takes the lock publication uses, so a revision is never validated against a tree that is moving.
func lockTree(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM workspaces WHERE id = $1 FOR NO KEY UPDATE", workspace); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}

	return nil
}

func readScope(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) (scopeRecord, error) {
	const statement = "SELECT " + scopeColumns + " FROM scopes s WHERE s.workspace_id = $1 AND s.id = $2"

	rows, err := tx.Query(ctx, statement, workspace, scope)

	if err != nil {
		return scopeRecord{}, fmt.Errorf("read scope: %w", err)
	}

	record, err := pgx.CollectExactlyOneRow(rows, scanScope)

	if err != nil {
		return scopeRecord{}, fmt.Errorf("read scope: %w", err)
	}

	return record, nil
}

func finishScope(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	action string,
) (generated.Scope, error) {
	record, err := readScope(ctx, tx, workspace, scope)

	if err != nil {
		return generated.Scope{}, err
	}

	return record.Scope, audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    action,
		Kind:      "scope",
		Resource:  scope,
		Scope:     scope,
		Details:   map[string]any{"path": record.Path, "name": record.Name},
	})
}

func scanScope(row pgx.CollectableRow) (scopeRecord, error) {
	var record scopeRecord

	err := row.Scan(
		&record.ID,
		&record.ParentID,
		&record.Kind,
		&record.Slug,
		&record.Name,
		&record.Path,
		&record.CreatedAt,
		&record.lineage,
		&record.Includes,
		&record.ArchivedAt,
		&record.ArchivedWith,
		&record.DeletedAt,
	)

	return record, err
}
