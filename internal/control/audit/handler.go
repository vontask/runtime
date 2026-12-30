package audit

import (
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Handler serves the audit history.
type Handler struct {
	pool *pgxpool.Pool
}

func NewHandler(pool *pgxpool.Pool) *Handler {
	return &Handler{pool: pool}
}

func (handler *Handler) ListAudits(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListAuditsParams,
) {
	// The current lineage follows a scope that has moved. The recorded one serves a scope that no longer exists.
	statement := `
		SELECT a.id, a.at, a.actor_kind, a.actor_id, a.actor_name, a.owner_id, a.owner_name, a.reporter_id, a.action,
			a.outcome, a.code, a.occurrences, a.repeats_id, a.resource_kind, a.resource_id, a.scope_id,
			a.environment_id, a.revision, a.release_id, a.operation_id, a.policies, a.request_id, a.details
		FROM audits a LEFT JOIN scopes s ON s.id = a.scope_id
		WHERE a.workspace_id = $1 AND ($2::uuid IS NULL OR a.id < $2)
			AND ($3::uuid IS NULL OR a.actor_id = $3 OR a.owner_id = $3)
			AND ($4::text IS NULL OR a.actor_kind = $4)
			AND ($5::uuid IS NULL OR a.resource_id = $5)
			AND ($6::text IS NULL OR a.action = $6)
			AND ($7::text IS NULL OR a.outcome = $7)
			AND ($8::uuid IS NULL OR $8 = ANY (coalesce(s.lineage, a.lineage)))
			AND ($9::uuid IS NULL OR a.environment_id = $9
				OR (a.resource_kind = 'environment' AND a.resource_id = $9))
			AND ($10::text IS NULL OR a.request_id = $10)
			AND ($11::timestamptz IS NULL OR a.at >= $11)
			AND ($12::timestamptz IS NULL OR a.at < $12)
			AND EXISTS (
				SELECT 1 FROM grants g
				WHERE g.workspace_id = $1 AND g.subject_id = $13 AND g.role = ANY ($14)
					AND g.scope_id = ANY (coalesce(s.lineage, a.lineage))
					AND (g.environment_id IS NULL OR g.environment_id = a.environment_id)
			)
		ORDER BY a.id DESC LIMIT $15`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(
		ctx,
		statement,
		workspace,
		before,
		params.PrincipalID,
		params.ActorKind,
		params.ResourceID,
		params.Action,
		params.Outcome,
		params.ScopeID,
		params.EnvironmentID,
		params.RequestID,
		params.From,
		params.To,
		access.Current(ctx).ID,
		access.Roles(access.AuditRead),
		limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list audit records: %w", err))

		return
	}

	records, err := pgx.CollectRows(rows, scan)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list audit records: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(records, limit, func(record generated.Audit) uuid.UUID {
		return record.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AuditPage{Items: items, NextCursor: next})
}

func scan(row pgx.CollectableRow) (generated.Audit, error) {
	var record generated.Audit
	var owner *string

	person := generated.Actor{Kind: generated.ActorKindUser}

	err := row.Scan(
		&record.ID,
		&record.At,
		&record.Actor.Kind,
		&record.Actor.ID,
		&record.Actor.Name,
		&person.ID,
		&owner,
		&record.ReporterID,
		&record.Action,
		&record.Outcome,
		&record.Code,
		&record.Occurrences,
		&record.RepeatsID,
		&record.ResourceKind,
		&record.ResourceID,
		&record.ScopeID,
		&record.EnvironmentID,
		&record.Revision,
		&record.ReleaseID,
		&record.OperationID,
		&record.Policies,
		&record.RequestID,
		&record.Details,
	)

	if owner != nil {
		person.Name = *owner
		record.Owner = &person
	}

	return record, err
}
