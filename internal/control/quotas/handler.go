package quotas

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Handler serves the quota management and preview endpoints.
type Handler struct {
	pool *pgxpool.Pool
}

// NewHandler builds the quota handler over the workspace database.
func NewHandler(pool *pgxpool.Pool) *Handler {
	return &Handler{pool: pool}
}

const quotaColumns = `q.id, q.scope_id, scope_path(s.lineage), q.principal_kind, q.principal_id,
	CASE q.principal_kind
		WHEN 'user' THEN (SELECT u.name FROM users u WHERE u.id = q.principal_id)
		WHEN 'token' THEN (SELECT t.name FROM tokens t WHERE t.workspace_id = q.workspace_id AND t.id = q.principal_id)
	END,
	q.resource, q.limit_amount, q.author_kind, q.author_id, q.author_name, q.created_at, q.updated_at`

const quotaFrom = ` FROM quotas q JOIN scopes s ON s.id = q.scope_id AND s.workspace_id = q.workspace_id`

func scanQuota(row pgx.CollectableRow) (generated.Quota, error) {
	var found generated.Quota
	var principalKind, principalName *string
	var principalID *uuid.UUID
	var authorKind string
	var authorID *uuid.UUID

	err := row.Scan(
		&found.ID, &found.ScopeID, &found.ScopePath, &principalKind, &principalID, &principalName,
		&found.Resource, &found.Limit, &authorKind, &authorID, &found.Author.Name, &found.CreatedAt, &found.UpdatedAt,
	)
	if err != nil {
		return found, err
	}

	if principalKind != nil && principalID != nil {
		kind := generated.QuotaPrincipalKind(*principalKind)
		value := *principalID
		found.PrincipalKind = &kind
		found.PrincipalID = &value
		found.PrincipalName = principalName
	}

	found.Unit = Unit(found.Resource)
	found.Author.Kind = generated.ActorKind(authorKind)
	found.Author.ID = authorID

	return found, nil
}

func readQuotaRow(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Quota, error) {
	statement := "SELECT " + quotaColumns + quotaFrom + " WHERE q.workspace_id = $1 AND q.id = $2"

	rows, err := source.Query(ctx, statement, workspace, id)
	if err != nil {
		return generated.Quota{}, fmt.Errorf("read quota: %w", err)
	}

	defer rows.Close()

	found, err := pgx.CollectExactlyOneRow(rows, scanQuota)
	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Quota{}, fault.Missing("quota")
	}

	if err != nil {
		return generated.Quota{}, fmt.Errorf("read quota: %w", err)
	}

	return found, nil
}

// ListQuotas lists the quota definitions at scopes the caller may manage.
func (handler *Handler) ListQuotas(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListQuotasParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.PolicyManage); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var scopeFilter, principalFilter *uuid.UUID
	var kindFilter, resourceFilter *string

	if params.ScopeID != nil {
		value := uuid.UUID(*params.ScopeID)
		scopeFilter = &value
	}

	if params.PrincipalID != nil {
		value := uuid.UUID(*params.PrincipalID)
		principalFilter = &value
	}

	if params.PrincipalKind != nil {
		value := string(*params.PrincipalKind)
		kindFilter = &value
	}

	if params.Resource != nil {
		value := string(*params.Resource)
		resourceFilter = &value
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Current(ctx).ID
	roles := access.Roles(access.PolicyManage)

	statement := "SELECT " + quotaColumns + quotaFrom + `
		WHERE q.workspace_id = $1 AND ` + access.Clause("q.scope_id", "NULL::uuid", 2) + `
			AND ($4::uuid IS NULL OR q.id < $4::uuid)
			AND ($5::uuid IS NULL OR q.scope_id = $5::uuid)
			AND ($6::text IS NULL OR q.principal_kind = $6::text)
			AND ($7::uuid IS NULL OR q.principal_id = $7::uuid)
			AND ($8::text IS NULL OR q.resource = $8::text)
		ORDER BY q.id DESC LIMIT $9`

	rows, err := handler.pool.Query(
		ctx, statement, workspaceID, subject, roles, after, scopeFilter, kindFilter, principalFilter,
		resourceFilter, limit+1,
	)
	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list quotas: %w", err))

		return
	}

	found, err := pgx.CollectRows(rows, scanQuota)
	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list quotas: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(quota generated.Quota) uuid.UUID { return quota.ID })
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.QuotaPage{Items: items, NextCursor: next})
}

// CreateQuota creates a quota definition at a scope for everyone or one principal.
func (handler *Handler) CreateQuota(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.QuotaCreate
	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if !body.Resource.Valid() {
		httpapi.Fail(w, r, fault.Invalid("The quota resource is not known."))

		return
	}

	if (body.PrincipalKind == nil) != (body.PrincipalID == nil) {
		httpapi.Fail(w, r, fault.Invalid("Name both principalKind and principalId, or neither."))

		return
	}

	created, err := handler.createQuota(ctx, workspaceID, body)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) createQuota(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.QuotaCreate,
) (generated.Quota, error) {
	var created generated.Quota

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspace, Permission: access.PolicyManage, Scope: body.ScopeID,
		}); err != nil {
			return err
		}

		var kind string
		var principalID *uuid.UUID

		if body.PrincipalKind != nil && body.PrincipalID != nil {
			kind = string(*body.PrincipalKind)
			value := uuid.UUID(*body.PrincipalID)
			principalID = &value

			if _, _, err := principalName(ctx, tx, workspace, kind, value); err != nil {
				return err
			}
		}

		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create quota ID: %w", err)
		}

		author := access.Current(ctx)

		_, err = tx.Exec(ctx, `
			INSERT INTO quotas (id, workspace_id, scope_id, principal_kind, principal_id, resource, limit_amount,
				author_kind, author_id, author_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			id, workspace, body.ScopeID, nullableText(kind), principalID, body.Resource, body.Limit,
			author.Kind, author.Identifier(), author.Name,
		)
		if err != nil {
			if database.Constraint(err) == "quotas_unique" {
				return fault.Conflict(
					"quota_exists", "A quota for this resource already exists at this scope for this principal.",
				)
			}

			return fmt.Errorf("create quota: %w", err)
		}

		details := map[string]any{
			"scopeId": body.ScopeID, "resource": string(body.Resource), "limit": body.Limit,
			"unit": string(Unit(body.Resource)),
		}
		if principalID != nil {
			details["principalKind"] = kind
			details["principalId"] = *principalID
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "quota.created", Kind: "quota", Resource: id, Scope: body.ScopeID,
			Details: details,
		}); err != nil {
			return err
		}

		created, err = readQuotaRow(ctx, tx, workspace, id)

		return err
	})
	if err != nil {
		return generated.Quota{}, err
	}

	return created, nil
}

// UpdateQuota changes the limit of one quota definition.
func (handler *Handler) UpdateQuota(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	quotaID uuid.UUID,
) {
	ctx := r.Context()

	var body generated.QuotaUpdate
	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var updated generated.Quota

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := lockDefinition(ctx, tx, workspaceID, quotaID)
		if err != nil {
			return err
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspaceID, Permission: access.PolicyManage, Scope: current.ScopeID,
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
			UPDATE quotas SET limit_amount = $3, updated_at = now()
			WHERE workspace_id = $1 AND id = $2`, workspaceID, quotaID, body.Limit); err != nil {
			return fmt.Errorf("update quota: %w", err)
		}

		details := map[string]any{
			"scopeId": current.ScopeID, "resource": string(current.Resource), "limit": body.Limit,
			"previousLimit": current.Limit, "unit": string(Unit(current.Resource)),
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "quota.updated", Kind: "quota", Resource: quotaID,
			Scope: current.ScopeID, Details: details,
		}); err != nil {
			return err
		}

		updated, err = readQuotaRow(ctx, tx, workspaceID, quotaID)

		return err
	})
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated)
}

// DeleteQuota removes one quota definition. Existing resources remain.
func (handler *Handler) DeleteQuota(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	quotaID uuid.UUID,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := lockDefinition(ctx, tx, workspaceID, quotaID)
		if err != nil {
			return err
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspaceID, Permission: access.PolicyManage, Scope: current.ScopeID,
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "DELETE FROM quotas WHERE workspace_id = $1 AND id = $2", workspaceID, quotaID); err != nil {
			return fmt.Errorf("delete quota: %w", err)
		}

		details := map[string]any{
			"scopeId": current.ScopeID, "resource": string(current.Resource), "limit": current.Limit,
			"unit": string(Unit(current.Resource)),
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "quota.deleted", Kind: "quota", Resource: quotaID,
			Scope: current.ScopeID, Details: details,
		})
	})
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func lockDefinition(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Quota, error) {
	statement := "SELECT " + quotaColumns + quotaFrom + " WHERE q.workspace_id = $1 AND q.id = $2 FOR UPDATE OF q"

	rows, err := tx.Query(ctx, statement, workspace, id)
	if err != nil {
		return generated.Quota{}, fmt.Errorf("lock quota: %w", err)
	}

	defer rows.Close()

	found, err := pgx.CollectExactlyOneRow(rows, scanQuota)
	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Quota{}, fault.Missing("quota")
	}

	if err != nil {
		return generated.Quota{}, fmt.Errorf("lock quota: %w", err)
	}

	return found, nil
}

// PreviewQuotas shows effective limits, usage, and each limit's source for a scope and principal.
func (handler *Handler) PreviewQuotas(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.PreviewQuotasParams,
) {
	ctx := r.Context()

	scopeID, err := resolvePreviewScope(ctx, handler.pool, workspaceID, params.ScopeID)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := access.Require(ctx, handler.pool, access.Request{
		Workspace: workspaceID, Permission: access.PolicyManage, Scope: scopeID,
	}); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	kind, principalID, owner, name, err := resolvePreviewPrincipal(ctx, handler.pool, workspaceID, params)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var scopePath string
	if err := handler.pool.QueryRow(ctx,
		"SELECT scope_path(lineage) FROM scopes WHERE workspace_id = $1 AND id = $2", workspaceID, scopeID,
	).Scan(&scopePath); err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read quota scope: %w", err))

		return
	}

	subject := access.Current(ctx).ID
	roles := access.Roles(access.PolicyManage)

	var token *uuid.UUID
	if kind == string(generated.QuotaPrincipalKindToken) {
		value := principalID
		token = &value
	}

	statement := `
		SELECT q.id, q.scope_id, scope_path(s.lineage), q.principal_kind, q.principal_id,
			CASE q.principal_kind
				WHEN 'user' THEN (SELECT u.name FROM users u WHERE u.id = q.principal_id)
				WHEN 'token' THEN (SELECT t.name FROM tokens t WHERE t.workspace_id = q.workspace_id AND t.id = q.principal_id)
			END,
			q.resource, q.limit_amount
		FROM quotas q JOIN scopes s ON s.id = q.scope_id AND s.workspace_id = q.workspace_id
		JOIN scopes preview ON preview.workspace_id = $1 AND preview.id = $2
		WHERE q.workspace_id = $1
			AND q.scope_id = ANY (preview.lineage)
			AND (
				q.principal_kind IS NULL
				OR (q.principal_kind = 'user' AND $3::uuid IS NOT NULL AND q.principal_id = $3::uuid)
				OR (q.principal_kind = 'token' AND $4::uuid IS NOT NULL AND q.principal_id = $4::uuid)
			)
			AND ` + access.Clause("q.scope_id", "NULL::uuid", 5) + `
		ORDER BY q.id`

	rows, err := handler.pool.Query(ctx, statement, workspaceID, scopeID, owner, token, subject, roles)
	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read applicable quotas: %w", err))

		return
	}

	type applicable struct {
		id            uuid.UUID
		scope         uuid.UUID
		scopePath     string
		principalKind *string
		principalID   *uuid.UUID
		principalName *string
		resource      Resource
		limit         int64
	}

	var configured []applicable

	for rows.Next() {
		var row applicable
		if err := rows.Scan(
			&row.id, &row.scope, &row.scopePath, &row.principalKind, &row.principalID, &row.principalName,
			&row.resource, &row.limit,
		); err != nil {
			rows.Close()
			httpapi.Fail(w, r, fmt.Errorf("read applicable quotas: %w", err))

			return
		}

		configured = append(configured, row)
	}

	rows.Close()

	if err := rows.Err(); err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read applicable quotas: %w", err))

		return
	}

	byResource := map[Resource][]generated.QuotaLimit{}

	for _, row := range configured {
		used, err := usage(ctx, handler.pool, workspaceID, row.resource, row.scope, row.principalKind, row.principalID)
		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		entry := generated.QuotaLimit{
			QuotaID: row.id, ScopeID: row.scope, ScopePath: row.scopePath, Limit: row.limit,
			Used: used, Remaining: row.limit - used,
		}

		if row.principalKind != nil && row.principalID != nil {
			value := generated.QuotaPrincipalKind(*row.principalKind)
			entry.PrincipalKind = &value
			id := *row.principalID
			entry.PrincipalID = &id
			entry.PrincipalName = row.principalName
		}

		byResource[row.resource] = append(byResource[row.resource], entry)
	}

	resources := make([]generated.QuotaResourceUsage, 0, len(orderedResources))

	for _, resource := range orderedResources {
		limits := byResource[resource]
		if limits == nil {
			limits = []generated.QuotaLimit{}
		}

		slices.SortFunc(limits, func(first, second generated.QuotaLimit) int {
			if first.Remaining != second.Remaining {
				if first.Remaining < second.Remaining {
					return -1
				}

				return 1
			}

			if first.Limit != second.Limit {
				if first.Limit < second.Limit {
					return -1
				}

				return 1
			}

			return strings.Compare(first.QuotaID.String(), second.QuotaID.String())
		})

		resources = append(resources, generated.QuotaResourceUsage{
			Resource: resource, Unit: Unit(resource), Limits: limits,
		})
	}

	response := generated.QuotaPreview{
		ScopeID: scopeID, ScopePath: scopePath, PrincipalKind: generated.QuotaPrincipalKind(kind),
		PrincipalID: &principalID, PrincipalName: &name, Resources: resources,
	}

	httpapi.Respond(w, r, http.StatusOK, response)
}

func resolvePreviewScope(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	requested *uuid.UUID,
) (uuid.UUID, error) {
	if requested != nil {
		value := uuid.UUID(*requested)
		return value, nil
	}

	var root uuid.UUID

	err := source.QueryRow(ctx,
		"SELECT id FROM scopes WHERE workspace_id = $1 AND kind = 'root'", workspace,
	).Scan(&root)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fault.Missing("workspace")
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("read root scope: %w", err)
	}

	return root, nil
}

func resolvePreviewPrincipal(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	params generated.PreviewQuotasParams,
) (string, uuid.UUID, *uuid.UUID, string, error) {
	if (params.PrincipalKind == nil) != (params.PrincipalID == nil) {
		return "", uuid.Nil, nil, "", fault.Invalid("Name both principalKind and principalId, or neither.")
	}

	if params.PrincipalKind != nil && params.PrincipalID != nil {
		kind := string(*params.PrincipalKind)
		id := uuid.UUID(*params.PrincipalID)

		name, owner, err := principalName(ctx, source, workspace, kind, id)
		if err != nil {
			return "", uuid.Nil, nil, "", err
		}

		if kind == string(generated.QuotaPrincipalKindToken) {
			return kind, id, owner, name, nil
		}

		value := id
		return kind, id, &value, name, nil
	}

	principal := access.Current(ctx)
	if principal.Kind != access.KindUser && principal.Kind != access.KindToken {
		return "", uuid.Nil, nil, "", fault.Invalid("Choose a principal to preview.")

	}

	if principal.Kind == access.KindUser {
		value := principal.ID
		return access.KindUser, principal.ID, &value, principal.Name, nil
	}

	owner, token, err := identities(ctx, source, workspace, principal)
	if err != nil {
		return "", uuid.Nil, nil, "", err
	}

	if token == nil {
		return "", uuid.Nil, nil, "", fault.Invalid("Choose a principal to preview.")
	}

	return access.KindToken, *token, owner, principal.Name, nil
}

// principalName validates a named principal and returns its display name and owning user for tokens.
func principalName(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	kind string,
	id uuid.UUID,
) (string, *uuid.UUID, error) {
	switch kind {
	case string(generated.QuotaPrincipalKindUser):
		var name string

		err := source.QueryRow(ctx, `
			SELECT u.name FROM members m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND m.user_id = $2`, workspace, id,
		).Scan(&name)

		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, fault.Unprocessable(
				"principal_invalid", "The principal is not a member or token of this workspace.",
			)
		}

		if err != nil {
			return "", nil, fmt.Errorf("read quota principal: %w", err)
		}

		owner := id
		return name, &owner, nil
	case string(generated.QuotaPrincipalKindToken):
		var name string
		var owner uuid.UUID

		err := source.QueryRow(ctx, `
			SELECT name, owner_id FROM tokens WHERE workspace_id = $1 AND id = $2`, workspace, id,
		).Scan(&name, &owner)

		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, fault.Unprocessable(
				"principal_invalid", "The principal is not a member or token of this workspace.",
			)
		}

		if err != nil {
			return "", nil, fmt.Errorf("read quota principal: %w", err)
		}

		return name, &owner, nil
	default:
		return "", nil, fault.Unprocessable(
			"principal_invalid", "The principal is not a member or token of this workspace.",
		)
	}
}

func nullableText(value string) *string {
	if value == "" {
		return nil
	}

	return &value
}
