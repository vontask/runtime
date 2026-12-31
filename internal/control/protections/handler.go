// Package protections owns administrator-protected paths. Template rules are resolved from effective configuration;
// administrator rules live here and cannot be changed by a template or a configuration draft.
package protections

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protection"
)

// Gate judges administrative changes against administration policies.
type Gate interface {
	AdmitChange(ctx context.Context, tx pgx.Tx, change access.Change) error
}

// Handler serves administrator-protected paths and resolves the effective protection of one instance.
type Handler struct {
	pool *pgxpool.Pool

	gate Gate
}

func NewHandler(pool *pgxpool.Pool, gate Gate) *Handler {
	return &Handler{pool: pool, gate: gate}
}

// entry is one effective rule with the administrator rule that owns it, when there is one.
type entry struct {
	rule protection.Rule

	ruleID *uuid.UUID
}

func (handler *Handler) ListProtectedPaths(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListProtectedPathsParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.PolicyManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	statement := `
		SELECT p.id, p.scope_id, p.instance_id, p.volume, p.path, p.note, p.author_kind, p.author_id, p.author_name,
			p.created_at
		FROM protected_paths p LEFT JOIN instances i ON i.id = p.instance_id
		WHERE p.workspace_id = $1
			AND ($4::uuid IS NULL OR p.scope_id = $4)
			AND ($5::uuid IS NULL OR p.instance_id = $5)
			AND (
				(p.scope_id IS NOT NULL AND ` + access.Clause("p.scope_id", "NULL::uuid", 2) + `)
				OR (p.instance_id IS NOT NULL AND ` + access.Clause("i.application_id", "i.environment_id", 2) + `)
			)
		ORDER BY p.id DESC`

	var scopeFilter, instanceFilter *uuid.UUID

	if params.ScopeID != nil {
		value := uuid.UUID(*params.ScopeID)
		scopeFilter = &value
	}

	if params.InstanceID != nil {
		value := uuid.UUID(*params.InstanceID)
		instanceFilter = &value
	}

	subject, roles := access.Current(ctx).ID, access.Roles(access.PolicyManage)

	rows, err := handler.pool.Query(ctx, statement, workspace, subject, roles, scopeFilter, instanceFilter)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list protected paths: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, scanProtected)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list protected paths: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ProtectedPathPage{Items: items})
}

func scanProtected(row pgx.CollectableRow) (generated.ProtectedPath, error) {
	var found generated.ProtectedPath

	var scopeID, instanceID, authorID *uuid.UUID
	var authorKind string

	err := row.Scan(
		&found.ID, &scopeID, &instanceID, &found.Volume, &found.Path, &found.Note, &authorKind, &authorID,
		&found.Author.Name, &found.CreatedAt,
	)

	if scopeID != nil {
		value := *scopeID
		found.ScopeID = &value
	}

	if instanceID != nil {
		value := *instanceID
		found.InstanceID = &value
	}

	if authorID != nil {
		value := *authorID
		found.Author.ID = &value
	}

	found.Author.Kind = generated.ActorKind(authorKind)

	return found, err
}

func (handler *Handler) CreateProtectedPath(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.ProtectedPathCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.ProtectedPath

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var err error
		created, err = handler.create(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

// Create makes one administrator rule as the current principal. It is also called by a proposal, so it checks
// permissions and the administration gate in its transaction.
func (handler *Handler) Create(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.ProtectedPathCreate,
) (generated.ProtectedPath, error) {
	return handler.create(ctx, tx, workspace, body)
}

func (handler *Handler) create(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.ProtectedPathCreate,
) (generated.ProtectedPath, error) {
	if (body.ScopeID == nil) == (body.InstanceID == nil) {
		return generated.ProtectedPath{}, fault.Invalid("Name exactly one of scopeId and instanceId.")
	}

	volume := ""
	if body.Volume != nil {
		volume = *body.Volume
	}

	pattern := protection.Pattern{Volume: volume, Path: body.Path}

	if err := protection.Validate(pattern); err != nil {
		return generated.ProtectedPath{}, fault.Unprocessable(
			"protected_path_invalid", "The protected path is invalid: "+err.Error()+".",
		)
	}

	note, err := checkNote(body.Note)

	if err != nil {
		return generated.ProtectedPath{}, err
	}

	place, err := target(ctx, tx, workspace, body.ScopeID, body.InstanceID)

	if err != nil {
		return generated.ProtectedPath{}, err
	}

	err = access.Require(ctx, tx, access.Request{
		Workspace: workspace, Permission: access.PolicyManage, Scope: place.Scope, Environment: place.Environment,
		Instance: instanceOf(body.InstanceID),
	})

	if err != nil {
		return generated.ProtectedPath{}, err
	}

	details := map[string]any{
		"volume": volume, "path": body.Path, "scopeId": body.ScopeID, "instanceId": body.InstanceID,
		"note": body.Note,
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: "protection.create", Places: []access.Place{place}, Content: details,
	})

	if err != nil {
		return generated.ProtectedPath{}, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.ProtectedPath{}, fmt.Errorf("create protected path ID: %w", err)
	}

	author := access.Current(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO protected_paths (id, workspace_id, scope_id, instance_id, volume, path, note, author_kind,
			author_id, author_name, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())`,
		id, workspace, body.ScopeID, body.InstanceID, volume, body.Path, note, author.Kind,
		author.Identifier(), author.Name,
	)

	if name := database.Constraint(err); name == "protected_paths_scope_pattern" ||
		name == "protected_paths_instance_pattern" {
		return generated.ProtectedPath{}, fault.Conflict(
			"protected_path_exists", "This path is already protected by an administrator rule at this target.",
		)
	}

	if err != nil {
		return generated.ProtectedPath{}, fmt.Errorf("create protected path: %w", err)
	}

	details["pathId"] = id

	record := audit.Record{
		Workspace: workspace, Action: "protection.created", Kind: "protected_path", Resource: id,
		Scope: place.Scope, Environment: place.Environment, Details: details,
	}

	if err := audit.Write(ctx, tx, record); err != nil {
		return generated.ProtectedPath{}, err
	}

	return handler.read(ctx, tx, workspace, id)
}

func checkNote(note *string) (*string, error) {
	if note == nil {
		return nil, nil
	}

	trimmed := strings.TrimSpace(*note)

	if trimmed == "" || len(*note) > 500 || strings.ContainsFunc(*note, unicode.IsControl) {
		return nil, fault.Invalid("A note has 1 to 500 printable characters.")
	}

	return &trimmed, nil
}

// target returns where a scope or instance rule takes effect.
func target(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scopeID *uuid.UUID,
	instanceID *uuid.UUID,
) (access.Place, error) {
	if scopeID != nil {
		var found uuid.UUID

		err := source.QueryRow(ctx,
			"SELECT id FROM scopes WHERE workspace_id = $1 AND id = $2", workspace, *scopeID,
		).Scan(&found)

		if errors.Is(err, pgx.ErrNoRows) {
			return access.Place{}, fault.Missing("scope")
		}

		if err != nil {
			return access.Place{}, fmt.Errorf("read protected path scope: %w", err)
		}

		return access.Place{Scope: found}, nil
	}

	var application, environment uuid.UUID

	err := source.QueryRow(ctx, `
		SELECT application_id, environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`, workspace, *instanceID,
	).Scan(&application, &environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return access.Place{}, fault.Missing("instance")
	}

	if err != nil {
		return access.Place{}, fmt.Errorf("read protected path instance: %w", err)
	}

	return access.Place{Scope: application, Environment: &environment}, nil
}

func instanceOf(instanceID *uuid.UUID) uuid.UUID {
	if instanceID == nil {
		return uuid.Nil
	}

	return *instanceID
}

func (handler *Handler) DeleteProtectedPath(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.remove(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Delete removes one administrator rule as the current principal.
func (handler *Handler) Delete(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) error {
	return handler.remove(ctx, tx, workspace, id)
}

func (handler *Handler) remove(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const lock = `
		SELECT p.scope_id, p.instance_id, p.volume, p.path, p.note, i.application_id, i.environment_id
		FROM protected_paths p LEFT JOIN instances i ON i.id = p.instance_id
		WHERE p.workspace_id = $1 AND p.id = $2
		FOR UPDATE OF p`

	var scopeID, instanceID, application, environment *uuid.UUID
	var volume, pattern string
	var note *string

	err := tx.QueryRow(ctx, lock, workspace, id).Scan(
		&scopeID, &instanceID, &volume, &pattern, &note, &application, &environment,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("protected path")
	}

	if err != nil {
		return fmt.Errorf("read protected path: %w", err)
	}

	place := access.Place{}

	if scopeID != nil {
		place.Scope = *scopeID
	} else {
		place.Scope, place.Environment = *application, environment
	}

	err = access.Require(ctx, tx, access.Request{
		Workspace: workspace, Permission: access.PolicyManage, Scope: place.Scope, Environment: place.Environment,
		Instance: instanceOf(instanceID),
	})

	if err != nil {
		return err
	}

	details := map[string]any{
		"volume": volume, "path": pattern, "scopeId": scopeID, "instanceId": instanceID, "note": note,
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: "protection.delete", Resource: id, Places: []access.Place{place},
		Content: details,
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM protected_paths WHERE workspace_id = $1 AND id = $2", workspace, id); err != nil {
		return fmt.Errorf("delete protected path: %w", err)
	}

	record := audit.Record{
		Workspace: workspace, Action: "protection.deleted", Kind: "protected_path", Resource: id,
		Scope: place.Scope, Environment: place.Environment, Details: details,
	}

	return audit.Write(ctx, tx, record)
}

func (handler *Handler) ListInstanceProtectedPaths(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	ctx := r.Context()

	var application, environment uuid.UUID

	err := handler.pool.QueryRow(ctx, `
		SELECT application_id, environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`, workspace, id,
	).Scan(&application, &environment)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("instance"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read instance: %w", err))

		return
	}

	if err := access.Require(ctx, handler.pool, access.Request{
		Workspace: workspace, Permission: access.InstanceRead, Scope: application, Environment: &environment,
		Instance: id,
	}); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := handler.effective(ctx, handler.pool, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.EffectiveProtectedPath, len(found))

	for index, current := range found {
		items[index] = generated.EffectiveProtectedPath{
			Volume: current.rule.Volume, Path: current.rule.Path, Source: current.rule.Source, RuleID: current.ruleID,
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.EffectiveProtectedPathPage{Items: items})
}

// Rules returns the rules that apply to one instance, combining administrator rules and the template protection of
// the application's current effective configuration. It is used by file sessions and transfers.
func (handler *Handler) Rules(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
) ([]protection.Rule, error) {
	found, err := handler.effective(ctx, source, workspace, instance)

	if err != nil {
		return nil, err
	}

	rules := make([]protection.Rule, len(found))

	for index, current := range found {
		rules[index] = current.rule
	}

	return rules, nil
}

func (handler *Handler) effective(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
) ([]entry, error) {
	var application, environment uuid.UUID

	err := source.QueryRow(ctx, `
		SELECT application_id, environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`, workspace, instance,
	).Scan(&application, &environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fault.Missing("instance")
	}

	if err != nil {
		return nil, fmt.Errorf("read instance: %w", err)
	}

	const statement = `
		WITH RECURSIVE related(id) AS (
			SELECT m.group_id FROM group_matches m WHERE m.workspace_id = $1 AND m.instance_id = $2
			UNION
			SELECT e.parent_id FROM related r JOIN group_edges e ON e.workspace_id = $1 AND e.child_id = r.id
		)
		SELECT p.id, p.volume, p.path FROM protected_paths p
		JOIN instances i ON i.id = $2 AND i.workspace_id = $1
		JOIN scopes a ON a.id = i.application_id
		WHERE p.workspace_id = $1 AND (
			p.instance_id = $2 OR p.scope_id = ANY (a.lineage) OR p.scope_id IN (SELECT id FROM related)
		)
		ORDER BY p.id`

	rows, err := source.Query(ctx, statement, workspace, instance)

	if err != nil {
		return nil, fmt.Errorf("read protected paths: %w", err)
	}

	var combined []entry

	var pathID uuid.UUID
	var volume, pattern string

	_, err = pgx.ForEachRow(rows, []any{&pathID, &volume, &pattern}, func() error {
		id := pathID
		combined = append(combined, entry{
			rule: protection.Rule{
				Volume: volume, Path: pattern, Source: "administrator rule " + id.String(),
			},
			ruleID: &id,
		})

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read protected paths: %w", err)
	}

	resolved, err := configuration.ResolveRevision(ctx, source, workspace, application, environment, nil)

	var refused *fault.Error

	switch {
	case err == nil:
		for _, rule := range resolved.Result.Protected {
			combined = append(combined, entry{rule: rule})
		}
	case errors.As(err, &refused) && refused.Code == "nothing_published":
	default:
		return nil, fmt.Errorf("resolve template protection: %w", err)
	}

	slices.SortStableFunc(combined, func(left, right entry) int {
		switch {
		case left.rule.Volume != right.rule.Volume:
			return strings.Compare(left.rule.Volume, right.rule.Volume)
		case left.rule.Path != right.rule.Path:
			return strings.Compare(left.rule.Path, right.rule.Path)
		default:
			return strings.Compare(left.rule.Source, right.rule.Source)
		}
	})

	combined = slices.CompactFunc(combined, func(left, right entry) bool {
		return left.rule == right.rule
	})

	return combined, nil
}

func (handler *Handler) read(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.ProtectedPath, error) {
	const statement = `
		SELECT p.id, p.scope_id, p.instance_id, p.volume, p.path, p.note, p.author_kind, p.author_id, p.author_name,
			p.created_at
		FROM protected_paths p WHERE p.workspace_id = $1 AND p.id = $2`

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return generated.ProtectedPath{}, fmt.Errorf("read protected path: %w", err)
	}

	items, err := pgx.CollectRows(rows, scanProtected)

	if err != nil {
		return generated.ProtectedPath{}, fmt.Errorf("read protected path: %w", err)
	}

	if len(items) == 0 {
		return generated.ProtectedPath{}, fault.Missing("protected path")
	}

	return items[0], nil
}
