package configuration

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// selectRevisions counts only the entries the caller may read, and omits a revision with none of them unless it moved a
// scope that they can see. Otherwise its message and author would describe changes to scopes the caller cannot see. Parameters are the workspace, the
// caller's ID, and their roles.
func selectRevisions(ctx context.Context, condition string) string {
	return `
		SELECT r.id, r.number, r.message, r.author_kind, r.author_id, r.author_name, r.draft_id, readable.count,
			r.created_at, moved.scope_id, moved.former_id, moved.parent_id
		FROM revisions r
		JOIN LATERAL (
			SELECT count(*) FROM entry_versions x JOIN entries e ON e.id = x.entry_id
			WHERE x.workspace_id = r.workspace_id AND x.revision = r.number AND ` + readableEntry(ctx, 2) + `
		) readable ON true
		LEFT JOIN LATERAL (
			SELECT m.scope_id, CASE WHEN ` + access.ScopedVisible(ctx, "former", 2) + ` THEN former.id END AS former_id,
				CASE WHEN ` + access.ScopedVisible(ctx, "parent", 2) + ` THEN parent.id END AS parent_id
			FROM scope_moves m JOIN scopes s ON s.id = m.scope_id
			JOIN scopes former ON former.id = m.former_id JOIN scopes parent ON parent.id = m.parent_id
			WHERE m.workspace_id = r.workspace_id AND m.revision = r.number AND ` + access.ScopedVisible(ctx, "s", 2) + `
		) moved ON true
		WHERE r.workspace_id = $1 AND (readable.count > 0 OR moved.scope_id IS NOT NULL) AND ` + condition
}

func (handler *Handler) ListRevisions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListRevisionsParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[int64](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	statement := selectRevisions(ctx, "($4::bigint IS NULL OR r.number < $4) ORDER BY r.number DESC LIMIT $5")
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	rows, err := handler.pool.Query(ctx, statement, workspace, subject, roles, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list revisions: %w", err))

		return
	}

	revisions, err := pgx.CollectRows(rows, scanRevision)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list revisions: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(revisions, limit, func(revision generated.Revision) int64 {
		return revision.Number
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.RevisionPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetRevision(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	number int64,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	revision, err := findRevision(ctx, handler.pool, workspace, number)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, revision)
}

func (handler *Handler) InspectRevision(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	number int64,
	params generated.InspectRevisionParams,
) {
	ctx := r.Context()

	statement := `
		SELECT ` + entryColumns + ` FROM entries e
		JOIN entry_versions x ON x.entry_id = e.id AND x.revision = $2` + payloadSources + `
		WHERE e.workspace_id = $1 AND ($3::text IS NULL OR (e.path, e.id) > ($3, $4::uuid)) AND ` +
		readableEntry(ctx, 5) + `
		ORDER BY e.path, e.id LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	position, err := httpapi.Position[entryPosition](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var path *string
	var after *uuid.UUID

	if position != nil {
		path = &position.Path
		after = &position.ID
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	records, err := queryRecords(
		ctx, handler.pool, statement, workspace, number, path, after, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// A move writes no entries, so only a revision that the caller cannot see at all is missing.
	if len(records) == 0 && position == nil {
		if _, err := findRevision(ctx, handler.pool, workspace, number); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	page, err := pageEntries(ctx, handler.pool, records, limit, number)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func findRevision(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	number int64,
) (generated.Revision, error) {
	if _, ok := entrusted(ctx); ok {
		return findNumbered(ctx, source, workspace, number)
	}

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	rows, err := source.Query(ctx, selectRevisions(ctx, "r.number = $4"), workspace, subject, roles, number)

	if err != nil {
		return generated.Revision{}, fmt.Errorf("read revision: %w", err)
	}

	revision, err := pgx.CollectExactlyOneRow(rows, scanRevision)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Revision{}, fault.Missing("revision")
	}

	if err != nil {
		return generated.Revision{}, fmt.Errorf("read revision: %w", err)
	}

	return revision, nil
}

func scanRevision(row pgx.CollectableRow) (generated.Revision, error) {
	var revision generated.Revision
	var moved, former, parent *uuid.UUID

	err := row.Scan(
		&revision.ID,
		&revision.Number,
		&revision.Message,
		&revision.Author.Kind,
		&revision.Author.ID,
		&revision.Author.Name,
		&revision.DraftID,
		&revision.ChangeCount,
		&revision.CreatedAt,
		&moved,
		&former,
		&parent,
	)

	if moved != nil {
		revision.Move = &generated.RevisionMove{ScopeID: *moved, FormerParentID: former, ParentID: parent}
	}

	return revision, err
}
