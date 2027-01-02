package panelimports

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/membership"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/templates"
	"github.com/vontask/runtime/internal/control/workspace"
)

const (
	connectionLimit = 50

	defaultProvider = "docker"
)

// CredentialShelf is the secret shelf of panel connection keys.
var CredentialShelf = secrets.Shelf{
	Name: "panelCredentials", Table: "panel_connections", Kind: "panel:", Identity: "workspace_id, id, version",
	Present: "true",
}

// Options holds what a panel import borrows from the rest of the control plane.
type Options struct {
	Vault *secrets.Vault

	Config *configuration.Handler

	Templates *templates.Handler

	Scopes *workspace.Handler

	Fleet *fleet.Handler

	Releases *releases.Handler

	Members *membership.Handler

	Gate access.Gate

	// Networks lists the private networks that the operator allows. Panels at other private addresses are refused.
	Networks []netip.Prefix

	Roots *x509.CertPool

	Logger interface {
		WarnContext(context.Context, string, ...any)
	}
}

// Handler serves panel connections, imports, and their items, and works on queued imports.
type Handler struct {
	pool *pgxpool.Pool

	client *http.Client

	vault *secrets.Vault

	config *configuration.Handler

	templates *templates.Handler

	scopes *workspace.Handler

	fleet *fleet.Handler

	releases *releases.Handler

	members *membership.Handler

	gate access.Gate

	logger interface {
		WarnContext(context.Context, string, ...any)
	}

	wake chan struct{}

	blocks struct {
		sync.Mutex
		until map[uuid.UUID]time.Time
	}
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	handler := &Handler{
		pool: pool, vault: options.Vault, config: options.Config, templates: options.Templates, scopes: options.Scopes,
		fleet: options.Fleet, releases: options.Releases, members: options.Members, gate: options.Gate,
		logger: options.Logger, wake: make(chan struct{}, 1),
	}

	handler.client = delivery.NewClient(options.Networks, options.Roots)
	handler.client.Timeout = requestTimeout

	handler.blocks.until = map[uuid.UUID]time.Time{}

	return handler
}

func (handler *Handler) notify() {
	select {
	case handler.wake <- struct{}{}:
	default:
	}
}

func (handler *Handler) ListPanelConnections(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	const statement = `
		SELECT id, name, product, address, has_client_key, verified_at, created_at, updated_at
		FROM panel_connections WHERE workspace_id = $1 ORDER BY name, id`

	ctx := r.Context()

	if err := requireConnectionAdmin(ctx, handler.pool, workspaceID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, statement, workspaceID)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list panel connections: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, scanConnection)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list panel connections: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.PanelConnectionPage{Items: items})
}

func scanConnection(row pgx.CollectableRow) (generated.PanelConnection, error) {
	var found generated.PanelConnection
	var product string
	var hasClient bool

	err := row.Scan(&found.ID, &found.Name, &product, &found.Address, &hasClient, &found.VerifiedAt,
		&found.CreatedAt, &found.UpdatedAt)
	found.Product = generated.PanelProduct(product)
	found.HasApplicationKey = true
	found.HasClientKey = hasClient

	return found, err
}

func (handler *Handler) GetPanelConnection(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	connectionID generated.PanelConnectionPath,
) {
	ctx := r.Context()

	if err := requireConnectionAdmin(ctx, handler.pool, workspaceID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	rows, err := handler.pool.Query(ctx, `
		SELECT id, name, product, address, has_client_key, verified_at, created_at, updated_at
		FROM panel_connections WHERE workspace_id = $1 AND id = $2`, workspaceID, connectionID)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read panel connection: %w", err))

		return
	}

	found, err := pgx.CollectExactlyOneRow(rows, scanConnection)

	if errors.Is(err, pgx.ErrNoRows) {
		httpapi.Fail(w, r, fault.Missing("panel connection"))

		return
	}

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("read panel connection: %w", err))

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

func (handler *Handler) CreatePanelConnection(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.PanelConnectionCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	name, err := cleanName(body.Name)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	product, err := cleanProduct(body.Product)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	address, err := cleanAddress(body.Address)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.ApplicationKey == nil {
		httpapi.Fail(w, r, fault.Invalid("Give the application API key."))

		return
	}

	key := *body.ApplicationKey

	if err := cleanKey(key, false); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	clientKey := ""

	if body.ClientKey != nil {
		clientKey = *body.ClientKey

		if err := cleanKey(clientKey, true); err != nil {
			httpapi.Fail(w, r, err)

			return
		}
	}

	var created generated.PanelConnection

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		if err := requireConnectionAdmin(ctx, tx, workspaceID); err != nil {
			return err
		}

		if err := handler.limitConnections(ctx, tx, workspaceID); err != nil {
			return err
		}

		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create panel connection ID: %w", err)
		}

		credentials := Credentials{ApplicationKey: key, ClientKey: clientKey}
		hasClient := clientKey != ""

		sealed, err := handler.sealEnvelope(ctx, tx, workspaceID, id, 1, credentials)

		if err != nil {
			return err
		}

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: workspaceID, Action: "panel_connection.created", Resource: id,
			Places:  []access.Place{{Scope: uuid.Nil}},
			Content: map[string]any{"name": name, "product": product, "address": address, "hasClientKey": hasClient},
		}); err != nil {
			return err
		}

		author := access.Author(ctx)

		if _, err := tx.Exec(ctx, `
			INSERT INTO panel_connections (id, workspace_id, name, product, address, version, ciphertext, nonce,
				wrapped_key, key_nonce, key_id, has_client_key, author_kind, author_id, author_name)
			VALUES ($1, $2, $3, $4, $5, 1, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			id, workspaceID, name, product, address, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding,
			sealed.KeyID, hasClient, author.Kind, author.Identifier(), author.Name); err != nil {
			return fmt.Errorf("create panel connection: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "panel_connection.created", Kind: "panel_connection", Resource: id,
			Details: map[string]any{"name": name, "product": product, "address": address, "hasClientKey": hasClient},
		}); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, `
			SELECT id, name, product, address, has_client_key, verified_at, created_at, updated_at
			FROM panel_connections WHERE workspace_id = $1 AND id = $2`, workspaceID, id)

		if err != nil {
			return fmt.Errorf("read panel connection: %w", err)
		}

		created, err = pgx.CollectExactlyOneRow(rows, scanConnection)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

// sealCredentials writes an envelope into the connection row. The caller has an ID and version that exist or will be
// inserted by the surrounding transaction.
func (handler *Handler) sealEnvelope(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	id uuid.UUID,
	version int,
	credentials Credentials,
) (secrets.Envelope, error) {
	encoded, err := json.Marshal(credentials)

	if err != nil {
		return secrets.Envelope{}, fmt.Errorf("encode panel credentials: %w", err)
	}

	sealed, err := handler.vault.Seal(ctx, tx, CredentialShelf, workspaceID, id, version, string(encoded))

	if err != nil {
		return secrets.Envelope{}, err
	}

	return sealed, nil
}

func (handler *Handler) sealCredentials(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	id uuid.UUID,
	version int,
	credentials Credentials,
) error {
	sealed, err := handler.sealEnvelope(ctx, tx, workspaceID, id, version, credentials)

	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `
		UPDATE panel_connections SET ciphertext = $3, nonce = $4, wrapped_key = $5, key_nonce = $6, key_id = $7
		WHERE workspace_id = $1 AND id = $2`,
		workspaceID, id, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID)

	if err != nil {
		return fmt.Errorf("store panel credentials: %w", err)
	}

	return nil
}

func (handler *Handler) limitConnections(
	ctx context.Context,
	source database.Source,
	workspaceID uuid.UUID,
) error {
	var count int

	if err := source.QueryRow(ctx, "SELECT count(*) FROM panel_connections WHERE workspace_id = $1", workspaceID).
		Scan(&count); err != nil {
		return fmt.Errorf("count panel connections: %w", err)
	}

	if count >= connectionLimit {
		return fault.Conflict("panel_connection_limit", "A workspace can have at most 50 panel connections.")
	}

	return nil
}

func cleanName(text string) (string, error) {
	text = strings.TrimSpace(text)

	if text == "" || len(text) > 100 || strings.ContainsFunc(text, unicode.IsControl) {
		return "", fault.Invalid("A connection needs a name of at most 100 characters without control characters.")
	}

	return text, nil
}

func cleanProduct(product generated.PanelProduct) (Product, error) {
	switch product {
	case generated.PanelProduct(ProductPterodactyl):
		return ProductPterodactyl, nil
	case generated.PanelProduct(ProductPelican):
		return ProductPelican, nil
	default:
		return "", fault.Invalid("The product must be pterodactyl or pelican.")
	}
}

func cleanAddress(text string) (string, error) {
	text = strings.TrimSpace(text)

	if len(text) < 8 || len(text) > 2048 || strings.ContainsFunc(text, unicode.IsControl) {
		return "", fault.Invalid("Give the panel address as an http or https URL.")
	}

	parsed, err := url.Parse(text)

	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fault.Invalid("Give the panel address as an http or https URL.")
	}

	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", fault.Invalid("The panel address must not contain credentials, a path, a query, or a fragment.")
	}

	return strings.TrimSuffix(text, "/"), nil
}

func cleanKey(key string, allowEmpty bool) error {
	if key == "" && allowEmpty {
		return nil
	}

	if key == "" || len(key) > 8192 || strings.ContainsFunc(key, func(letter rune) bool {
		return letter <= ' ' || letter > '~'
	}) {
		return fault.Invalid("Each panel key must be one line of printable ASCII characters.")
	}

	return nil
}

func (handler *Handler) UpdatePanelConnection(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	connectionID generated.PanelConnectionPath,
) {
	ctx := r.Context()

	var body generated.PanelConnectionUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var updated generated.PanelConnection

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		if err := requireConnectionAdmin(ctx, tx, workspaceID); err != nil {
			return err
		}

		return handler.updateConnection(ctx, tx, workspaceID, connectionID, body, &updated)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, updated)
}

func (handler *Handler) updateConnection(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID uuid.UUID,
	id uuid.UUID,
	body generated.PanelConnectionUpdate,
	updated *generated.PanelConnection,
) error {
	var current generated.PanelConnection
	var product string
	var hasClient bool
	var version int
	var sealed secrets.Envelope

	err := tx.QueryRow(ctx, `
		SELECT id, name, product, address, has_client_key, verified_at, created_at, updated_at, version,
			ciphertext, nonce, wrapped_key, key_nonce, coalesce(key_id, '')
		FROM panel_connections WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, workspaceID, id).
		Scan(&current.ID, &current.Name, &product, &current.Address, &hasClient, &current.VerifiedAt,
			&current.CreatedAt, &current.UpdatedAt, &version, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped,
			&sealed.Binding, &sealed.KeyID)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("panel connection")
	}

	if err != nil {
		return fmt.Errorf("read panel connection: %w", err)
	}

	name := current.Name
	address := current.Address
	keysChanged := false
	hadClient := hasClient
	clientKey := ""

	if body.ClientKey != nil {
		if err := cleanKey(*body.ClientKey, true); err != nil {
			return err
		}

		keysChanged = true
		clientKey = *body.ClientKey
	}

	applicationKey := ""

	if body.ApplicationKey != nil {
		if err := cleanKey(*body.ApplicationKey, false); err != nil {
			return err
		}

		keysChanged = true
		applicationKey = *body.ApplicationKey
	}

	if keysChanged {
		plain, err := handler.vault.Unseal(ctx, CredentialShelf, workspaceID, id, version, sealed)

		if err != nil {
			return fmt.Errorf("open panel credentials: %w", err)
		}

		existing := Credentials{}

		if err := json.Unmarshal([]byte(plain), &existing); err != nil {
			return fmt.Errorf("read panel credentials")
		}

		if body.ApplicationKey != nil {
			existing.ApplicationKey = applicationKey
		}

		if body.ClientKey != nil {
			existing.ClientKey = clientKey
		}

		version++
		hasClient = existing.ClientKey != ""

		if err := handler.sealCredentials(ctx, tx, workspaceID, id, version, existing); err != nil {
			return err
		}
	}

	if body.Name != nil {
		cleaned, err := cleanName(*body.Name)

		if err != nil {
			return err
		}

		name = cleaned
	}

	if body.Address != nil {
		cleaned, err := cleanAddress(*body.Address)

		if err != nil {
			return err
		}

		address = cleaned
	}

	// The stored keys were given for one panel. Without this rule, changing the address would send them to any host.
	if address != current.Address && (body.ApplicationKey == nil || (hadClient && body.ClientKey == nil)) {
		return fault.Invalid("Enter the panel's keys again when you change its address.").
			Detailed(map[string]any{"field": "applicationKey"})
	}

	verified := current.VerifiedAt

	if address != current.Address || keysChanged {
		verified = nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE panel_connections SET name = $3, address = $4, version = $5, has_client_key = $6,
			verified_at = $7, updated_at = now()
		WHERE workspace_id = $1 AND id = $2`,
		workspaceID, id, name, address, version, hasClient, verified); err != nil {
		return fmt.Errorf("update panel connection: %w", err)
	}

	if err := handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspaceID, Action: "panel_connection.updated", Resource: id,
		Places: []access.Place{{Scope: uuid.Nil}},
		Content: map[string]any{
			"name": name, "address": address, "product": product, "keysChanged": keysChanged,
			"hasClientKey": hasClient,
		},
	}); err != nil {
		return err
	}

	if err := audit.Write(ctx, tx, audit.Record{
		Workspace: workspaceID, Action: "panel_connection.updated", Kind: "panel_connection", Resource: id,
		Details: map[string]any{"name": name, "address": address, "keysChanged": keysChanged, "hasClientKey": hasClient},
	}); err != nil {
		return err
	}

	rows, err := tx.Query(ctx, `
		SELECT id, name, product, address, has_client_key, verified_at, created_at, updated_at
		FROM panel_connections WHERE workspace_id = $1 AND id = $2`, workspaceID, id)

	if err != nil {
		return fmt.Errorf("read updated panel connection: %w", err)
	}

	*updated, err = pgx.CollectExactlyOneRow(rows, scanConnection)

	return err
}

func (handler *Handler) DeletePanelConnection(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	connectionID generated.PanelConnectionPath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		if err := requireConnectionAdmin(ctx, tx, workspaceID); err != nil {
			return err
		}

		var name, product, address string

		err := tx.QueryRow(ctx, `
			SELECT name, product, address FROM panel_connections
			WHERE workspace_id = $1 AND id = $2 FOR UPDATE`, workspaceID, connectionID).Scan(&name, &product, &address)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("panel connection")
		}

		if err != nil {
			return fmt.Errorf("read panel connection: %w", err)
		}

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: workspaceID, Action: "panel_connection.deleted", Resource: uuid.UUID(connectionID),
			Places:  []access.Place{{Scope: uuid.Nil}},
			Content: map[string]any{"name": name, "product": product, "address": address},
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, "DELETE FROM panel_connections WHERE workspace_id = $1 AND id = $2",
			workspaceID, connectionID); err != nil {
			return fmt.Errorf("delete panel connection: %w", err)
		}

		return audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "panel_connection.deleted", Kind: "panel_connection",
			Resource: uuid.UUID(connectionID), Details: map[string]any{"name": name, "product": product},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (handler *Handler) ListPanelImports(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListPanelImportsParams,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	statement := importColumns + `
		WHERE i.workspace_id = $1 AND ($2::uuid IS NULL OR i.id < $2) AND ` + access.ScopedClause(ctx, "i.scope_id", "i.environment_id", 3) + `
		ORDER BY i.id DESC LIMIT $5`

	limit := httpapi.Limit(params.Limit)
	subject := access.Subject(ctx)
	roles := access.Allowed(ctx, access.ConfigRead)

	rows, err := handler.pool.Query(ctx, statement, workspaceID, before, subject, roles, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list panel imports: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, scanImport)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list panel imports: %w", err))

		return
	}

	page, next, err := httpapi.Paginate(items, limit, func(item generated.PanelImport) uuid.UUID { return item.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.PanelImportPage{Items: page, NextCursor: next})
}

func (handler *Handler) CreatePanelImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.PanelImportCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	dryRun := true

	if body.DryRun != nil {
		dryRun = *body.DryRun
	}

	provider := defaultProvider

	if body.Provider != nil {
		provider = string(*body.Provider)
	}

	if provider != "docker" && provider != "pterodactyl" && provider != "pelican" {
		httpapi.Fail(w, r, fault.Invalid("Instances must run with docker, pterodactyl, or pelican."))

		return
	}

	var created generated.PanelImport

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		scope := uuid.UUID(body.ScopeID)
		environment := uuid.UUID(body.EnvironmentID)
		connection := uuid.UUID(body.ConnectionID)

		if err := handler.requireImport(ctx, tx, workspaceID, scope, environment); err != nil {
			return err
		}

		if err := checkDestination(ctx, tx, workspaceID, connection, scope, environment); err != nil {
			return err
		}

		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create panel import ID: %w", err)
		}

		if !dryRun {
			if err := identity.RequireFresh(ctx, tx); err != nil {
				return err
			}

			if err := handler.gate.AdmitChange(ctx, tx, access.Change{
				Workspace: workspaceID, Action: "panel_import.executed", Resource: id,
				Places: []access.Place{{Scope: scope, Environment: &environment}},
				Content: map[string]any{
					"connectionId": connection, "scopeId": scope, "environmentId": environment, "provider": provider,
				},
			}); err != nil {
				return err
			}
		}

		author := access.Author(ctx)

		if _, err := tx.Exec(ctx, `
			INSERT INTO panel_imports (id, workspace_id, connection_id, scope_id, environment_id, provider, dry_run,
				state, author_kind, author_id, author_name, author_owner_id, author_owner_name)
			VALUES ($1, $2, $3, $4, $5, $6, $7, 'queued', $8, $9, $10, $11, $12)`,
			id, workspaceID, connection, scope, environment, provider, dryRun, author.Kind, author.Identifier(),
			author.Name, ownerID(author), ownerName(author)); err != nil {
			return fmt.Errorf("create panel import: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "panel_import.created", Kind: "panel_import", Resource: id,
			Scope: scope, Environment: &environment,
			Details: map[string]any{
				"connectionId": connection, "scopeId": scope, "environmentId": environment, "provider": provider,
				"dryRun": dryRun,
			},
		}); err != nil {
			return err
		}

		created, err = handler.readImport(ctx, tx, workspaceID, id)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notify()

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func ownerID(principal access.Principal) *uuid.UUID {
	if principal.Owner == uuid.Nil {
		return nil
	}

	return &principal.Owner
}

func ownerName(principal access.Principal) *string {
	if principal.Owner == uuid.Nil {
		return nil
	}

	name := principal.OwnerName

	return &name
}

func (handler *Handler) requireImport(
	ctx context.Context,
	source database.Source,
	workspaceID uuid.UUID,
	scope uuid.UUID,
	environment uuid.UUID,
) error {
	for _, permission := range []access.Permission{
		access.ScopeManage, access.ConfigWrite, access.TargetWrite, access.ReleaseCreate, access.SecretWrite,
	} {
		request := access.Request{
			Workspace: workspaceID, Permission: permission, Scope: scope, Environment: &environment,
		}

		if err := access.Require(ctx, source, request); err != nil {
			return err
		}
	}

	return nil
}

func checkDestination(
	ctx context.Context,
	source database.Source,
	workspaceID uuid.UUID,
	connectionID uuid.UUID,
	scope uuid.UUID,
	environment uuid.UUID,
) error {
	var connection bool

	if err := source.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM panel_connections WHERE workspace_id = $1 AND id = $2)`,
		workspaceID, connectionID).Scan(&connection); err != nil {
		return fmt.Errorf("read panel connection: %w", err)
	}

	if !connection {
		return fault.Missing("panel connection")
	}

	var kind string
	var archived bool

	err := source.QueryRow(ctx, `
		SELECT s.kind, e.archived_at IS NOT NULL
		FROM scopes s JOIN environments e ON e.workspace_id = s.workspace_id
		WHERE s.workspace_id = $1 AND s.id = $2 AND e.id = $3`,
		workspaceID, scope, environment).Scan(&kind, &archived)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("application, group, or workspace, or environment")
	}

	if err != nil {
		return fmt.Errorf("read destination: %w", err)
	}

	if kind == "application" {
		return fault.Unprocessable("invalid_scope", "Choose a group or the workspace root to receive applications.")
	}

	if archived {
		return fault.Conflict("environment_archived", "Restore the environment first.")
	}

	return nil
}

func (handler *Handler) GetPanelImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.PanelImportPath,
) {
	ctx := r.Context()
	found, err := handler.readImport(ctx, handler.pool, workspaceID, uuid.UUID(importID))

	if err == nil {
		err = access.Require(ctx, handler.pool, access.Request{
			Workspace: workspaceID, Permission: access.ConfigRead, Scope: found.ScopeID,
			Environment: &found.EnvironmentID,
		})
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

const importColumns = `
	SELECT i.id, i.connection_id, i.scope_id, i.environment_id, i.provider, i.dry_run, i.state, i.code,
		i.message, i.author_kind, i.author_id, i.author_name, i.created_at, i.started_at, i.finished_at,
		i.updated_at, p.total, p.planned, p.applied, p.skipped, p.unsupported, p.failed
	FROM panel_imports i CROSS JOIN LATERAL (
		SELECT count(*)::int AS total,
			count(*) FILTER (WHERE status = 'planned')::int AS planned,
			count(*) FILTER (WHERE status = 'applied')::int AS applied,
			count(*) FILTER (WHERE status = 'skipped')::int AS skipped,
			count(*) FILTER (WHERE status = 'unsupported')::int AS unsupported,
			count(*) FILTER (WHERE status = 'failed')::int AS failed
		FROM panel_import_items x WHERE x.import_id = i.id
	) p`

func (handler *Handler) readImport(
	ctx context.Context,
	source database.Source,
	workspaceID uuid.UUID,
	id uuid.UUID,
) (generated.PanelImport, error) {
	rows, err := source.Query(ctx, importColumns+` WHERE i.workspace_id = $1 AND i.id = $2`, workspaceID, id)

	if err != nil {
		return generated.PanelImport{}, fmt.Errorf("read panel import: %w", err)
	}

	found, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (generated.PanelImport, error) {
		item, _, err := scanImportRow(row)

		return item, err
	})

	if errors.Is(err, pgx.ErrNoRows) {
		return generated.PanelImport{}, fault.Missing("panel import")
	}

	return found, err
}

func scanImport(row pgx.CollectableRow) (generated.PanelImport, error) {
	item, _, err := scanImportRow(row)

	return item, err
}

type importRow struct {
	generated.PanelImport

	authorKind string
	authorID   *uuid.UUID
	authorName string
}

func scanImportRow(row pgx.CollectableRow) (generated.PanelImport, importRow, error) {
	var item generated.PanelImport
	var authorKind string
	var authorID *uuid.UUID
	var authorName string
	var state, provider string

	err := row.Scan(
		&item.ID, &item.ConnectionID, &item.ScopeID, &item.EnvironmentID, &provider, &item.DryRun, &state,
		&item.Code, &item.Message, &authorKind, &authorID, &authorName, &item.CreatedAt, &item.StartedAt,
		&item.FinishedAt, &item.UpdatedAt, &item.Total, &item.Planned, &item.Applied, &item.Skipped,
		&item.Unsupported, &item.Failed,
	)

	item.Provider = provider
	item.State = generated.PanelImportState(state)
	item.Author = actor(authorKind, authorID, authorName)

	return item, importRow{PanelImport: item, authorKind: authorKind, authorID: authorID, authorName: authorName}, err
}

func actor(kind string, id *uuid.UUID, name string) generated.Actor {
	found := generated.Actor{Kind: generated.ActorKind(kind), Name: name}

	if id != nil {
		value := *id

		found.ID = &value
	}

	return found
}

func (handler *Handler) ExecutePanelImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.PanelImportPath,
) {
	ctx := r.Context()
	id := uuid.UUID(importID)

	var updated generated.PanelImport

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := handler.readImport(ctx, tx, workspaceID, id)

		if err != nil {
			return err
		}

		if err := handler.requireImport(ctx, tx, workspaceID, current.ScopeID, current.EnvironmentID); err != nil {
			return err
		}

		if !current.DryRun {
			if current.State == generated.PanelImportQueued || current.State == generated.PanelImportRunning {
				updated = current

				return nil
			}

			return fault.Conflict("import_not_planned", "This import has already been executed or attempted.")
		}

		if current.State != generated.PanelImportSucceeded {
			return fault.Conflict("import_not_planned", "Only a completed dry-run plan can be executed.")
		}

		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		environment := current.EnvironmentID

		if err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: workspaceID, Action: "panel_import.executed", Resource: id,
			Places: []access.Place{{Scope: current.ScopeID, Environment: &environment}},
			Content: map[string]any{
				"connectionId": current.ConnectionID, "scopeId": current.ScopeID,
				"environmentId": current.EnvironmentID, "provider": current.Provider,
			},
		}); err != nil {
			return err
		}

		// The worker acts in the name of whoever asked for this run, never in the plan's author's.
		author := access.Author(ctx)

		if _, err := tx.Exec(ctx, `
			UPDATE panel_imports SET dry_run = false, state = 'queued', code = NULL, message = NULL,
				started_at = NULL, finished_at = NULL, locked_until = NULL, updated_at = now(),
				author_kind = $3, author_id = $4, author_name = $5, author_owner_id = $6, author_owner_name = $7
			WHERE workspace_id = $1 AND id = $2`, workspaceID, id, author.Kind, author.Identifier(), author.Name,
			ownerID(author), ownerName(author)); err != nil {
			return fmt.Errorf("queue panel import: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			UPDATE panel_import_items SET status = 'planned', updated_at = now()
			WHERE import_id = $1 AND status IN ('planned', 'skipped', 'failed')`, id); err != nil {
			return fmt.Errorf("reset panel import items: %w", err)
		}

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "panel_import.executed", Kind: "panel_import", Resource: id,
			Scope: current.ScopeID, Environment: &environment,
			Details: map[string]any{"connectionId": current.ConnectionID, "provider": current.Provider},
		}); err != nil {
			return err
		}

		updated, err = handler.readImport(ctx, tx, workspaceID, id)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notify()

	httpapi.Respond(w, r, http.StatusOK, updated)
}

func (handler *Handler) RetryPanelImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.PanelImportPath,
) {
	ctx := r.Context()
	id := uuid.UUID(importID)

	var updated generated.PanelImport

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := handler.readImport(ctx, tx, workspaceID, id)

		if err != nil {
			return err
		}

		if err := handler.requireImport(ctx, tx, workspaceID, current.ScopeID, current.EnvironmentID); err != nil {
			return err
		}

		if current.State != generated.PanelImportFailed && current.State != generated.PanelImportCancelled {
			return fault.Conflict("import_not_failed", "Only a failed or cancelled import can be retried.")
		}

		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		// The worker acts in the name of whoever asked for this run, never in the plan's author's.
		author := access.Author(ctx)

		if _, err := tx.Exec(ctx, `
			UPDATE panel_imports SET state = 'queued', code = NULL, message = NULL, finished_at = NULL,
				locked_until = NULL, updated_at = now(), author_kind = $3, author_id = $4, author_name = $5,
				author_owner_id = $6, author_owner_name = $7
			WHERE workspace_id = $1 AND id = $2`, workspaceID, id, author.Kind, author.Identifier(), author.Name,
			ownerID(author), ownerName(author)); err != nil {
			return fmt.Errorf("queue panel import retry: %w", err)
		}

		if _, err := tx.Exec(ctx, `
			UPDATE panel_import_items SET status = 'planned', updated_at = now()
			WHERE import_id = $1 AND status = 'failed'`, id); err != nil {
			return fmt.Errorf("reset failed panel import items: %w", err)
		}

		environment := current.EnvironmentID

		if err := audit.Write(ctx, tx, audit.Record{
			Workspace: workspaceID, Action: "panel_import.retried", Kind: "panel_import", Resource: id,
			Scope: current.ScopeID, Environment: &environment,
			Details: map[string]any{"connectionId": current.ConnectionID, "dryRun": current.DryRun},
		}); err != nil {
			return err
		}

		updated, err = handler.readImport(ctx, tx, workspaceID, id)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notify()

	httpapi.Respond(w, r, http.StatusOK, updated)
}

func (handler *Handler) ListPanelImportItems(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.PanelImportPath,
	params generated.ListPanelImportItemsParams,
) {
	ctx := r.Context()
	id := uuid.UUID(importID)
	current, err := handler.readImport(ctx, handler.pool, workspaceID, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := access.Require(ctx, handler.pool, access.Request{
		Workspace: workspaceID, Permission: access.ConfigRead, Scope: current.ScopeID,
		Environment: &current.EnvironmentID,
	}); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	statement := `
		SELECT id, kind, source_id, source_name, action, status, target_kind, target_id, message, details
		FROM panel_import_items
		WHERE workspace_id = $1 AND import_id = $2 AND ($3::uuid IS NULL OR id > $3)
			AND ($4::text IS NULL OR kind = $4) AND ($5::text IS NULL OR status = $5)
		ORDER BY id LIMIT $6`

	limit := httpapi.Limit(params.Limit)
	kind := ""
	status := ""

	if params.Kind != nil {
		kind = string(*params.Kind)
	}

	if params.Status != nil {
		status = string(*params.Status)
	}

	rows, err := handler.pool.Query(ctx, statement, workspaceID, id, before, nullText(kind), nullText(status), limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list panel import items: %w", err))

		return
	}

	items, err := pgx.CollectRows(rows, scanItem)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list panel import items: %w", err))

		return
	}

	page, next, err := httpapi.Paginate(items, limit, func(item generated.PanelImportItem) uuid.UUID {
		return uuid.UUID(item.ID)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.PanelImportItemPage{Items: page, NextCursor: next})
}

func nullText(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}

func scanItem(row pgx.CollectableRow) (generated.PanelImportItem, error) {
	var item generated.PanelImportItem
	var kind, action, status string
	var targetID *uuid.UUID
	var details []byte

	err := row.Scan(&item.ID, &kind, &item.SourceID, &item.SourceName, &action, &status, &item.TargetKind,
		&targetID, &item.Message, &details)

	item.Kind = generated.PanelImportItemKind(kind)
	item.Action = generated.PanelImportItemAction(action)
	item.Status = generated.PanelImportItemStatus(status)
	item.TargetID = targetID

	if len(details) > 0 {
		_ = json.Unmarshal(details, &item.Details)
	}

	if item.Details == nil {
		item.Details = map[string]any{}
	}

	return item, err
}

func (handler *Handler) lookupConnection(
	ctx context.Context,
	workspaceID uuid.UUID,
	id uuid.UUID,
) (connectionRecord, error) {
	var found connectionRecord

	err := handler.pool.QueryRow(ctx, `
		SELECT id, name, product, address, version, ciphertext, nonce, wrapped_key, key_nonce, coalesce(key_id, ''),
			has_client_key
		FROM panel_connections WHERE workspace_id = $1 AND id = $2`, workspaceID, id).
		Scan(&found.ID, &found.Name, &found.Product, &found.Address, &found.Version, &found.Sealed.Ciphertext,
			&found.Sealed.Nonce, &found.Sealed.Wrapped, &found.Sealed.Binding, &found.Sealed.KeyID, &found.HasClient)

	if errors.Is(err, pgx.ErrNoRows) {
		return connectionRecord{}, fault.Missing("panel connection")
	}

	if err != nil {
		return connectionRecord{}, fmt.Errorf("read panel connection: %w", err)
	}

	return found, nil
}

type connectionRecord struct {
	ID        uuid.UUID
	Name      string
	Product   Product
	Address   string
	Version   int
	HasClient bool
	Sealed    secrets.Envelope
}

func (handler *Handler) openConnection(
	ctx context.Context,
	workspaceID uuid.UUID,
	id uuid.UUID,
) (connectionRecord, Credentials, error) {
	connection, err := handler.lookupConnection(ctx, workspaceID, id)

	if err != nil {
		return connection, Credentials{}, err
	}

	plain, err := handler.vault.Unseal(ctx, CredentialShelf, workspaceID, connection.ID, connection.Version, connection.Sealed)

	if err != nil {
		return connection, Credentials{}, fmt.Errorf("open panel connection credentials: %w", err)
	}

	var credentials Credentials

	if err := json.Unmarshal([]byte(plain), &credentials); err != nil {
		return connection, Credentials{}, fmt.Errorf("read panel connection credentials")
	}

	return connection, credentials, nil
}

func (handler *Handler) clientFor(
	ctx context.Context,
	workspaceID uuid.UUID,
	connectionID uuid.UUID,
) (*panelClient, connectionRecord, Credentials, error) {
	connection, credentials, err := handler.openConnection(ctx, workspaceID, connectionID)

	if err != nil {
		return nil, connection, credentials, err
	}

	guard := throttle{
		blocked: func() time.Time {
			handler.blocks.Lock()
			defer handler.blocks.Unlock()

			return handler.blocks.until[connectionID]
		},
		block: func(until time.Time) {
			handler.blocks.Lock()
			defer handler.blocks.Unlock()

			handler.blocks.until[connectionID] = until
		},
	}

	return newPanelClient(handler.client, connection.Address, credentials, guard), connection, credentials, nil
}

func (handler *Handler) markVerified(ctx context.Context, workspaceID uuid.UUID, connectionID uuid.UUID) {
	_, _ = handler.pool.Exec(ctx, `
		UPDATE panel_connections SET verified_at = now(), updated_at = now()
		WHERE workspace_id = $1 AND id = $2`, workspaceID, connectionID)
}

func requireConnectionAdmin(ctx context.Context, source database.Source, workspaceID uuid.UUID) error {
	return access.Require(ctx, source, access.Request{Workspace: workspaceID, Permission: access.WorkspaceManage})
}
