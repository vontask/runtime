package delivery

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/netip"
	"net/url"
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
)

// ownerLimit bounds the destinations of one workspace or of the installation.
const ownerLimit = 10

// describe reads destinations with their delivery state. A zero owner stands for the installation.
const describe = `
	SELECT d.id, d.name, d.kind, d.format, d.url, d.storage, d.enabled, d.ciphertext IS NOT NULL, d.created_at, state.sequence,
		state.delivered_at, state.failing_since, state.code, state.status, state.next_at, state.pending
	FROM audit_destinations d LEFT JOIN LATERAL (
		SELECT min(p.sequence) AS sequence, max(p.delivered_at) AS delivered_at, min(p.failing_since) AS failing_since,
			(array_agg(p.code ORDER BY p.failing_since) FILTER (WHERE p.code IS NOT NULL))[1] AS code,
			(array_agg(p.status ORDER BY p.failing_since) FILTER (WHERE p.code IS NOT NULL))[1] AS status,
			min(p.next_at) FILTER (WHERE p.code IS NOT NULL) AS next_at,
			coalesce(sum(waiting.total), 0)::bigint AS pending
		FROM audit_positions p CROSS JOIN LATERAL (
			SELECT count(*) AS total FROM audit_seals s WHERE s.chain = p.chain AND s.sequence > p.sequence
		) AS waiting
		WHERE p.destination_id = d.id
	) AS state ON true
	WHERE coalesce(d.workspace_id, '00000000-0000-0000-0000-000000000000') = $1 AND ($2::uuid IS NULL OR d.id = $2)
	ORDER BY d.created_at, d.id`

// Handler manages destinations.
type Handler struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	gate access.Gate

	networks []netip.Prefix
}

func NewHandler(pool *pgxpool.Pool, vault *secrets.Vault, gate access.Gate, networks []netip.Prefix) *Handler {
	return &Handler{pool: pool, vault: vault, gate: gate, networks: networks}
}

func admit(ctx context.Context, source database.Source, owner uuid.UUID, permission access.Permission) error {
	if owner != uuid.Nil {
		return access.Require(ctx, source, access.Request{Workspace: owner, Permission: permission})
	}

	if !access.Current(ctx).Administrator {
		return fault.Forbidden("Only an installation administrator can use the installation's audit log.")
	}

	return nil
}

func (handler *Handler) list(w http.ResponseWriter, r *http.Request, owner uuid.UUID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, owner, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, err := read(ctx, handler.pool, owner, nil)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DestinationList{Items: items})
}

func (handler *Handler) show(w http.ResponseWriter, r *http.Request, owner uuid.UUID, id uuid.UUID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, owner, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := find(ctx, handler.pool, owner, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

func (handler *Handler) create(w http.ResponseWriter, r *http.Request, owner uuid.UUID) {
	ctx := r.Context()

	var body generated.DestinationCreate
	var created generated.Destination

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = handler.add(ctx, tx, owner, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) add(
	ctx context.Context,
	tx pgx.Tx,
	owner uuid.UUID,
	body generated.DestinationCreate,
) (generated.Destination, error) {
	const store = `
		INSERT INTO audit_destinations (id, workspace_id, name, url, enabled, kind, format, storage)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`

	const follow = "INSERT INTO audit_positions (destination_id, chain) VALUES ($1, $2)"

	var empty generated.Destination

	if err := admit(ctx, tx, owner, access.PolicyManage); err != nil {
		return empty, err
	}

	name, err := checkName(body.Name)

	if err != nil {
		return empty, err
	}

	if err := CheckAddress(body.URL, handler.networks); err != nil {
		return empty, err
	}

	kind, format, err := checkShape(body)

	if err != nil {
		return empty, err
	}

	if err := checkRoom(ctx, tx, owner); err != nil {
		return empty, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return empty, fmt.Errorf("create destination ID: %w", err)
	}

	enabled := body.Enabled == nil || *body.Enabled
	tag, err := tx.Exec(ctx, store, id, optional(owner), name, body.URL, enabled, kind, format, body.Storage)

	if err != nil {
		return empty, fmt.Errorf("create destination: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return empty, fault.Conflict("destination_exists", "Another destination already has this name.")
	}

	if _, err := tx.Exec(ctx, follow, id, owner); err != nil {
		return empty, fmt.Errorf("create destination: %w", err)
	}

	if body.Credential != nil {
		if err := handler.protect(ctx, tx, owner, id, *body.Credential); err != nil {
			return empty, err
		}
	}

	created, err := find(ctx, tx, owner, id)

	if err != nil {
		return empty, err
	}

	if enabled {
		if err := handler.approve(ctx, tx, owner, "destination.update", created); err != nil {
			return empty, err
		}
	}

	details := map[string]any{"enabled": enabled}

	outline(created, details)

	return created, record(ctx, tx, owner, created, "destination.created", details)
}

// checkRoom keeps one owner from adding destinations without limit. The lock makes parallel requests count each other.
func checkRoom(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	const serial = "SELECT pg_advisory_xact_lock(hashtextextended('audit-destinations:' || $1::text, 0))"

	const crowd = `
		SELECT count(*) FROM audit_destinations
		WHERE kind <> 'stream' AND coalesce(workspace_id, '00000000-0000-0000-0000-000000000000') = $1`

	var total int

	if _, err := tx.Exec(ctx, serial, owner); err != nil {
		return fmt.Errorf("lock destinations: %w", err)
	}

	if err := tx.QueryRow(ctx, crowd, owner).Scan(&total); err != nil {
		return fmt.Errorf("count destinations: %w", err)
	}

	if total >= ownerLimit {
		return fault.Conflict("too_many_destinations", "Delete a destination before you add another.")
	}

	return nil
}

func (handler *Handler) change(w http.ResponseWriter, r *http.Request, owner uuid.UUID, id uuid.UUID) {
	ctx := r.Context()

	var body generated.DestinationUpdate
	var changed generated.Destination

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		changed, err = handler.ChangeDestination(ctx, tx, owner, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, changed)
}

// ChangeDestination changes a destination as the context's principal. A policy on administration governs only whether it
// receives records. The audit record says that the credential changed, never what it is.
func (handler *Handler) ChangeDestination(
	ctx context.Context,
	tx pgx.Tx,
	owner uuid.UUID,
	id uuid.UUID,
	body generated.DestinationUpdate,
) (generated.Destination, error) {
	const store = "UPDATE audit_destinations SET name = $2, enabled = $3, storage = $4 WHERE id = $1"

	// Retention may move on while a destination is off, so its batch is chosen again.
	const release = "UPDATE audit_positions SET pending = NULL WHERE destination_id = $1"

	const retry = "UPDATE audit_positions SET next_at = now() WHERE destination_id = $1"

	found, err := handler.hold(ctx, tx, owner, id)

	if err != nil {
		return found, err
	}

	next := found
	details := map[string]any{}

	if body.Name != nil {
		if next.Name, err = checkName(*body.Name); err != nil {
			return found, err
		}

		if next.Name != found.Name {
			details["previousName"] = found.Name
		}
	}

	if body.Enabled != nil && *body.Enabled != found.Enabled {
		next.Enabled = *body.Enabled
		details["enabled"] = next.Enabled

		if err := handler.approve(ctx, tx, owner, "destination.update", next); err != nil {
			return found, err
		}
	}

	if body.Credential != nil && *body.Credential == "" && needsCredential(found.Kind, found.Format) {
		return found, fault.Invalid("This destination cannot work without a credential.")
	}

	if body.AccessKeyID != nil {
		if found.Storage == nil {
			return found, fault.Invalid("Only a bucket has an access key.")
		}

		if !printable(*body.AccessKeyID) {
			return found, fault.Invalid("An access key can hold only printable ASCII characters without spaces.")
		}

		storage := *found.Storage
		storage.AccessKeyID = *body.AccessKeyID
		next.Storage = &storage

		if storage.AccessKeyID != found.Storage.AccessKeyID {
			details["accessKeyChanged"] = true
		}
	}

	_, err = tx.Exec(ctx, store, id, next.Name, next.Enabled, next.Storage)

	if database.Constraint(err) == "audit_destinations_name" {
		return found, fault.Conflict("destination_exists", "Another destination already has this name.")
	}

	if err != nil {
		return found, fmt.Errorf("change destination: %w", err)
	}

	if body.Credential != nil {
		if err := handler.protect(ctx, tx, owner, id, *body.Credential); err != nil {
			return found, err
		}

		details["credentialChanged"] = true
	}

	if !next.Enabled {
		if _, err := tx.Exec(ctx, release, id); err != nil {
			return found, fmt.Errorf("change destination: %w", err)
		}
	}

	// Whatever was wrong may be fixed now.
	if _, err := tx.Exec(ctx, retry, id); err != nil {
		return found, fmt.Errorf("change destination: %w", err)
	}

	changed, err := find(ctx, tx, owner, id)

	if err != nil {
		return found, err
	}

	return changed, record(ctx, tx, owner, changed, "destination.updated", details)
}

func (handler *Handler) remove(w http.ResponseWriter, r *http.Request, owner uuid.UUID, id uuid.UUID) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RemoveDestination(ctx, tx, owner, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// RemoveDestination deletes a destination as the context's principal.
func (handler *Handler) RemoveDestination(ctx context.Context, tx pgx.Tx, owner uuid.UUID, id uuid.UUID) error {
	found, err := handler.hold(ctx, tx, owner, id)

	if err != nil {
		return err
	}

	if err := handler.approve(ctx, tx, owner, "destination.delete", found); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM audit_destinations WHERE id = $1", id); err != nil {
		return fmt.Errorf("delete destination: %w", err)
	}

	details := map[string]any{"pendingRecords": found.PendingRecords}

	return record(ctx, tx, owner, found, "destination.deleted", details)
}

// hold locks a destination that the caller may change.
func (handler *Handler) hold(
	ctx context.Context,
	tx pgx.Tx,
	owner uuid.UUID,
	id uuid.UUID,
) (generated.Destination, error) {
	if err := admit(ctx, tx, owner, access.PolicyManage); err != nil {
		return generated.Destination{}, err
	}

	if _, err := tx.Exec(ctx, "SELECT 1 FROM audit_destinations WHERE id = $1 FOR UPDATE", id); err != nil {
		return generated.Destination{}, fmt.Errorf("lock destination: %w", err)
	}

	found, err := find(ctx, tx, owner, id)

	if err == nil && found.Kind == kindStream {
		err = fault.Conflict(
			"destination_fixed", "The stream is configured in the server's settings and can only be changed by the operator.",
		)
	}

	return found, err
}

// approve asks the policies of a workspace. None can govern the installation.
func (handler *Handler) approve(
	ctx context.Context,
	tx pgx.Tx,
	owner uuid.UUID,
	action string,
	next generated.Destination,
) error {
	if owner == uuid.Nil {
		return nil
	}

	content := map[string]any{"name": next.Name, "url": *next.URL, "enabled": next.Enabled}

	outline(next, content)

	return handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: owner,
		Action:    action,
		Resource:  next.ID,
		Places:    []access.Place{{}},
		Content:   content,
	})
}

// protect stores a credential encrypted, or removes it when the value is empty.
func (handler *Handler) protect(ctx context.Context, tx pgx.Tx, owner uuid.UUID, id uuid.UUID, value string) error {
	const advance = `
		UPDATE audit_destinations SET credential_version = credential_version + 1, ciphertext = NULL, nonce = NULL,
			wrapped_key = NULL, key_nonce = NULL, key_id = NULL
		WHERE id = $1 RETURNING credential_version`

	const store = `
		UPDATE audit_destinations SET ciphertext = $2, nonce = $3, wrapped_key = $4, key_nonce = $5, key_id = $6
		WHERE id = $1`

	var version int

	if value != "" && !printable(value) {
		return fault.Invalid("A credential can hold only printable ASCII characters without spaces.")
	}

	if err := tx.QueryRow(ctx, advance, id).Scan(&version); err != nil {
		return fmt.Errorf("replace credential: %w", err)
	}

	if value == "" {
		return nil
	}

	sealed, err := handler.vault.Seal(ctx, tx, Credentials, owner, id, version, value)

	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, store, id, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped, sealed.Binding, sealed.KeyID)

	if err != nil {
		return fmt.Errorf("store credential: %w", err)
	}

	return nil
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	owner uuid.UUID,
	destination generated.Destination,
	action string,
	details map[string]any,
) error {
	details["name"] = destination.Name

	// Some receivers put a token in the path, so only the host is recorded.
	if destination.URL != nil {
		if target, err := url.Parse(*destination.URL); err == nil {
			details["host"] = target.Host
		}
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: owner, Action: action, Kind: "destination", Resource: destination.ID, Details: details,
	})
}

func find(
	ctx context.Context,
	source database.Source,
	owner uuid.UUID,
	id uuid.UUID,
) (generated.Destination, error) {
	found, err := read(ctx, source, owner, &id)

	if err != nil {
		return generated.Destination{}, err
	}

	if len(found) == 0 {
		return generated.Destination{}, fault.Missing("destination")
	}

	return found[0], nil
}

func read(
	ctx context.Context,
	source database.Source,
	owner uuid.UUID,
	id *uuid.UUID,
) ([]generated.Destination, error) {
	rows, err := source.Query(ctx, describe, owner, id)

	if err != nil {
		return nil, fmt.Errorf("read destinations: %w", err)
	}

	destinations, err := pgx.CollectRows(rows, scan)

	if err != nil {
		return nil, fmt.Errorf("read destinations: %w", err)
	}

	return destinations, nil
}

func scan(row pgx.CollectableRow) (generated.Destination, error) {
	var found generated.Destination

	err := row.Scan(
		&found.ID,
		&found.Name,
		&found.Kind,
		&found.Format,
		&found.URL,
		&found.Storage,
		&found.Enabled,
		&found.Authenticated,
		&found.CreatedAt,
		&found.DeliveredThrough,
		&found.DeliveredAt,
		&found.FailingSince,
		&found.Code,
		&found.Status,
		&found.NextAttemptAt,
		&found.PendingRecords,
	)

	// A stream has a position in every chain, so no single one describes it.
	if found.Kind == kindStream {
		found.DeliveredThrough = nil
	}

	switch {
	case !found.Enabled:
		found.State = generated.DestinationStateDisabled
	case found.FailingSince != nil:
		found.State = generated.DestinationStateFailing
	case found.PendingRecords > 0:
		found.State = generated.DestinationStatePending
	default:
		found.State = generated.DestinationStateCurrent
	}

	return found, err
}

func checkName(text string) (string, error) {
	name := strings.TrimSpace(text)

	if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fault.Invalid("A name needs visible text without control characters.")
	}

	return name, nil
}

// outline describes what sets a destination apart from an endpoint that receives newline-delimited JSON.
func outline(destination generated.Destination, target map[string]any) {
	if destination.Format != generated.Ndjson {
		target["format"] = string(destination.Format)
	}

	if destination.Storage != nil {
		target["bucket"] = destination.Storage.Bucket

		if destination.Storage.Prefix != nil {
			target["prefix"] = *destination.Storage.Prefix
		}
	}
}

func needsCredential(kind generated.DestinationKind, format generated.DestinationFormat) bool {
	return kind == generated.DestinationKindS3 || format == generated.SplunkHec
}

// printable reports a value of printable ASCII characters without spaces, which a header can carry.
func printable(value string) bool {
	return value != "" && !strings.ContainsFunc(value, func(symbol rune) bool {
		return symbol <= ' ' || symbol > '~'
	})
}

// checkShape checks that the kind, format, and storage of a new destination fit each other.
func checkShape(body generated.DestinationCreate) (generated.DestinationKind, generated.DestinationFormat, error) {
	kind, format := generated.DestinationKindHTTPS, generated.Ndjson

	if body.Kind != nil {
		kind = generated.DestinationKind(*body.Kind)
	}

	if body.Format != nil {
		format = *body.Format
	}

	var err error

	switch {
	case kind != generated.DestinationKindHTTPS && kind != generated.DestinationKindS3:
		err = fault.Invalid("A destination is an HTTPS endpoint or an S3 bucket.")
	case !format.Valid():
		err = fault.Invalid("The format must be ndjson, splunk_hec, or ecs.")
	case kind == generated.DestinationKindS3 && format != generated.Ndjson:
		err = fault.Invalid("A bucket holds newline-delimited JSON.")
	case (kind == generated.DestinationKindS3) != (body.Storage != nil):
		err = fault.Invalid("A bucket needs its storage settings, and an endpoint has none.")
	case needsCredential(kind, format) && body.Credential == nil:
		err = fault.Invalid("This destination needs a credential.")
	case body.Storage != nil:
		err = checkStorage(*body.Storage)
	}

	return kind, format, err
}

var (
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

	regionName = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)
)

func checkStorage(storage generated.DestinationStorage) error {
	prefix := ""

	if storage.Prefix != nil {
		prefix = *storage.Prefix
	}

	switch {
	case !bucketName.MatchString(storage.Bucket):
		return fault.Invalid("The bucket name is not valid.")
	case !regionName.MatchString(storage.Region):
		return fault.Invalid("The region is not valid.")
	case !printable(storage.AccessKeyID):
		return fault.Invalid("An access key can hold only printable ASCII characters without spaces.")
	case prefix != "" && (!printable(prefix) || !fs.ValidPath(prefix) || prefix == "."):
		return fault.Invalid("A prefix is a path without empty, dot, or leading parts.")
	case storage.LockDays != nil && (*storage.LockDays < 1 || *storage.LockDays > 36500):
		return fault.Invalid("Object lock keeps objects between 1 and 36500 days.")
	case storage.LockMode != nil && (storage.LockDays == nil || !storage.LockMode.Valid()):
		return fault.Invalid("A lock mode is governance or compliance, and needs the number of days.")
	}

	return nil
}

func optional(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}

	return &id
}
