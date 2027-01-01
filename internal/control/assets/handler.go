// Package assets manages named, versioned files whose bytes are kept in asset storage instead of the database.
package assets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	assetColumns = `a.id, a.scope_id, a.name, a.created_at, a.updated_at, a.archived_at, ` + versionColumns

	versionColumns = `v.asset_id, v.version, v.digest, v.size, v.label, v.object_id IS NOT NULL, v.author_kind,
		v.author_id, v.author_name, v.created_at, v.verification, v.failure, v.source_instance_id,
		v.examination, v.findings, nullif(v.partial, false),
		CASE WHEN v.verification = 'declared' THEN (
			SELECT max(t.verified) FROM asset_uploads u JOIN transfers t ON t.id = u.id
			WHERE u.asset_id = v.asset_id AND u.version = v.version
		) END`

	// stallLimit ends a download whose receiver stopped reading.
	stallLimit = time.Minute

	chunkSize = 256 << 10

	// segmentSize is what one place in the queue is good for, so that a long download lets others in between.
	segmentSize = 16 << 20
)

// Shelf is the storage of assets. New objects go to the assigned profile, and existing ones stay where they are.
type Shelf interface {
	Assigned() bool

	Assign(ctx context.Context) (storage.Place, error)

	Find(ctx context.Context, profile string) (storage.Place, error)
}

// Holding finds the recorded objects of assets for the storage profiles.
var Holding = storage.Holding{
	Live: "SELECT key, size FROM asset_objects WHERE profile = $1 AND discarded_at IS NULL",
	Known: `SELECT key FROM asset_objects WHERE profile = $1
		UNION ALL SELECT object_key FROM transfers
		WHERE profile = $1 AND purpose = '` + purpose + `' AND object_key IS NOT NULL`,
}

// Handler serves assets, uploads, and the retention rule, and deletes what nothing reaches any more.
type Handler struct {
	pool *pgxpool.Pool

	shelf Shelf

	limit int64

	gate access.Gate

	core *transfers.Handler

	logger *slog.Logger

	policies intake.Policies

	// refresher is nil until something keeps bundles.
	refresher Refresher

	// awaiter is nil until something waits for content.
	awaiter Awaiter
}

// NewHandler takes the shelf of assets. Limit bounds one asset in bytes. Core moves the content of uploads. Without
// policies, built-in detection examines them.
func NewHandler(
	pool *pgxpool.Pool,
	shelf Shelf,
	limit int64,
	gate access.Gate,
	core *transfers.Handler,
	policies intake.Policies,
	logger *slog.Logger,
) *Handler {
	handler := &Handler{
		pool: pool, shelf: shelf, limit: limit, gate: gate, core: core, policies: policies, logger: logger,
	}

	core.Adopt(purpose, handler)

	return handler
}

func (handler *Handler) ListAssets(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListAssetsParams,
) {
	ctx := r.Context()

	statement := `
		SELECT ` + assetColumns + ` FROM assets a ` + joinReadable(ctx, 5) + `
		WHERE a.workspace_id = $1 AND ($2::uuid IS NULL OR a.id < $2) AND ($3::uuid IS NULL OR a.scope_id = $3)
			AND ($4 OR a.archived_at IS NULL)
		ORDER BY a.id DESC LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	archived := params.Archived != nil && *params.Archived
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	found, err := collect(
		ctx, handler.pool, scanAsset, statement, workspace, before, params.ScopeID, archived, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.Asset) uuid.UUID {
		return item.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AssetPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetAsset(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.AssetPath,
) {
	ctx := r.Context()

	statement := `
		SELECT ` + assetColumns + ` FROM assets a ` + joinReadable(ctx, 3) + `
		WHERE a.workspace_id = $1 AND a.id = $2`

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)
	found, err := collect(ctx, handler.pool, scanAsset, statement, workspace, id, subject, roles)

	if err == nil && len(found) == 0 {
		err = fault.Missing("asset")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found[0])
}

func (handler *Handler) ListAssetVersions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.AssetPath,
	params generated.ListAssetVersionsParams,
) {
	ctx := r.Context()
	statement := `
		SELECT ` + versionColumns + ` FROM assets a JOIN asset_versions v ON v.asset_id = a.id
		WHERE a.workspace_id = $1 AND a.id = $2 AND ($3::int IS NULL OR v.version < $3)
			AND ` + configuration.ReadableAsset(ctx, 4) + `
		ORDER BY v.version DESC LIMIT $6`

	before, err := httpapi.Position[int](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)
	found, err := collect(ctx, handler.pool, scanVersion, statement, workspace, id, before, subject, roles, limit+1)

	if err == nil && len(found) == 0 && before == nil {
		err = fault.Missing("asset")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(item generated.AssetVersion) int {
		return item.Version
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AssetVersionPage{Items: items, NextCursor: next})
}

func (handler *Handler) ReadAsset(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.AssetPath,
	version int,
) {
	ctx := r.Context()
	statement := `
		SELECT a.name, v.digest, a.scope_id, coalesce(v.examination = 'held', false)
		FROM assets a JOIN asset_versions v ON v.asset_id = a.id
		WHERE a.workspace_id = $1 AND a.id = $2 AND v.version = $3 AND v.object_id IS NOT NULL
			AND ` + configuration.ReadableAsset(ctx, 4)

	var name, digest string
	var scope uuid.UUID
	var withheld bool

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)
	row := handler.pool.QueryRow(ctx, statement, workspace, id, version, subject, roles)
	err := row.Scan(&name, &digest, &scope, &withheld)

	if errors.Is(err, pgx.ErrNoRows) {
		err = fault.Missing("asset content")
	}

	// Until somebody has decided, only those who could have uploaded the credentials may read them.
	if err == nil && withheld {
		err = access.Require(ctx, handler.pool, access.Request{
			Workspace: workspace, Permission: access.ConfigWrite, Scope: scope,
		})
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	address, err := handler.Address(ctx, workspace, digest, name)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	header := w.Header()

	header.Set("Cache-Control", "no-store")

	if address != "" {
		header.Set("Location", address)

		w.WriteHeader(http.StatusTemporaryRedirect)

		return
	}

	header.Set("Content-Disposition", asset.Disposition(name))

	if err := handler.deliver(w, r, workspace, digest, 2); err != nil {
		httpapi.Fail(w, r, err)
	}
}

func (handler *Handler) ArchiveAsset(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.AssetPath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return archiveAsset(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func archiveAsset(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	statement := `
		SELECT a.scope_id, a.name, a.archived_at IS NOT NULL FROM assets a ` + joinReadable(ctx, 3) + `
		WHERE a.workspace_id = $1 AND a.id = $2 FOR UPDATE OF a`

	const archive = "UPDATE assets SET archived_at = now(), updated_at = now() WHERE id = $1"

	var scope uuid.UUID
	var name string
	var archived bool

	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)
	err := tx.QueryRow(ctx, statement, workspace, id, subject, roles).Scan(&scope, &name, &archived)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("asset")
	}

	if err != nil {
		return fmt.Errorf("read asset: %w", err)
	}

	request := access.Request{Workspace: workspace, Permission: access.ConfigWrite, Scope: scope}

	if err := access.Require(ctx, tx, request); err != nil {
		return err
	}

	if archived {
		return nil
	}

	if _, err := tx.Exec(ctx, archive, id); err != nil {
		return fmt.Errorf("archive asset: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "asset.archived",
		Kind:      "asset",
		Resource:  id,
		Scope:     scope,
		Details:   map[string]any{"name": name},
	})
}

// Address returns a short-lived storage address for content the caller may read, or an empty one when only Deliver can
// send it. It authorises nothing.
func (handler *Handler) Address(
	ctx context.Context,
	workspace uuid.UUID,
	digest string,
	name string,
) (string, error) {
	stored, err := handler.findObject(ctx, workspace, digest)

	if err != nil {
		return "", err
	}

	place, err := handler.shelf.Find(ctx, stored.profile)

	if err != nil {
		return "", err
	}

	address, err := place.Locate(ctx, stored.key, name)

	if err != nil {
		return "", unavailable(err)
	}

	return address, nil
}

// Deliver sends the content of a deployment's asset, from the offset of an optional Range header, before anything that
// can wait. It authorises nothing.
func (handler *Handler) Deliver(w http.ResponseWriter, r *http.Request, workspace uuid.UUID, digest string) error {
	return handler.deliver(w, r, workspace, digest, 0)
}

func (handler *Handler) deliver(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	digest string,
	class int,
) error {
	ctx := r.Context()
	stored, err := handler.findObject(ctx, workspace, digest)

	if err != nil {
		return err
	}

	place, err := handler.shelf.Find(ctx, stored.profile)

	if err != nil {
		return err
	}

	control := http.NewResponseController(w)

	// The server watches the connection while it answers, and a deadline would look like a receiver that has left.
	_ = control.SetReadDeadline(time.Time{})

	release, err := handler.core.Occupy(ctx, class, workspace, stored.id)

	if err != nil {
		return err
	}

	defer func() { release() }()

	offset := parseRange(r.Header.Get("Range"), stored.size)
	body, err := place.Open(ctx, stored.key, offset)

	if err != nil {
		return unavailable(err)
	}

	defer body.Close()

	status := http.StatusOK
	header := w.Header()

	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.FormatInt(stored.size-offset, 10))
	header.Set("Accept-Ranges", "bytes")
	header.Set("ETag", strconv.Quote(digest))

	if offset > 0 {
		status = http.StatusPartialContent

		header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, stored.size-1, stored.size))
	}

	w.WriteHeader(status)

	buffer := make([]byte, chunkSize)
	sent := 0

	for {
		if sent >= segmentSize {
			release()

			sent = 0

			if release, err = handler.occupy(ctx, class, workspace, stored.id); err != nil {
				return nil
			}
		}

		count, err := body.Read(buffer)

		sent += count

		if count > 0 {
			if handler.core.Throttle(ctx, count) != nil {
				return nil
			}

			// The server's own deadline suits small responses, and a fixed one cannot suit every size.
			_ = control.SetWriteDeadline(time.Now().Add(stallLimit))

			// The receiver has gone if this fails, and the status is already sent.
			if _, failure := w.Write(buffer[:count]); failure != nil {
				return nil
			}
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			handler.logger.WarnContext(ctx, "Reading an asset failed part of the way.", "error", err)

			// Ending the connection is the only way left to say that the response is incomplete.
			panic(http.ErrAbortHandler)
		}
	}
}

// occupy waits for as long as it takes, because the response has already begun.
func (handler *Handler) occupy(
	ctx context.Context,
	class int,
	workspace uuid.UUID,
	work uuid.UUID,
) (func(), error) {
	for {
		release, err := handler.core.Occupy(ctx, class, workspace, work)

		if err == nil {
			return release, nil
		}

		if ctx.Err() != nil {
			return func() {}, ctx.Err()
		}
	}
}

// parseRange supports the only form a resumed download needs. Anything else starts from the beginning, as RFC 9110
// allows.
func parseRange(header string, size int64) int64 {
	after, found := strings.CutPrefix(header, "bytes=")
	start, open := strings.CutSuffix(after, "-")

	if !found || !open {
		return 0
	}

	offset, err := strconv.ParseInt(start, 10, 64)

	if err != nil || offset < 0 || offset >= size {
		return 0
	}

	return offset
}

// object is stored content. Its key ends with its ID, so new content never reuses the key of deleted content.
type object struct {
	id uuid.UUID

	size int64

	profile string

	key string
}

func (handler *Handler) findObject(ctx context.Context, workspace uuid.UUID, digest string) (object, error) {
	const statement = `
		SELECT id, size, profile, key FROM asset_objects
		WHERE workspace_id = $1 AND digest = $2 AND discarded_at IS NULL`

	var found object

	row := handler.pool.QueryRow(ctx, statement, workspace, digest)
	err := row.Scan(&found.id, &found.size, &found.profile, &found.key)

	if errors.Is(err, pgx.ErrNoRows) {
		return object{}, fault.Missing("asset content")
	}

	if err != nil {
		return object{}, fmt.Errorf("read asset object: %w", err)
	}

	return found, nil
}

func unavailable(err error) error {
	return storage.Unavailable(
		"asset_storage_unavailable", "Asset storage could not complete the request. Try again.", err,
	)
}

// joinReadable adds the newest version, v, that the caller may read, and drops an asset, a, without one.
func joinReadable(ctx context.Context, first int) string {
	return `JOIN LATERAL (
			SELECT * FROM asset_versions v
			WHERE v.asset_id = a.id AND ` + configuration.ReadableAsset(ctx, first) + `
			ORDER BY v.version DESC LIMIT 1
		) v ON true`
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
		return nil, fmt.Errorf("query assets: %w", err)
	}

	items, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("query assets: %w", err)
	}

	return items, nil
}

func versionFields(found *generated.AssetVersion) []any {
	return []any{
		&found.AssetID, &found.Version, &found.Digest, &found.Size, &found.Label, &found.Available, &found.Author.Kind,
		&found.Author.ID, &found.Author.Name, &found.CreatedAt, &found.Verification, &found.Failure,
		&found.SourceInstanceID, &found.Examination, &found.Findings, &found.Partial, &found.Verified,
	}
}

func scanVersion(row pgx.CollectableRow) (generated.AssetVersion, error) {
	var found generated.AssetVersion

	err := row.Scan(versionFields(&found)...)

	return found, err
}

func scanAsset(row pgx.CollectableRow) (generated.Asset, error) {
	var found generated.Asset

	fields := []any{
		&found.ID, &found.ScopeID, &found.Name, &found.CreatedAt, &found.UpdatedAt, &found.ArchivedAt,
	}

	err := row.Scan(append(fields, versionFields(&found.Latest)...)...)

	return found, err
}
