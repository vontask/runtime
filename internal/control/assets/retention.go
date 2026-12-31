package assets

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
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// graceDays applies to a workspace without a rule, which keeps every release and revision.
const graceDays = 14

func (handler *Handler) GetContentRetention(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()
	request := access.Request{Workspace: workspace, Permission: access.ConfigRead}

	if err := access.Require(ctx, handler.pool, request); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rule, err := findRule(ctx, handler.pool, workspace)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, rule)
}

func (handler *Handler) SetContentRetention(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var rule generated.ContentRetention

	if err := httpapi.Decode(r, &rule); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.ChangeRetention(ctx, tx, workspace, rule)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, rule)
}

func (handler *Handler) PreviewContentRetention(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.PreviewContentRetentionParams,
) {
	ctx := r.Context()
	request := access.Request{Workspace: workspace, Permission: access.ConfigRead}

	if err := access.Require(ctx, handler.pool, request); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	preview, err := previewRule(ctx, handler.pool, workspace, generated.ContentRetention{
		ReleaseCount: params.ReleaseCount, ReleaseDays: params.ReleaseDays,
		RevisionCount: params.RevisionCount, RevisionDays: params.RevisionDays, GraceDays: params.GraceDays,
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, preview)
}

// ChangeRetention replaces the rule. Lowering a limit deletes content, so the gate decides first, and an approval covers
// the rule being replaced as well as the new one.
func (handler *Handler) ChangeRetention(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	rule generated.ContentRetention,
) error {
	// The update changes nothing. It locks the row and returns the present rule.
	const claim = `
		INSERT INTO content_retention (workspace_id, grace_days) VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE SET grace_days = content_retention.grace_days
		RETURNING release_count, release_days, revision_count, revision_days, grace_days`

	const save = `
		UPDATE content_retention SET release_count = $2, release_days = $3, revision_count = $4, revision_days = $5,
			grace_days = $6, updated_at = now()
		WHERE workspace_id = $1`

	request := access.Request{Workspace: workspace, Permission: access.PolicyManage}

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	previous, err := scanRule(tx.QueryRow(ctx, claim, workspace, graceDays))

	if err != nil {
		return fmt.Errorf("lock content retention: %w", err)
	}

	details := map[string]any{"rule": rule, "previous": previous}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: "content_retention.update", Places: []access.Place{{}}, Content: details,
	})

	if err != nil {
		return err
	}

	_, err = tx.Exec(
		ctx, save, workspace, rule.ReleaseCount, rule.ReleaseDays, rule.RevisionCount, rule.RevisionDays,
		rule.GraceDays,
	)

	if err != nil {
		return fmt.Errorf("save content retention: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "content_retention.updated",
		Kind:      "workspace",
		Resource:  workspace,
		Details:   details,
	})
}

// previewRule counts what collection would remove under a rule, by the same conditions that collection uses.
func previewRule(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	rule generated.ContentRetention,
) (generated.RetentionPreview, error) {
	const statement = `
		WITH expiring AS MATERIALIZED (
			SELECT r.id FROM releases r WHERE r.workspace_id = $1 AND ` + outdated + `
		), loose AS MATERIALIZED (
			SELECT v.object_id, v.unreferenced_at FROM asset_versions v
			WHERE v.workspace_id = $1 AND v.object_id IS NOT NULL AND NOT ` + held + `
				AND NOT EXISTS (` + using + ` AND r.id NOT IN (SELECT id FROM expiring))
		)
		SELECT (SELECT count(*) FROM expiring), (SELECT count(*) FROM loose),
			(SELECT count(*) FROM loose WHERE unreferenced_at < now() - make_interval(days => $5::int)),
			(SELECT coalesce(sum(o.size), 0)::bigint FROM asset_objects o
				JOIN (SELECT object_id, count(*) AS versions FROM loose GROUP BY object_id) l ON l.object_id = o.id
				WHERE l.versions = (SELECT count(*) FROM asset_versions v WHERE v.object_id = o.id))`

	var preview generated.RetentionPreview

	oldest, err := findOldest(ctx, source, workspace, rule)

	if err != nil {
		return preview, err
	}

	row := source.QueryRow(ctx, statement, workspace, oldest, rule.ReleaseCount, rule.ReleaseDays, rule.GraceDays)

	if err := row.Scan(&preview.Releases, &preview.Versions, &preview.DueVersions, &preview.Size); err != nil {
		return preview, fmt.Errorf("preview content retention: %w", err)
	}

	return preview, nil
}

func findRule(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
) (generated.ContentRetention, error) {
	const statement = `
		SELECT release_count, release_days, revision_count, revision_days, grace_days FROM content_retention
		WHERE workspace_id = $1`

	rule, err := scanRule(source.QueryRow(ctx, statement, workspace))

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.ContentRetention{GraceDays: graceDays}, nil
	}

	if err != nil {
		return rule, fmt.Errorf("read content retention: %w", err)
	}

	return rule, nil
}

func scanRule(row pgx.Row) (rule generated.ContentRetention, err error) {
	err = row.Scan(&rule.ReleaseCount, &rule.ReleaseDays, &rule.RevisionCount, &rule.RevisionDays, &rule.GraceDays)

	return rule, err
}
