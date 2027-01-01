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

// entryPosition keeps every page on the revision that the first page used.
type entryPosition struct {
	Revision int64 `json:"r"`

	Path string `json:"p"`

	ID uuid.UUID `json:"i"`
}

func (handler *Handler) ListEntries(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	scope generated.ScopeID,
	params generated.ListEntriesParams,
) {
	var page generated.EntryPage

	ctx := r.Context()

	err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		page, err = listEntries(ctx, tx, workspace, scope, params)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func listEntries(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	params generated.ListEntriesParams,
) (generated.EntryPage, error) {
	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(3) + `
		WHERE e.workspace_id = $1 AND e.scope_id = $2 AND NOT x.deleted
			AND ($4::uuid IS NULL OR e.environment_id = $4) AND ($5::text IS NULL OR x.kind = $5)
			AND ($6::text IS NULL OR (e.path, e.id) > ($6, $7::uuid)) AND ` + readableEntry(ctx, 8) + `
		ORDER BY e.path, e.id LIMIT $10`

	if err := access.Anywhere(ctx, tx, workspace, access.ConfigRead); err != nil {
		return generated.EntryPage{}, err
	}

	subject := access.Subject(ctx)

	if err := requireVisible(ctx, tx, workspace, scope); err != nil {
		return generated.EntryPage{}, err
	}

	position, err := httpapi.Position[entryPosition](params.Cursor)

	if err != nil {
		return generated.EntryPage{}, err
	}

	requested := params.Revision

	var path *string
	var after *uuid.UUID

	if position != nil {
		requested = &position.Revision
		path = &position.Path
		after = &position.ID
	}

	revision, err := chooseRevision(ctx, tx, workspace, requested)

	if err != nil {
		return generated.EntryPage{}, err
	}

	limit := httpapi.Limit(params.Limit)
	roles := access.Allowed(ctx, access.ConfigRead)

	records, err := queryRecords(
		ctx,
		tx,
		statement,
		workspace,
		scope,
		revision,
		params.EnvironmentID,
		params.Kind,
		path,
		after,
		subject,
		roles,
		limit+1,
	)

	if err != nil {
		return generated.EntryPage{}, err
	}

	return pageEntries(ctx, tx, records, limit, revision)
}

// ListSecretVariables starts from the secret, so its cost does not grow with the entries of the workspace.
func (handler *Handler) ListSecretVariables(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.SecretID,
	params generated.ListSecretVariablesParams,
) {
	var page generated.EntryPage

	ctx := r.Context()

	err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		page, err = listReferences(ctx, tx, workspace, id, params)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func listReferences(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	params generated.ListSecretVariablesParams,
) (generated.EntryPage, error) {
	known := `
		SELECT EXISTS (
			SELECT 1 FROM secrets n
			WHERE n.workspace_id = $1 AND n.id = $2 AND ` + access.ScopedClause(ctx, "n.scope_id", "n.environment_id", 3) + `)`

	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(3) + `
		WHERE e.workspace_id = $1 AND e.id IN (SELECT entry_id FROM entry_versions WHERE secret_id = $2)
			AND x.secret_id = $2 AND NOT x.deleted AND ($4::text IS NULL OR (e.path, e.id) > ($4, $5::uuid))
			AND ` + readableEntry(ctx, 6) + `
		ORDER BY e.path, e.id LIMIT $8`

	if err := access.Anywhere(ctx, tx, workspace, access.SecretRead); err != nil {
		return generated.EntryPage{}, err
	}

	var visible bool

	subject := access.Subject(ctx)
	row := tx.QueryRow(ctx, known, workspace, id, subject, access.Allowed(ctx, access.SecretRead))

	if err := row.Scan(&visible); err != nil {
		return generated.EntryPage{}, fmt.Errorf("read secret: %w", err)
	}

	if !visible {
		return generated.EntryPage{}, fault.Missing("secret")
	}

	position, err := httpapi.Position[entryPosition](params.Cursor)

	if err != nil {
		return generated.EntryPage{}, err
	}

	var requested *int64
	var path *string
	var after *uuid.UUID

	if position != nil {
		requested = &position.Revision
		path = &position.Path
		after = &position.ID
	}

	revision, err := chooseRevision(ctx, tx, workspace, requested)

	if err != nil {
		return generated.EntryPage{}, err
	}

	limit := httpapi.Limit(params.Limit)
	roles := access.Allowed(ctx, access.ConfigRead)
	records, err := queryRecords(ctx, tx, statement, workspace, id, revision, path, after, subject, roles, limit+1)

	if err != nil {
		return generated.EntryPage{}, err
	}

	return pageEntries(ctx, tx, records, limit, revision)
}

func (handler *Handler) GetEntry(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
	params generated.GetEntryParams,
) {
	found, err := findEntry(r.Context(), handler.pool, workspace, id, params.Revision)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.publicEntry())
}

func (handler *Handler) ReadEntry(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id uuid.UUID,
	params generated.ReadEntryParams,
) {
	found, err := findEntry(r.Context(), handler.pool, workspace, id, params.Revision)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.sendRecord(w, r, workspace, found)
}

func (handler *Handler) sendRecord(w http.ResponseWriter, r *http.Request, workspace uuid.UUID, found record) {
	if found.asset.id != nil {
		httpapi.Fail(w, r, StoredElsewhere())

		return
	}

	if found.digest == nil {
		httpapi.Fail(w, r, fault.Missing("file"))

		return
	}

	content, err := ReadBlob(r.Context(), handler.pool, workspace, *found.digest)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	WriteContent(w, *found.digest, content)
}

func findEntry(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	requested *int64,
) (record, error) {
	statement := `
		SELECT ` + entryColumns + ` FROM` + entrySources(3) + `
		WHERE e.workspace_id = $1 AND e.id = $2 AND ` + readableEntry(ctx, 4)

	if err := access.Anywhere(ctx, source, workspace, access.ConfigRead); err != nil {
		return record{}, err
	}

	revision, err := chooseRevision(ctx, source, workspace, requested)

	if err != nil {
		return record{}, err
	}

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	records, err := queryRecords(ctx, source, statement, workspace, id, revision, subject, roles)

	if err != nil {
		return record{}, err
	}

	if len(records) == 0 {
		return record{}, fault.Missing("entry")
	}

	if err := hideSelectors(ctx, source, records); err != nil {
		return record{}, err
	}

	return records[0], nil
}

func requireVisible(ctx context.Context, source database.Source, workspace uuid.UUID, scope uuid.UUID) error {
	statement := `
		SELECT true FROM scopes s WHERE s.workspace_id = $1 AND s.id = $2 AND ` + access.ScopedVisible(ctx, "s", 3)

	var visible bool

	err := source.QueryRow(ctx, statement, workspace, scope, access.Subject(ctx)).Scan(&visible)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("scope")
	}

	if err != nil {
		return fmt.Errorf("read scope: %w", err)
	}

	return nil
}

func queryRecords(
	ctx context.Context,
	source database.Source,
	statement string,
	arguments ...any,
) ([]record, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read entries: %w", err)
	}

	records, err := pgx.CollectRows(rows, scanRecord)

	if err != nil {
		return nil, fmt.Errorf("read entries: %w", err)
	}

	return records, nil
}

func pageEntries(
	ctx context.Context,
	source database.Source,
	records []record,
	limit int,
	revision int64,
) (generated.EntryPage, error) {
	records, next, err := httpapi.Paginate(records, limit, func(found record) entryPosition {
		return entryPosition{Revision: revision, Path: found.path, ID: *found.entry}
	})

	if err != nil {
		return generated.EntryPage{}, err
	}

	if err := hideSelectors(ctx, source, records); err != nil {
		return generated.EntryPage{}, err
	}

	items := make([]generated.Entry, len(records))

	for index, found := range records {
		items[index] = found.publicEntry()
	}

	return generated.EntryPage{Items: items, NextCursor: next}, nil
}

// hideSelectors removes scopes the caller cannot see from selectors, which would otherwise reveal an ancestor's other
// descendants to someone who only inherits the entry.
func hideSelectors(ctx context.Context, source database.Source, records []record) error {
	statement := "SELECT s.id FROM scopes s WHERE s.id = ANY ($1) AND " + access.ScopedVisible(ctx, "s", 2)

	selected := []uuid.UUID{}

	for _, found := range records {
		selected = append(selected, found.include...)
		selected = append(selected, found.exclude...)
	}

	if len(selected) == 0 {
		return nil
	}

	rows, err := source.Query(ctx, statement, selected, access.Subject(ctx))

	if err != nil {
		return fmt.Errorf("read selected scopes: %w", err)
	}

	scopes, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read selected scopes: %w", err)
	}

	visible := make(map[uuid.UUID]bool, len(scopes))

	for _, scope := range scopes {
		visible[scope] = true
	}

	for index := range records {
		records[index].include = keepVisible(records[index].include, visible)
		records[index].exclude = keepVisible(records[index].exclude, visible)
	}

	return nil
}

func keepVisible(selected []uuid.UUID, visible map[uuid.UUID]bool) []uuid.UUID {
	kept := []uuid.UUID{}

	for _, scope := range selected {
		if visible[scope] {
			kept = append(kept, scope)
		}
	}

	return kept
}
