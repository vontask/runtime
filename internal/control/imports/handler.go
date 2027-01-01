package imports

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/storage"
)

// presented reads imports, i, with their progress. Lines without a transfer have nothing of their own on its way.
const presented = `
	SELECT i.id, i.profile, i.commit_id, i.label, i.trial, i.state, i.reason, i.code, i.author_kind, i.author_id,
		i.author_name, i.created_at, i.expires_at, i.finished_at, p.files, p.published, p.blocked, p.size, p.received
	FROM asset_imports i CROSS JOIN LATERAL (
		SELECT count(*) FILTER (WHERE e.state <> 'expanded') AS files,
			count(*) FILTER (WHERE e.state = 'published') AS published,
			count(*) FILTER (WHERE e.state = 'blocked') AS blocked,
			coalesce(sum(e.size) FILTER (WHERE e.state <> 'blocked' AND NOT e.directory), 0)::bigint AS size,
			coalesce(sum(CASE e.state WHEN 'published' THEN e.size WHEN 'running' THEN t.received END), 0)::bigint
				AS received
		FROM asset_import_entries e LEFT JOIN transfers t ON e.state = 'running' AND t.id = e.transfer_id
		WHERE e.import_id = i.id
	) p`

// visible is true for an import, i, of the acting author, or for which they hold the permission at every scope. The
// parameters are the acting author's ID and the caller's roles.
func visible(ctx context.Context, first int) string {
	return fmt.Sprintf(`((i.author_kind = '%s' AND i.author_id = $%d) OR NOT EXISTS (
		SELECT 1 FROM unnest(i.scopes) AS place (id) WHERE NOT %s))`,
		access.Author(ctx).Kind, first, access.ScopedClause(ctx, "place.id", "NULL::uuid", first))
}

func (handler *Handler) ListAssetImports(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListAssetImportsParams,
) {
	ctx := r.Context()
	statement := presented + `
		WHERE i.workspace_id = $1 AND ($2::uuid IS NULL OR i.id < $2) AND ` + visible(ctx, 3) + `
		ORDER BY i.id DESC LIMIT $5`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigWrite); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Author(ctx).ID
	roles := access.Allowed(ctx, access.ConfigWrite)
	found, err := collect(ctx, handler.pool, scanImport, statement, workspace, before, subject, roles, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.AssetImport) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AssetImportPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateAssetImport(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.AssetImportCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	created, err := handler.create(ctx, workspace, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.wake()

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) create(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.AssetImportCreate,
) (generated.AssetImport, error) {
	entries, scopes, err := handler.convert(body)

	if err != nil {
		return generated.AssetImport{}, err
	}

	for _, scope := range scopes {
		request := access.Request{Workspace: workspace, Permission: access.ConfigWrite, Scope: scope}

		if err := access.Require(ctx, handler.pool, request); err != nil {
			return generated.AssetImport{}, err
		}
	}

	// A missing profile is the caller's to correct now, not something to wait for.
	if _, err := handler.shelf.Find(ctx, workspace, body.Profile); err != nil {
		return generated.AssetImport{}, err
	}

	if !value(body.DryRun) {
		if _, err := handler.content.PlaceArrival(ctx); err != nil {
			return generated.AssetImport{}, err
		}
	}

	content, err := json.Marshal(body)

	if err != nil {
		return generated.AssetImport{}, fmt.Errorf("encode import: %w", err)
	}

	sum := sha256.Sum256(content)

	var id uuid.UUID

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		id, err = handler.record(ctx, tx, workspace, body, hex.EncodeToString(sum[:]), scopes, entries)

		return err
	})

	if err != nil {
		return generated.AssetImport{}, err
	}

	return handler.read(ctx, workspace, id)
}

// convert checks the pointers, which come from a repository that anybody may have written to.
func (handler *Handler) convert(body generated.AssetImportCreate) ([]*entry, []uuid.UUID, error) {
	if len(body.Pointers) > handler.entries {
		return nil, nil, fault.New(
			http.StatusRequestEntityTooLarge, codeCrowded, "The import has more files than this installation allows.",
		).Detailed(map[string]any{"setting": "RUNTIME_ARCHIVE_ENTRIES", "limit": handler.entries})
	}

	entries := make([]*entry, len(body.Pointers))

	var scopes []uuid.UUID

	for index, pointer := range body.Pointers {
		refuse := func(field string, message string) error {
			return fault.Invalid(message).Detailed(map[string]any{"field": fmt.Sprintf("pointers.%d.%s", index, field)})
		}

		if pointer.ScopeID == uuid.Nil {
			return nil, nil, fault.Missing("scope")
		}

		if !contained(pointer.Path) {
			return nil, nil, refuse("path", "The path of a pointer is absolute or leaves the repository.")
		}

		digest, directory := strings.CutSuffix(value(pointer.Md5), directorySuffix)

		converted := &entry{
			position: index + 1, scope: pointer.ScopeID, path: pointer.Path, name: value(pointer.Name), digest: digest,
			directory: directory, legacy: value(pointer.Legacy), size: pointer.Size, state: entryPending,
		}

		if converted.name == "" {
			converted.name = title(path.Base(pointer.Path), false)
		}

		if pointer.Problem != nil {
			converted.state, converted.code = "blocked", string(*pointer.Problem)
		} else if digest == "" {
			return nil, nil, refuse("md5", "A pointer needs a digest or a problem.")
		}

		if !slices.Contains(scopes, pointer.ScopeID) {
			scopes = append(scopes, pointer.ScopeID)
		}

		entries[index] = converted
	}

	return entries, scopes, nil
}

func (handler *Handler) record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.AssetImportCreate,
	fingerprint string,
	scopes []uuid.UUID,
	entries []*entry,
) (uuid.UUID, error) {
	const serialise = "SELECT pg_advisory_xact_lock(hashtextextended('asset_imports' || $1::text, 0))"

	const repeat = `
		SELECT id FROM asset_imports
		WHERE workspace_id = $1 AND author_id = $2 AND fingerprint = $3 AND finished_at IS NULL`

	const count = "SELECT count(*) FROM asset_imports WHERE workspace_id = $1 AND finished_at IS NULL"

	const create = `
		INSERT INTO asset_imports (id, workspace_id, profile, commit_id, label, trial, fingerprint, scopes, author_kind,
			author_id, author_name, owner_id, owner_name, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, nullif($13, ''), now() + $14::interval)`

	if _, err := tx.Exec(ctx, serialise, workspace); err != nil {
		return uuid.Nil, fmt.Errorf("lock imports: %w", err)
	}

	var known uuid.UUID

	author := access.Author(ctx)
	err := tx.QueryRow(ctx, repeat, workspace, author.ID, fingerprint).Scan(&known)

	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return known, err
	}

	if err := storage.Retain(ctx, tx, workspace, body.Profile); err != nil {
		return uuid.Nil, err
	}

	var open int

	if err := tx.QueryRow(ctx, count, workspace).Scan(&open); err != nil {
		return uuid.Nil, fmt.Errorf("count imports: %w", err)
	}

	if open >= openLimit {
		return uuid.Nil, fault.New(
			http.StatusTooManyRequests, "import_limit",
			"This workspace has too many unfinished imports. Wait for one or cancel it first.",
		).Detailed(map[string]any{"limit": openLimit})
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create import ID: %w", err)
	}

	trial := value(body.DryRun)

	_, err = tx.Exec(
		ctx, create, id, workspace, body.Profile, body.Commit, body.Label, trial, fingerprint, scopes, author.Kind,
		author.ID, author.Name, optional(author.Owner), author.OwnerName, handler.core.Lifetime(),
	)

	if err != nil {
		return uuid.Nil, fmt.Errorf("create import: %w", err)
	}

	if err := insert(ctx, tx, workspace, id, entries); err != nil {
		return uuid.Nil, err
	}

	record := summary{
		id: id, workspace: workspace, profile: body.Profile, commit: body.Commit, trial: trial, scopes: scopes,
	}.describe("import.created")

	record.Details["pointers"] = len(entries)

	return id, audit.Write(ctx, tx, record)
}

func (handler *Handler) GetAssetImport(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportPath,
) {
	found, err := handler.read(r.Context(), workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

// read returns an import that the caller may see.
func (handler *Handler) read(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (generated.AssetImport, error) {
	statement := presented + " WHERE i.workspace_id = $1 AND i.id = $2 AND " + visible(ctx, 3)

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigWrite); err != nil {
		return generated.AssetImport{}, err
	}

	found, err := collect(
		ctx, handler.pool, scanImport, statement, workspace, id, access.Author(ctx).ID,
		access.Allowed(ctx, access.ConfigWrite),
	)

	if err != nil {
		return generated.AssetImport{}, err
	}

	if len(found) == 0 {
		return generated.AssetImport{}, fault.Missing("import")
	}

	return found[0], nil
}

func (handler *Handler) CancelAssetImport(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportPath,
) {
	ctx := r.Context()
	_, err := handler.read(ctx, workspace, id)

	if err == nil {
		err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return handler.cancel(ctx, tx, workspace, id)
		})
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) cancel(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	const statement = `
		SELECT profile, commit_id, trial, scopes, finished_at IS NOT NULL FROM asset_imports
		WHERE workspace_id = $1 AND id = $2 FOR UPDATE`

	ending := summary{id: id, workspace: workspace, state: stateCancelled}

	var ended bool

	err := tx.QueryRow(ctx, statement, workspace, id).
		Scan(&ending.profile, &ending.commit, &ending.trial, &ending.scopes, &ended)

	if err != nil {
		return fmt.Errorf("lock import: %w", err)
	}

	if ended {
		return fault.Conflict("import_ended", "The import has already ended.")
	}

	return handler.conclude(ctx, tx, ending)
}

func (handler *Handler) ListAssetImportEntries(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ImportPath,
	params generated.ListAssetImportEntriesParams,
) {
	const statement = `
		SELECT position, scope_id, path, name, CASE WHEN directory THEN md5 || '.dir' ELSE md5 END, directory, size,
			state, code, stored, converted, transfer_id, asset_id, version
		FROM asset_import_entries
		WHERE import_id = $1 AND position > $2 AND ($3::text IS NULL OR state = $3)
		ORDER BY position LIMIT $4`

	type line struct {
		position int
		shown    generated.AssetImportEntry
	}

	ctx := r.Context()

	if _, err := handler.read(ctx, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[int](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	found, err := collect(ctx, handler.pool, func(row pgx.CollectableRow) (line, error) {
		var found line

		shown := &found.shown
		err := row.Scan(
			&found.position, &shown.ScopeID, &shown.Path, &shown.Name, &shown.Md5, &shown.Directory, &shown.Size,
			&shown.State, &shown.Code, &shown.Stored, &shown.Converted, &shown.TransferID, &shown.AssetID,
			&shown.Version,
		)

		return found, err
	}, statement, id, value(after), params.State, limit+1)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	lines, next, err := httpapi.Paginate(found, limit, func(item line) int {
		return item.position
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.AssetImportEntry, len(lines))

	for index, item := range lines {
		items[index] = item.shown
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AssetImportEntryPage{Items: items, NextCursor: next})
}

// clean forgets old reports. What is known about the storage of DVC stays, because its keys name their content.
func (handler *Handler) clean(ctx context.Context) error {
	const statement = "DELETE FROM asset_imports WHERE finished_at < now() - $1::interval"

	if _, err := handler.pool.Exec(ctx, statement, retention); err != nil {
		return fmt.Errorf("remove finished imports: %w", err)
	}

	return nil
}

func collect[Item any](
	ctx context.Context,
	source database.Source,
	scan pgx.RowToFunc[Item],
	statement string,
	arguments ...any,
) ([]Item, error) {
	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("query imports: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("query imports: %w", err)
	}

	return items, nil
}

func scanImport(row pgx.CollectableRow) (generated.AssetImport, error) {
	var found generated.AssetImport

	err := row.Scan(
		&found.ID, &found.Profile, &found.Commit, &found.Label, &found.DryRun, &found.State, &found.Reason, &found.Code,
		&found.Author.Kind, &found.Author.ID, &found.Author.Name, &found.CreatedAt, &found.ExpiresAt, &found.FinishedAt,
		&found.Files, &found.Published, &found.Blocked, &found.Size, &found.Received,
	)

	return found, err
}
