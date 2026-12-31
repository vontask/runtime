// Package registries keeps a workspace's access to image registries.
package registries

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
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
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// workspaceLimit bounds the registries of one workspace.
const workspaceLimit = 50

var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

// Passwords is the shelf of the passwords.
var Passwords = secrets.Shelf{
	Name:     "registryPasswords",
	Table:    "registries",
	Kind:     "registry:",
	Identity: "workspace_id, id, version",
	Present:  "true",
}

// Handler manages registries, and opens them for the agents that pull from them.
type Handler struct {
	pool *pgxpool.Pool

	vault *secrets.Vault
}

func NewHandler(pool *pgxpool.Pool, vault *secrets.Vault) *Handler {
	return &Handler{pool: pool, vault: vault}
}

// Open returns the access to the registry that an image reference names, or nil when the workspace has none. Never log
// the result or return it from an endpoint.
func (handler *Handler) Open(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	image string,
) (*protocol.Registry, error) {
	const find = `
		SELECT id, version, username, ciphertext, nonce, wrapped_key, key_nonce, key_id FROM registries
		WHERE workspace_id = $1 AND host = $2`

	var id uuid.UUID
	var version int
	var sealed secrets.Envelope

	access := protocol.Registry{Host: release.ImageHost(image)}

	err := source.QueryRow(ctx, find, workspace, access.Host).Scan(
		&id, &version, &access.Username, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding,
		&sealed.KeyID,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read registry: %w", err)
	}

	access.Password, err = handler.vault.Unseal(ctx, Passwords, workspace, id, version, sealed)

	if err != nil {
		return nil, fmt.Errorf("open registry password: %w", err)
	}

	return &access, nil
}

func (handler *Handler) ListRegistries(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	const statement = "SELECT host, username, updated_at FROM registries WHERE workspace_id = $1 ORDER BY host"

	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.SecretRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, statement, workspace)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list registries: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found generated.Registry, err error) {
		err = row.Scan(&found.Host, &found.Username, &found.UpdatedAt)

		return found, err
	})

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list registries: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.RegistryList{Items: items})
}

func (handler *Handler) PutRegistry(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	host generated.RegistryHost,
) {
	ctx := r.Context()

	var body generated.RegistryPut
	var stored generated.Registry

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		stored, err = handler.store(ctx, tx, workspace, host, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, stored)
}

func (handler *Handler) store(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	host string,
	body generated.RegistryPut,
) (generated.Registry, error) {
	// The lock makes parallel requests count each other and agree on the version.
	const serial = "SELECT pg_advisory_xact_lock(hashtextextended('registries:' || $1::text, 0))"

	const find = "SELECT id, version FROM registries WHERE workspace_id = $1 AND host = $2"

	const crowd = "SELECT count(*) FROM registries WHERE workspace_id = $1"

	const upsert = `
		INSERT INTO registries (id, workspace_id, host, username, version, ciphertext, nonce, wrapped_key, key_nonce,
			key_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (workspace_id, host) DO UPDATE SET username = excluded.username, version = excluded.version,
			ciphertext = excluded.ciphertext, nonce = excluded.nonce, wrapped_key = excluded.wrapped_key,
			key_nonce = excluded.key_nonce, key_id = excluded.key_id, updated_at = now()
		RETURNING host, username, updated_at`

	var stored generated.Registry

	if err := admit(ctx, tx, workspace, access.SecretWrite); err != nil {
		return stored, err
	}

	host, err := checkHost(host)

	if err != nil {
		return stored, err
	}

	if strings.ContainsFunc(body.Username+body.Password, unicode.IsControl) {
		return stored, fault.Invalid("The user name and the password must not contain control characters.")
	}

	if _, err := tx.Exec(ctx, serial, workspace); err != nil {
		return stored, fmt.Errorf("lock registries: %w", err)
	}

	var id uuid.UUID
	var version, total int

	err = tx.QueryRow(ctx, find, workspace, host).Scan(&id, &version)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return stored, fmt.Errorf("find registry: %w", err)
	}

	if err != nil {
		if err := tx.QueryRow(ctx, crowd, workspace).Scan(&total); err != nil {
			return stored, fmt.Errorf("count registries: %w", err)
		}

		if total >= workspaceLimit {
			return stored, fault.Conflict("too_many_registries", "Delete a registry before you add another.")
		}

		if id, err = uuid.NewV7(); err != nil {
			return stored, fmt.Errorf("create registry ID: %w", err)
		}
	}

	version++

	sealed, err := handler.vault.Seal(ctx, tx, Passwords, workspace, id, version, body.Password)

	if err != nil {
		return stored, err
	}

	err = tx.QueryRow(
		ctx, upsert, id, workspace, host, body.Username, version, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped,
		sealed.Binding, sealed.KeyID,
	).Scan(&stored.Host, &stored.Username, &stored.UpdatedAt)

	if err != nil {
		return stored, fmt.Errorf("store registry: %w", err)
	}

	details := map[string]any{"host": host, "username": body.Username, "replaced": version > 1}

	return stored, record(ctx, tx, workspace, id, "registry.stored", details)
}

func (handler *Handler) DeleteRegistry(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	host generated.RegistryHost,
) {
	const statement = "DELETE FROM registries WHERE workspace_id = $1 AND host = $2 RETURNING id"

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := admit(ctx, tx, workspace, access.SecretWrite); err != nil {
			return err
		}

		host, err := checkHost(host)

		if err != nil {
			return err
		}

		var id uuid.UUID

		err = tx.QueryRow(ctx, statement, workspace, host).Scan(&id)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("registry")
		}

		if err != nil {
			return fmt.Errorf("delete registry: %w", err)
		}

		return record(ctx, tx, workspace, id, "registry.deleted", map[string]any{"host": host})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func admit(ctx context.Context, source database.Source, workspace uuid.UUID, permission access.Permission) error {
	return access.Require(ctx, source, access.Request{Workspace: workspace, Permission: permission})
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	action string,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "registry", Resource: id, Details: details,
	})
}

// checkHost returns the host as an image reference would name it, and refuses one that no reference can.
func checkHost(host string) (string, error) {
	host = strings.ToLower(host)

	if hostPattern.MatchString(host) {
		if named := release.ImageHost(host + "/image"); named == host || strings.HasSuffix(host, ".docker.io") {
			return named, nil
		}
	}

	return "", fault.Invalid(
		"Give the host at the start of image references, such as registry.example.com:5000, or docker.io.",
	)
}
