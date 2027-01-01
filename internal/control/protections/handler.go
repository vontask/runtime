package protections

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Handler shows which rules protect an instance. Policies are managed with every other kind.
type Handler struct {
	pool *pgxpool.Pool
}

func NewHandler(pool *pgxpool.Pool) *Handler {
	return &Handler{pool: pool}
}

func (handler *Handler) ListInstanceProtectedPaths(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
) {
	const find = `
		SELECT application_id, environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL`

	ctx := r.Context()
	request := access.Request{
		Workspace: workspace, Permission: access.InstanceRead, Environment: &uuid.UUID{}, Instance: id,
	}

	err := handler.pool.QueryRow(ctx, find, workspace, id).Scan(&request.Scope, request.Environment)

	if errors.Is(err, pgx.ErrNoRows) {
		err = fault.Missing("instance")
	} else if err == nil {
		err = access.Require(ctx, handler.pool, request)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := resolve(ctx, handler.pool, workspace, []uuid.UUID{id})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.EffectiveProtectedPath, len(found[id]))

	for index, entry := range found[id] {
		items[index] = generated.EffectiveProtectedPath{
			Volume: entry.rule.Volume, Path: entry.rule.Path, Source: entry.rule.Source, PolicyID: entry.policy,
			Lifted: entry.lifted,
		}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.EffectiveProtectedPathList{Items: items})
}

// Inherit gives a new instance the protected paths that were set on the one whose files it receives. The copies belong
// to the application and environment of the new instance and are policies of their own.
func Inherit(ctx context.Context, tx pgx.Tx, workspace, origin, instance uuid.UUID) error {
	const list = `
		SELECT p.volume, p.path, p.note, i.application_id, i.environment_id
		FROM policies p JOIN instances i ON i.id = $3
		WHERE p.workspace_id = $1 AND p.kind = 'protected' AND p.instance_id = $2 AND p.deleted_at IS NULL
		ORDER BY p.id`

	const insert = `
		INSERT INTO policies (id, workspace_id, kind, scope_id, environment_id, instance_id, volume, path, note)
		VALUES ($1, $2, 'protected', $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`

	const begin = `
		INSERT INTO policy_versions (policy_id, version, mandatory, approvals, reviewers, separate_authors,
			separate_publisher, deleted, author_kind, author_id, author_name)
		VALUES ($1, 1, true, 0, '{}', false, false, false, $2, $3, $4)`

	type rule struct {
		Volume      string
		Path        string
		Note        *string
		Scope       uuid.UUID
		Environment uuid.UUID
	}

	rows, err := tx.Query(ctx, list, workspace, origin, instance)

	if err != nil {
		return fmt.Errorf("read protected paths: %w", err)
	}

	rules, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rule])

	if err != nil {
		return fmt.Errorf("read protected paths: %w", err)
	}

	author := access.Current(ctx)

	for _, rule := range rules {
		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create policy ID: %w", err)
		}

		added, err := tx.Exec(
			ctx, insert, id, workspace, rule.Scope, rule.Environment, instance, rule.Volume, rule.Path, rule.Note,
		)

		if err != nil {
			return fmt.Errorf("copy protected path: %w", err)
		}

		if added.RowsAffected() == 0 {
			continue
		}

		if _, err := tx.Exec(ctx, begin, id, author.Kind, author.Identifier(), author.Name); err != nil {
			return fmt.Errorf("copy protected path: %w", err)
		}

		err = audit.Write(ctx, tx, audit.Record{
			Workspace: workspace, Action: "policy.created", Kind: "policy", Resource: id, Scope: rule.Scope,
			Environment: &rule.Environment, Details: map[string]any{
				"kind": "protected", "volume": rule.Volume, "path": rule.Path, "version": 1, "instanceId": instance,
				"copiedFrom": origin,
			},
		})

		if err != nil {
			return err
		}
	}

	return nil
}
