// Package mirrors copies the published configuration of a workspace to a Git repository and rebuilds it from there.
package mirrors

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/control/mirrors/remote"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/templates"
	"github.com/vontask/runtime/internal/control/workspace"
)

const (
	defaultBranch = "main"

	defaultUser = "git"
)

// Credentials is the shelf of the credentials that open repositories.
var Credentials = secrets.Shelf{
	Name: "mirrorCredentials", Table: "mirrors", Kind: "mirror:", Identity: "workspace_id, id, version",
	Present: "ciphertext IS NOT NULL",
}

// Options connects mirrors to the domains that they copy from and rebuild.
type Options struct {
	Vault *secrets.Vault

	Gate access.Gate

	Policies intake.Policies

	Drafts *configuration.Handler

	Scopes *workspace.Handler

	Templates *templates.Handler

	// Networks lists private or reserved networks that repositories may be in.
	Networks []netip.Prefix

	// Roots verifies HTTPS hosts instead of the system's certificates when it is set.
	Roots *x509.CertPool

	// PollInterval is how often mirrors are looked for that lack something. It defaults to two seconds.
	PollInterval time.Duration

	Logger *slog.Logger
}

// Handler serves the mirror of a workspace and the recoveries from it, and does their work in the background.
type Handler struct {
	pool *pgxpool.Pool

	options Options

	client *remote.Client
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	if options.PollInterval <= 0 {
		options.PollInterval = defaultPollInterval
	}

	return &Handler{
		pool: pool, options: options,
		client: remote.NewClient(remote.Options{Networks: options.Networks, Roots: options.Roots}),
	}
}

func admit(ctx context.Context, source database.Source, workspace uuid.UUID, needed ...access.Permission) error {
	for _, permission := range needed {
		err := access.Require(ctx, source, access.Request{Workspace: workspace, Permission: permission})

		if err != nil {
			return err
		}
	}

	return nil
}

// govern checks the permissions of somebody who changes a mirror.
func govern(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	return admit(ctx, source, workspace, access.WorkspaceManage, access.ConfigRead)
}

func respond[Item any](w http.ResponseWriter, r *http.Request, status int, item Item, err error) {
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, status, item)
}

func (handler *Handler) GetMirror(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.ConfigRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := find(ctx, handler.pool, workspace)

	respond(w, r, http.StatusOK, found, err)
}

func (handler *Handler) CreateMirror(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.MirrorCreate
	var created generated.Mirror

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := govern(ctx, tx, workspace); err != nil {
			return err
		}

		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		created, err = handler.add(ctx, tx, workspace, body)

		return err
	})

	respond(w, r, http.StatusCreated, created, err)
}

// settings is what people choose for a mirror.
type settings struct {
	address remote.Address

	branch string

	hosts []string

	enabled bool

	included bool
}

func (handler *Handler) add(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.MirrorCreate,
) (generated.Mirror, error) {
	const store = `
		INSERT INTO mirrors (id, workspace_id, url, branch, enabled, include_allowed, host_keys, credential_kind, username,
			public_key, generated, ciphertext, nonce, wrapped_key, key_nonce, key_id, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		ON CONFLICT (workspace_id) DO NOTHING`

	var empty generated.Mirror

	chosen := settings{
		branch: defaultBranch, enabled: body.Enabled != nil && *body.Enabled,
		included: body.IncludeAllowed != nil && *body.IncludeAllowed,
	}

	if body.Branch != nil {
		chosen.branch = *body.Branch
	}

	if body.HostKeys != nil {
		chosen.hosts = *body.HostKeys
	}

	if err := handler.check(&chosen, body.URL); err != nil {
		return empty, err
	}

	if chosen.included {
		if err := admit(ctx, tx, workspace, access.SecretDeclassify); err != nil {
			return empty, err
		}
	}

	opened, err := prepare(chosen.address, body.Credential)

	if err != nil {
		return empty, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return empty, fmt.Errorf("create mirror ID: %w", err)
	}

	sealed, err := handler.seal(ctx, tx, workspace, id, 1, opened.secret)

	if err != nil {
		return empty, err
	}

	author := access.Current(ctx)
	tag, err := tx.Exec(
		ctx, store, id, workspace, chosen.address.Text, chosen.branch, chosen.enabled, chosen.included, chosen.hosts,
		opened.kind, opened.username, opened.public, opened.generated, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped,
		sealed.Binding, sealed.KeyID, author.Kind, author.Identifier(), author.Name,
	)

	if err != nil {
		return empty, fmt.Errorf("create mirror: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return empty, fault.Conflict("mirror_exists", "The workspace already has a mirror.")
	}

	created, err := find(ctx, tx, workspace)

	if err != nil {
		return empty, err
	}

	if chosen.enabled {
		if err := handler.approve(ctx, tx, workspace, "mirror.update", created, chosen); err != nil {
			return empty, err
		}
	}

	return created, record(ctx, tx, workspace, created, "mirror.created", map[string]any{
		"enabled": chosen.enabled, "includeAllowed": chosen.included,
	})
}

// check reads the address and refuses settings that could never work. The keys of the host become its plain form.
func (handler *Handler) check(chosen *settings, text string) error {
	address, err := remote.ParseAddress(text)

	if err != nil {
		return fault.Invalid("The address must be an https or ssh URL, or have the form user@host:path.")
	}

	if !delivery.Permits(address.Host, handler.options.Networks) {
		return fault.Unprocessable(delivery.CodeAddress, messages[delivery.CodeAddress])
	}

	if plumbing.NewBranchReferenceName(chosen.branch).Validate() != nil {
		return fault.Invalid("The branch does not have a valid name.")
	}

	if !address.SSH() && len(chosen.hosts) > 0 {
		return fault.Invalid("Host keys belong to an SSH address.")
	}

	if address.SSH() && len(chosen.hosts) == 0 {
		return fault.Invalid("An SSH address needs the keys of its host. Scan the host and compare their fingerprints.")
	}

	plain := []string{}

	for _, text := range chosen.hosts {
		key, err := remote.ParseHost(text)

		if err != nil {
			return fault.Invalid("A host key must consist of its algorithm and its content.")
		}

		if name := remote.FormatKey(key); !slices.Contains(plain, name) {
			plain = append(plain, name)
		}
	}

	chosen.address, chosen.hosts = address, plain

	return nil
}

// entrance is a credential with what may be shown of it.
type entrance struct {
	kind generated.MirrorCredentialKind

	username *string

	public *string

	generated bool

	secret remote.Credential
}

func prepare(address remote.Address, input generated.MirrorCredentialInput) (entrance, error) {
	opened := entrance{kind: input.Kind}

	if address.SSH() != (input.Kind == generated.MirrorCredentialSSHKey) {
		return opened, fault.Invalid("An HTTPS address needs a token, and an SSH address needs an SSH key.")
	}

	if !address.SSH() {
		if input.Token == nil || *input.Token == "" || input.PrivateKey != nil {
			return opened, fault.Invalid("An HTTPS address needs a token and no private key.")
		}

		name := defaultUser

		if input.Username != nil {
			name = *input.Username
		}

		if !printable(name) || !printable(*input.Token) {
			return opened, fault.Invalid("The user name and the token must not hold line breaks or other control characters.")
		}

		opened.username = &name
		opened.secret = remote.Credential{Username: name, Token: *input.Token}

		return opened, nil
	}

	if input.Token != nil || input.Username != nil {
		return opened, fault.Invalid("An SSH key has no token, and its user is part of the address.")
	}

	var pair remote.KeyPair
	var err error

	opened.generated = input.PrivateKey == nil

	if opened.generated {
		pair, err = remote.GenerateKey()
	} else if pair, err = remote.DescribeKey(*input.PrivateKey); err != nil {
		return opened, fault.Invalid("The private key cannot be read. It must be in PEM or OpenSSH format without a passphrase.")
	}

	if err != nil {
		return opened, err
	}

	opened.public = &pair.Public
	opened.secret = remote.Credential{Key: pair.Private}

	return opened, nil
}

func printable(text string) bool {
	return !slices.ContainsFunc([]rune(text), func(letter rune) bool {
		return letter < ' ' || letter == 0x7f
	})
}

func (handler *Handler) seal(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	mirror uuid.UUID,
	version int,
	credential remote.Credential,
) (secrets.Envelope, error) {
	content, err := json.Marshal(credential)

	if err != nil {
		return secrets.Envelope{}, fmt.Errorf("encode credential: %w", err)
	}

	return handler.options.Vault.Seal(ctx, tx, Credentials, workspace, mirror, version, string(content))
}

func (handler *Handler) UpdateMirror(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.MirrorUpdate
	var changed generated.Mirror

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := govern(ctx, tx, workspace); err != nil {
			return err
		}

		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		found, err := hold(ctx, tx, workspace)

		if err != nil {
			return err
		}

		changed, err = handler.ChangeMirror(ctx, tx, workspace, found.ID, body)

		return err
	})

	respond(w, r, http.StatusOK, changed, err)
}

// hold locks the mirror for a change.
func hold(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) (generated.Mirror, error) {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM mirrors WHERE workspace_id = $1 FOR UPDATE", workspace); err != nil {
		return generated.Mirror{}, fmt.Errorf("lock mirror: %w", err)
	}

	return find(ctx, tx, workspace)
}

// ChangeMirror changes a mirror as the context's principal. A policy on administration governs where configuration goes
// and how much of it. Every change takes the mirror from the server that works on it, which would otherwise go on with
// the earlier settings.
func (handler *Handler) ChangeMirror(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.MirrorUpdate,
) (generated.Mirror, error) {
	const store = `
		UPDATE mirrors SET url = $2, branch = $3, enabled = $4, include_allowed = $5, host_keys = $6, lease_id = NULL,
			leased_until = NULL, next_at = now(), updated_at = now(), attempts = 0, failing_since = NULL, code = NULL
		WHERE id = $1`

	// The repository of another address is unknown, and so is what it has.
	const restart = `
		UPDATE mirrors SET revision = 0, commit = NULL, fingerprint = '', omissions = '[]', mirrored_at = NULL,
			checked_at = NULL, pending = NULL, accepted = NULL, divergence = NULL
		WHERE id = $1`

	const discard = `
		UPDATE mirrors SET credential_kind = NULL, username = NULL, public_key = NULL, generated = false,
			ciphertext = NULL, nonce = NULL, wrapped_key = NULL, key_nonce = NULL, key_id = NULL
		WHERE id = $1`

	if err := govern(ctx, tx, workspace); err != nil {
		return generated.Mirror{}, err
	}

	found, err := hold(ctx, tx, workspace)

	if err != nil {
		return found, err
	}

	if found.ID != id {
		return found, fault.Missing("mirror")
	}

	chosen := settings{branch: found.Branch, enabled: found.Enabled, included: found.IncludeAllowed}
	text := found.URL
	details := map[string]any{}

	for _, key := range found.HostKeys {
		chosen.hosts = append(chosen.hosts, key.PublicKey)
	}

	if body.URL != nil {
		text = *body.URL
	}

	moved := text != found.URL
	discarded := false

	if moved {
		discarded, err = redirect(&chosen, found, text)

		if err != nil {
			return found, err
		}

		details["previousHost"] = hostOf(found.URL)
	}

	if body.HostKeys != nil {
		chosen.hosts = *body.HostKeys
		details["hostKeys"] = len(chosen.hosts)
	}

	if body.Branch != nil && *body.Branch != found.Branch {
		chosen.branch = *body.Branch
		details["previousBranch"] = found.Branch
		moved = true
	}

	if body.Enabled != nil && *body.Enabled != found.Enabled {
		chosen.enabled = *body.Enabled
		details["enabled"] = chosen.enabled
	}

	if body.IncludeAllowed != nil && *body.IncludeAllowed != found.IncludeAllowed {
		chosen.included = *body.IncludeAllowed
		details["includeAllowed"] = chosen.included
	}

	if err := handler.check(&chosen, text); err != nil {
		return found, err
	}

	if chosen.included && !found.IncludeAllowed {
		if err := admit(ctx, tx, workspace, access.SecretDeclassify); err != nil {
			return found, err
		}
	}

	if len(details) > 0 {
		if err := handler.approve(ctx, tx, workspace, "mirror.update", found, chosen); err != nil {
			return found, err
		}
	}

	_, err = tx.Exec(
		ctx, store, id, chosen.address.Text, chosen.branch, chosen.enabled, chosen.included, chosen.hosts,
	)

	if err != nil {
		return found, fmt.Errorf("change mirror: %w", err)
	}

	if moved {
		if _, err := tx.Exec(ctx, restart, id); err != nil {
			return found, fmt.Errorf("restart mirror: %w", err)
		}
	}

	if discarded {
		if _, err := tx.Exec(ctx, discard, id); err != nil {
			return found, fmt.Errorf("discard credential: %w", err)
		}

		details["credentialRequired"] = body.Credential == nil
	}

	if body.Credential != nil {
		if err := handler.replace(ctx, tx, workspace, id, chosen.address, *body.Credential); err != nil {
			return found, err
		}

		details["credential"] = true
	}

	changed, err := find(ctx, tx, workspace)

	if err != nil {
		return found, err
	}

	return changed, record(ctx, tx, workspace, changed, "mirror.updated", details)
}

// redirect forgets the trust in the former host and reports whether its credential has to go too. A token would reach a
// host for which nobody meant it. An SSH key only signs, so the next host never sees its private half.
func redirect(chosen *settings, found generated.Mirror, text string) (bool, error) {
	former, err := remote.ParseAddress(found.URL)

	if err != nil {
		return false, fmt.Errorf("read mirror address: %w", err)
	}

	next, err := remote.ParseAddress(text)

	if err != nil {
		return false, fault.Invalid("The address must be an https or ssh URL, or have the form user@host:path.")
	}

	if former.SSH() && (!next.SSH() || former.Endpoint() != next.Endpoint()) {
		chosen.hosts = nil
	}

	return !former.SSH() || !next.SSH(), nil
}

func (handler *Handler) replace(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	address remote.Address,
	input generated.MirrorCredentialInput,
) error {
	const advance = "UPDATE mirrors SET version = version + 1 WHERE id = $1 RETURNING version"

	const store = `
		UPDATE mirrors SET credential_kind = $2, username = $3, public_key = $4, generated = $5, ciphertext = $6,
			nonce = $7, wrapped_key = $8, key_nonce = $9, key_id = $10, credential_at = now()
		WHERE id = $1`

	opened, err := prepare(address, input)

	if err != nil {
		return err
	}

	var version int

	if err := tx.QueryRow(ctx, advance, id).Scan(&version); err != nil {
		return fmt.Errorf("replace credential: %w", err)
	}

	sealed, err := handler.seal(ctx, tx, workspace, id, version, opened.secret)

	if err != nil {
		return err
	}

	_, err = tx.Exec(
		ctx, store, id, opened.kind, opened.username, opened.public, opened.generated, sealed.Ciphertext, sealed.Nonce,
		sealed.Wrapped, sealed.Binding, sealed.KeyID,
	)

	if err != nil {
		return fmt.Errorf("replace credential: %w", err)
	}

	return nil
}

func (handler *Handler) DeleteMirror(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := admit(ctx, tx, workspace, access.WorkspaceManage); err != nil {
			return err
		}

		if err := identity.RequireFresh(ctx, tx); err != nil {
			return err
		}

		found, err := hold(ctx, tx, workspace)

		if err != nil {
			return err
		}

		return handler.RemoveMirror(ctx, tx, workspace, found.ID)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// RemoveMirror deletes a mirror and its recoveries as the context's principal. The repository stays as it is.
func (handler *Handler) RemoveMirror(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	if err := admit(ctx, tx, workspace, access.WorkspaceManage); err != nil {
		return err
	}

	found, err := hold(ctx, tx, workspace)

	if err != nil {
		return err
	}

	if found.ID != id {
		return fault.Missing("mirror")
	}

	chosen := settings{branch: found.Branch}

	if chosen.address, err = remote.ParseAddress(found.URL); err != nil {
		return fmt.Errorf("read mirror address: %w", err)
	}

	if err := handler.approve(ctx, tx, workspace, "mirror.delete", found, chosen); err != nil {
		return err
	}

	for _, statement := range []string{
		"DELETE FROM mirror_recoveries WHERE workspace_id = $1", "DELETE FROM mirrors WHERE workspace_id = $1",
	} {
		if _, err := tx.Exec(ctx, statement, workspace); err != nil {
			return fmt.Errorf("delete mirror: %w", err)
		}
	}

	return record(ctx, tx, workspace, found, "mirror.deleted", map[string]any{"revision": found.MirroredRevision})
}

func (handler *Handler) approve(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	action string,
	found generated.Mirror,
	chosen settings,
) error {
	return handler.options.Gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace, Action: action, Resource: found.ID, Places: []access.Place{{}},
		Content: map[string]any{
			"url": chosen.address.Text, "branch": chosen.branch, "enabled": chosen.enabled,
			"includeAllowed": chosen.included, "hostKeys": chosen.hosts, "previousUrl": found.URL,
			"previousBranch": found.Branch, "previouslyEnabled": found.Enabled,
		},
	})
}

func hostOf(text string) string {
	address, err := remote.ParseAddress(text)

	if err != nil {
		return ""
	}

	return address.Host
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	found generated.Mirror,
	action string,
	details map[string]any,
) error {
	details["host"] = hostOf(found.URL)
	details["branch"] = found.Branch

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "mirror", Resource: found.ID, Details: details,
	})
}
