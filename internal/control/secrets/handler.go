package secrets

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
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/release"
)

// secretColumns include whether no published variable refers to the secret.
const secretColumns = `s.id, s.scope_id, s.environment_id, s.name, s.latest_version, NOT EXISTS (
		SELECT 1 FROM entry_versions used JOIN entries live ON live.id = used.entry_id AND live.revision = used.revision
		WHERE used.secret_id = s.id AND NOT used.deleted
	), s.created_at, s.updated_at`

// Handler serves secret metadata, accepts new values, and reveals them to administrators.
type Handler struct {
	pool *pgxpool.Pool

	vault *Vault

	ring *keyring.Ring
}

func NewHandler(pool *pgxpool.Pool, vault *Vault, ring *keyring.Ring) *Handler {
	return &Handler{pool: pool, vault: vault, ring: ring}
}

func (handler *Handler) ListSecrets(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListSecretsParams,
) {
	ctx := r.Context()

	statement := `
		SELECT ` + secretColumns + ` FROM secrets s
		WHERE s.workspace_id = $1 AND s.latest_version > 0 AND ($2::uuid IS NULL OR s.id > $2) AND ($3::uuid IS NULL OR s.scope_id = $3)
			AND NOT EXISTS (SELECT 1 FROM scopes held WHERE held.id = s.scope_id AND held.deleted_at IS NOT NULL)
			AND ` + access.ScopedClause(ctx, "s.scope_id", "s.environment_id", 4) + `
		ORDER BY s.id LIMIT $6`

	if err := access.Anywhere(ctx, handler.pool, workspace, access.SecretRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.SecretRead)

	rows, err := handler.pool.Query(ctx, statement, workspace, after, params.ScopeID, subject, roles, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list secrets: %w", err))

		return
	}

	secrets, err := pgx.CollectRows(rows, scanSecret)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list secrets: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(secrets, limit, func(secret generated.Secret) uuid.UUID {
		return secret.ID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.SecretPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateSecret(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.SecretCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var secret generated.Secret

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		secret, err = handler.addSecret(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, secret)
}

func (handler *Handler) addSecret(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.SecretCreate,
) (generated.Secret, error) {
	const statement = `
		INSERT INTO secrets AS s (id, workspace_id, scope_id, environment_id, name, latest_version)
		VALUES ($1, $2, $3, $4, $5, 1) ON CONFLICT DO NOTHING RETURNING ` + secretColumns

	if body.ScopeID == uuid.Nil {
		return generated.Secret{}, fault.Missing("scope")
	}

	request := access.Request{
		Workspace:   workspace,
		Permission:  access.SecretWrite,
		Scope:       body.ScopeID,
		Environment: body.EnvironmentID,
	}

	if err := access.Require(ctx, tx, request); err != nil {
		return generated.Secret{}, err
	}

	if strings.ContainsFunc(body.Name, unicode.IsControl) {
		return generated.Secret{}, fault.Invalid("A secret name cannot contain control characters.")
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Secret{}, fmt.Errorf("create secret ID: %w", err)
	}

	rows, err := tx.Query(ctx, statement, id, workspace, body.ScopeID, body.EnvironmentID, body.Name)

	if err != nil {
		return generated.Secret{}, fmt.Errorf("create secret: %w", err)
	}

	secret, err := pgx.CollectExactlyOneRow(rows, scanSecret)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Secret{}, fault.Conflict(
			"secret_exists", "A secret with that name already exists in this application, group, or workspace and environment.",
		)
	}

	if err != nil {
		return generated.Secret{}, fmt.Errorf("create secret: %w", err)
	}

	if err := handler.vault.store(ctx, tx, identity{workspace: workspace, secret: id, version: 1}, body.Value); err != nil {
		return generated.Secret{}, err
	}

	return secret, recordSecret(ctx, tx, workspace, secret, 1, "secret.created")
}

func (handler *Handler) GetSecret(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.SecretID,
) {
	secret, err := findSecret(r.Context(), handler.pool, workspace, id, access.SecretRead)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, secret)
}

func (handler *Handler) ListVersions(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.SecretID,
	params generated.ListVersionsParams,
) {
	const statement = `
		SELECT version, author_kind, author_id, author_name, created_at FROM secret_versions
		WHERE workspace_id = $1 AND secret_id = $2 AND ($3::int IS NULL OR version < $3)
		ORDER BY version DESC LIMIT $4`

	ctx := r.Context()

	if _, err := findSecret(ctx, handler.pool, workspace, id, access.SecretRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[int32](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	rows, err := handler.pool.Query(ctx, statement, workspace, id, before, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list secret versions: %w", err))

		return
	}

	versions, err := pgx.CollectRows(rows, scanVersion)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list secret versions: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(versions, limit, func(version generated.Version) int {
		return version.Version
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.VersionPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateVersion(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.SecretID,
) {
	ctx := r.Context()

	var body generated.VersionCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var version generated.Version

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		version, err = handler.addVersion(ctx, tx, workspace, id, body.Value)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, version)
}

func (handler *Handler) addVersion(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	value string,
) (generated.Version, error) {
	const advance = `
		UPDATE secrets SET latest_version = latest_version + 1, updated_at = now()
		WHERE workspace_id = $1 AND id = $2 RETURNING latest_version`

	const read = `
		SELECT version, author_kind, author_id, author_name, created_at FROM secret_versions
		WHERE workspace_id = $1 AND secret_id = $2 AND version = $3`

	secret, err := findSecret(ctx, tx, workspace, id, access.SecretWrite)

	if err != nil {
		return generated.Version{}, err
	}

	var number int

	// The update holds the row until commit, so concurrent writers receive different numbers.
	if err := tx.QueryRow(ctx, advance, workspace, id).Scan(&number); err != nil {
		return generated.Version{}, fmt.Errorf("advance secret version: %w", err)
	}

	if err := handler.vault.store(ctx, tx, identity{workspace: workspace, secret: id, version: number}, value); err != nil {
		return generated.Version{}, err
	}

	rows, err := tx.Query(ctx, read, workspace, id, number)

	if err != nil {
		return generated.Version{}, fmt.Errorf("read secret version: %w", err)
	}

	version, err := pgx.CollectExactlyOneRow(rows, scanVersion)

	if err != nil {
		return generated.Version{}, fmt.Errorf("read secret version: %w", err)
	}

	return version, recordSecret(ctx, tx, workspace, secret, number, "secret.rotated")
}

func (handler *Handler) RevealVersion(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.SecretID,
	version int,
) {
	ctx := r.Context()

	var value string

	// The value leaves only after its audit record commits.
	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		value, err = handler.revealValue(ctx, tx, workspace, id, version)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, generated.VersionRevealed{Version: version, Value: value})
}

func (handler *Handler) revealValue(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	version int,
) (string, error) {
	secret, err := findSecret(ctx, tx, workspace, id, access.SecretReveal)

	if err != nil {
		return "", err
	}

	if version > secret.LatestVersion {
		return "", fault.Missing("secret version")
	}

	reference := release.Secret{ID: id.String(), Version: version}
	values, err := handler.vault.Open(ctx, tx, workspace, []release.Secret{reference})

	if err != nil {
		return "", err
	}

	return values[reference], recordSecret(ctx, tx, workspace, secret, version, "secret.revealed")
}

// findSecret hides a secret from callers who cannot read its name and refuses those who lack the permission.
func findSecret(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	permission access.Permission,
) (generated.Secret, error) {
	// A secret without a version belongs to a live change that has not been published.
	const statement = "SELECT " + secretColumns +
		" FROM secrets s WHERE s.workspace_id = $1 AND s.id = $2 AND s.latest_version > 0"

	rows, err := source.Query(ctx, statement, workspace, id)

	if err != nil {
		return generated.Secret{}, fmt.Errorf("read secret: %w", err)
	}

	secret, err := pgx.CollectExactlyOneRow(rows, scanSecret)

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.Secret{}, fault.Missing("secret")
	}

	if err != nil {
		return generated.Secret{}, fmt.Errorf("read secret: %w", err)
	}

	held, err := access.Held(ctx, source, access.Request{
		Workspace:   workspace,
		Scope:       secret.ScopeID,
		Environment: secret.EnvironmentID,
	})

	if err != nil {
		return generated.Secret{}, err
	}

	if !slices.Contains(held, access.SecretRead) {
		return generated.Secret{}, fault.Missing("secret")
	}

	if !slices.Contains(held, permission) {
		return generated.Secret{}, fault.Forbidden("You need the " + string(permission) + " permission here.")
	}

	return secret, nil
}

func recordSecret(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	secret generated.Secret,
	version int,
	action string,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      action,
		Kind:        "secret",
		Resource:    secret.ID,
		Scope:       secret.ScopeID,
		Environment: secret.EnvironmentID,
		Details:     map[string]any{"name": secret.Name, "version": version},
	})
}

func scanSecret(row pgx.CollectableRow) (generated.Secret, error) {
	var secret generated.Secret

	err := row.Scan(
		&secret.ID,
		&secret.ScopeID,
		&secret.EnvironmentID,
		&secret.Name,
		&secret.LatestVersion,
		&secret.Unused,
		&secret.CreatedAt,
		&secret.UpdatedAt,
	)

	return secret, err
}

func scanVersion(row pgx.CollectableRow) (generated.Version, error) {
	var version generated.Version

	err := row.Scan(
		&version.Version,
		&version.Author.Kind,
		&version.Author.ID,
		&version.Author.Name,
		&version.CreatedAt,
	)

	return version, err
}
