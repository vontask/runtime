package releases

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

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
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const releaseColumns = `r.id, r.application_id, r.environment_id, r.revision, r.digest, r.file_count, r.author_kind,
	r.author_id, r.author_name, r.created_at, r.expired_at`

// Handler serves releases and creates them from published revisions.
type Handler struct {
	pool *pgxpool.Pool
}

func NewHandler(pool *pgxpool.Pool) *Handler {
	return &Handler{pool: pool}
}

func (handler *Handler) ListReleases(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListReleasesParams,
) {
	ctx := r.Context()

	statement := `
		SELECT ` + releaseColumns + ` FROM releases r
		WHERE r.workspace_id = $1 AND ($2::uuid IS NULL OR r.id < $2)
			AND ($3::uuid IS NULL OR r.application_id = $3) AND ($4::uuid IS NULL OR r.environment_id = $4)
			AND ` + access.ScopedClause(ctx, "r.application_id", "r.environment_id", 5) + `
		ORDER BY r.id DESC LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ReleaseRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ReleaseRead)

	rows, err := handler.pool.Query(
		ctx, statement, workspace, before, params.ApplicationID, params.EnvironmentID, subject, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list releases: %w", err))

		return
	}

	releases, err := pgx.CollectRows(rows, scanRelease)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list releases: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(releases, limit, func(release generated.Release) uuid.UUID {
		return release.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ReleasePage{Items: items, NextCursor: next})
}

// EnsureRelease creates a release from one revision as the context's principal. A repeated key returns the release
// that was created first. It is the work behind CreateRelease, for callers inside the control plane.
func (handler *Handler) EnsureRelease(
	ctx context.Context,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	revision int64,
	key string,
) (generated.Release, error) {
	var created generated.Release

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = Create(ctx, tx, workspace, generated.ReleaseCreate{
			ApplicationID: application, EnvironmentID: environment, Revision: &revision,
		}, &key)

		return err
	})

	return created, err
}

func (handler *Handler) CreateRelease(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.CreateReleaseParams,
) {
	ctx := r.Context()

	var body generated.ReleaseCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created generated.Release

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = Create(ctx, tx, workspace, body, params.IdempotencyKey)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

// Create does the work of CreateRelease inside the transaction of a caller. It authorises the current principal and
// returns the existing release when the key is repeated.
func Create(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.ReleaseCreate,
	key *string,
) (generated.Release, error) {
	const archived = "SELECT archived_at IS NOT NULL FROM environments WHERE workspace_id = $1 AND id = $2"

	err := configuration.RequireApplication(ctx, tx, access.Request{
		Workspace:   workspace,
		Permission:  access.ReleaseCreate,
		Scope:       body.ApplicationID,
		Environment: &body.EnvironmentID,
	})

	if err != nil {
		return generated.Release{}, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Release{}, fmt.Errorf("create release ID: %w", err)
	}

	id, fresh, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace,
		Action:    "release.create",
		Key:       key,
		Body:      body,
		Resource:  id,
	})

	if err != nil {
		return generated.Release{}, err
	}

	if !fresh {
		return findRelease(ctx, tx, workspace, id)
	}

	var closed bool

	if err := tx.QueryRow(ctx, archived, workspace, body.EnvironmentID).Scan(&closed); err != nil {
		return generated.Release{}, fmt.Errorf("read environment: %w", err)
	}

	if closed {
		return generated.Release{}, fault.Conflict("environment_archived", "This environment is archived.")
	}

	resolved, err := configuration.ResolveRevision(
		ctx, tx, workspace, body.ApplicationID, body.EnvironmentID, body.Revision,
	)

	if err != nil {
		return generated.Release{}, err
	}

	return recordRelease(ctx, tx, workspace, id, body, resolved)
}

// Store creates a release from a resolved revision for a caller inside Runtime, who decides whether it may exist. The
// current principal becomes its author.
func Store(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	resolved configuration.Resolution,
) (generated.Release, error) {
	id, err := uuid.NewV7()

	if err != nil {
		return generated.Release{}, fmt.Errorf("create release ID: %w", err)
	}

	body := generated.ReleaseCreate{ApplicationID: application, EnvironmentID: environment}

	return recordRelease(ctx, tx, workspace, id, body, resolved)
}

func recordRelease(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.ReleaseCreate,
	resolved configuration.Resolution,
) (generated.Release, error) {
	if err := storeRelease(ctx, tx, workspace, id, body, resolved); err != nil {
		return generated.Release{}, err
	}

	created, err := findRelease(ctx, tx, workspace, id)

	if err != nil {
		return generated.Release{}, err
	}

	return created, audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "release.created",
		Kind:        "release",
		Resource:    id,
		Scope:       body.ApplicationID,
		Environment: &body.EnvironmentID,
		Details:     map[string]any{"revision": created.Revision, "digest": created.Digest},
	})
}

// storeRelease writes content before the rows that refer to it. Foreign keys reject a release with missing content.
func storeRelease(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.ReleaseCreate,
	resolved configuration.Resolution,
) error {
	const insertRelease = `
		INSERT INTO releases (id, workspace_id, application_id, environment_id, revision, digest, manifest, file_count,
			author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`

	const insertFiles = `
		INSERT INTO release_files (workspace_id, release_id, path, digest)
		SELECT $1, $2, file.path, file.digest FROM unnest($3::text[], $4::text[]) AS file (path, digest)`

	const insertSecrets = `
		INSERT INTO release_secrets (workspace_id, release_id, variable, secret_id, version)
		SELECT $1, $2, used.variable, used.secret, used.version
		FROM unnest($3::text[], $4::uuid[], $5::int[]) AS used (variable, secret, version)`

	manifest := resolved.Result.Manifest
	content, digest, err := release.EncodeManifest(manifest)

	if err != nil {
		return err
	}

	if err := storeContent(ctx, tx, workspace, resolved.Result.Content); err != nil {
		return err
	}

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx,
		insertRelease,
		id,
		workspace,
		body.ApplicationID,
		body.EnvironmentID,
		resolved.Revision,
		digest,
		content,
		len(manifest.Files),
		author.Kind,
		author.Identifier(),
		author.Name,
	)

	if err != nil {
		return fmt.Errorf("create release: %w", err)
	}

	paths := make([]string, 0, len(manifest.Files))
	digests := make([]string, 0, len(manifest.Files))

	for _, file := range manifest.Files {
		if !file.Asset {
			paths = append(paths, file.Path)
			digests = append(digests, file.Digest)
		}
	}

	if _, err := tx.Exec(ctx, insertFiles, workspace, id, paths, digests); err != nil {
		return fmt.Errorf("record release files: %w", err)
	}

	if err := storeAssets(ctx, tx, workspace, id, resolved.Result.Assets); err != nil {
		return err
	}

	var names, secrets []string
	var versions []int

	for _, variable := range manifest.Variables {
		if variable.Secret != nil {
			names = append(names, variable.Name)
			secrets = append(secrets, variable.Secret.ID)
			versions = append(versions, variable.Secret.Version)
		}
	}

	if _, err := tx.Exec(ctx, insertSecrets, workspace, id, names, secrets, versions); err != nil {
		return fmt.Errorf("record release secrets: %w", err)
	}

	return storeMetrics(ctx, tx, id, manifest.Workload.Metrics)
}

// storeMetrics records which metrics the release declares, so that a missing one can be told apart from one that nobody
// expects.
func storeMetrics(ctx context.Context, tx pgx.Tx, id uuid.UUID, declared *release.Metrics) error {
	const insert = `
		INSERT INTO release_metrics (release_id, name, unit, kind, interval_seconds)
		SELECT $1, metric.name, metric.unit, metric.kind, $5
		FROM unnest($2::text[], $3::text[], $4::text[]) AS metric (name, unit, kind)`

	if declared == nil {
		return nil
	}

	var names, units, kinds []string

	for name, metric := range declared.Values {
		names = append(names, name)
		units = append(units, metric.Unit)
		kinds = append(kinds, metric.Variety())
	}

	if _, err := tx.Exec(ctx, insert, id, names, units, kinds, int(declared.Interval().Seconds())); err != nil {
		return fmt.Errorf("record release metrics: %w", err)
	}

	return nil
}

// storeAssets records which asset versions the release needs, which is what keeps their content.
func storeAssets(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	used map[string]resolve.Asset,
) error {
	const insert = `
		INSERT INTO release_assets (workspace_id, release_id, path, asset_id, version, digest)
		SELECT $1, $2, file.path, file.asset, file.version, file.digest
		FROM unnest($3::text[], $4::uuid[], $5::int[], $6::text[]) AS file (path, asset, version, digest)`

	if len(used) == 0 {
		return nil
	}

	var assets []uuid.UUID
	var paths, digests []string
	var versions []int

	for path, asset := range used {
		parsed, err := uuid.Parse(asset.ID)

		if err != nil {
			return fmt.Errorf("read asset ID: %w", err)
		}

		assets = append(assets, parsed)
		paths = append(paths, path)
		digests = append(digests, asset.Digest)
		versions = append(versions, asset.Version)
	}

	if err := configuration.HoldAssets(ctx, tx, assets, versions); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, insert, workspace, id, paths, assets, versions, digests); err != nil {
		return fmt.Errorf("record release assets: %w", err)
	}

	return nil
}

// storeContent sends only the blobs the workspace lacks. Most files already exist because an entry authored them.
func storeContent(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, content map[string][]byte) error {
	const statement = `
		SELECT wanted.digest FROM unnest($2::text[]) AS wanted (digest)
		WHERE NOT EXISTS (SELECT 1 FROM blobs b WHERE b.workspace_id = $1 AND b.digest = wanted.digest)
		ORDER BY wanted.digest COLLATE "C"`

	rows, err := tx.Query(ctx, statement, workspace, slices.Collect(maps.Keys(content)))

	if err != nil {
		return fmt.Errorf("read stored content: %w", err)
	}

	missing, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		return fmt.Errorf("read stored content: %w", err)
	}

	for _, digest := range missing {
		if _, err := configuration.StoreBlob(ctx, tx, workspace, content[digest]); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) GetRelease(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ReleaseID,
) {
	found, err := readableRelease(r.Context(), handler.pool, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

func (handler *Handler) GetManifest(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ReleaseID,
) {
	ctx := r.Context()

	if _, err := readableRelease(ctx, handler.pool, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	stored, err := LoadManifest(ctx, handler.pool, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, stored.Manifest)
}

func (handler *Handler) ReadRelease(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.ReleaseID,
	params generated.ReadReleaseParams,
) {
	const statement = `
		SELECT digest, false FROM release_files WHERE workspace_id = $1 AND release_id = $2 AND path = $3
		UNION ALL
		SELECT digest, true FROM release_assets WHERE workspace_id = $1 AND release_id = $2 AND path = $3`

	ctx := r.Context()

	if _, err := readableRelease(ctx, handler.pool, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// PostgreSQL rejects some text, such as a null byte, that no stored path can contain.
	if release.CheckPath(params.Path) != nil {
		httpapi.Fail(w, r, fault.Missing("file"))

		return
	}

	var digest string
	var stored bool

	err := handler.pool.QueryRow(ctx, statement, workspace, id, params.Path).Scan(&digest, &stored)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("file"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read release file: %w", err))

		return
	}

	if stored {
		httpapi.Fail(w, r, configuration.StoredElsewhere())

		return
	}

	content, err := configuration.ReadBlob(ctx, handler.pool, workspace, digest)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	configuration.WriteContent(w, digest, content)
}

// readableRelease hides a release from callers who may not read its application and environment.
func readableRelease(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Release, error) {
	found, err := findRelease(ctx, source, workspace, id)

	if err != nil {
		return generated.Release{}, err
	}

	held, err := access.Held(ctx, source, access.Request{
		Workspace:   workspace,
		Scope:       found.ApplicationID,
		Environment: &found.EnvironmentID,
	})

	if err != nil {
		return generated.Release{}, err
	}

	if !slices.Contains(held, access.ReleaseRead) {
		return generated.Release{}, fault.Missing("release")
	}

	return found, nil
}

func findRelease(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Release, error) {
	const statement = "SELECT " + releaseColumns + " FROM releases r WHERE r.workspace_id = $1 AND r.id = $2"

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return generated.Release{}, fmt.Errorf("read release: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanRelease)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Release{}, fault.Missing("release")
	}

	if err != nil {
		return generated.Release{}, fmt.Errorf("read release: %w", err)
	}

	return found, nil
}

func scanRelease(row pgx.CollectableRow) (generated.Release, error) {
	var found generated.Release

	err := row.Scan(
		&found.ID,
		&found.ApplicationID,
		&found.EnvironmentID,
		&found.Revision,
		&found.Digest,
		&found.FileCount,
		&found.Author.Kind,
		&found.Author.ID,
		&found.Author.Name,
		&found.CreatedAt,
		&found.ExpiredAt,
	)

	return found, err
}
