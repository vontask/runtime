package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	// workspaceLimit bounds the webhooks of one workspace.
	workspaceLimit = 10

	// defaultOverlap is in minutes.
	defaultOverlap = 24 * 60
)

// describe reads webhooks with their delivery state.
const describe = `
	SELECT w.id, w.name, w.url, w.enabled, w.types, w.suspended_at, w.delivered_at, w.failing_since, w.code, w.status,
		CASE WHEN w.failing_since IS NOT NULL AND w.enabled THEN w.next_at END, w.created_at,
		(SELECT count(*) FROM webhook_deliveries d WHERE d.webhook_id = w.id AND d.state = 'pending'),
		(SELECT max(s.expires_at) FROM webhook_secrets s WHERE s.webhook_id = w.id AND s.expires_at > now())
	FROM webhooks w WHERE w.workspace_id = $1 AND ($2::uuid IS NULL OR w.id = $2) ORDER BY w.created_at, w.id`

// Handler manages webhooks.
type Handler struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	gate access.Gate

	networks []netip.Prefix
}

func NewHandler(pool *pgxpool.Pool, vault *secrets.Vault, gate access.Gate, networks []netip.Prefix) *Handler {
	return &Handler{pool: pool, vault: vault, gate: gate, networks: networks}
}

func admit(ctx context.Context, source database.Source, workspace uuid.UUID, permission access.Permission) error {
	return access.Require(ctx, source, access.Request{Workspace: workspace, Permission: permission})
}

func (handler *Handler) ListWebhooks(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, err := read(ctx, handler.pool, workspace, nil)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WebhookList{Items: items})
}

func (handler *Handler) GetWebhook(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.WebhookPath,
) {
	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := find(ctx, handler.pool, workspace, id)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found)
}

func (handler *Handler) CreateWebhook(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.WebhookCreate
	var created generated.WebhookSecret

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = handler.add(ctx, tx, workspace, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) add(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.WebhookCreate,
) (generated.WebhookSecret, error) {
	// Every event of a transaction still running sorts after this position, and so does that of the creation itself.
	const store = `
		INSERT INTO webhooks (id, workspace_id, name, url, enabled, types, transaction)
		VALUES ($1, $2, $3, $4, $5, $6, pg_snapshot_xmin(pg_current_snapshot())) ON CONFLICT DO NOTHING`

	var empty generated.WebhookSecret

	if err := admit(ctx, tx, workspace, access.PolicyManage); err != nil {
		return empty, err
	}

	name, err := checkName(body.Name)

	if err != nil {
		return empty, err
	}

	if err := delivery.CheckAddress(body.URL, handler.networks); err != nil {
		return empty, err
	}

	if err := checkRoom(ctx, tx, workspace); err != nil {
		return empty, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return empty, fmt.Errorf("create webhook ID: %w", err)
	}

	types := []string{}

	if body.Types != nil {
		types = arrange(*body.Types)
	}

	enabled := body.Enabled == nil || *body.Enabled
	tag, err := tx.Exec(ctx, store, id, workspace, name, body.URL, enabled, types)

	if err != nil {
		return empty, fmt.Errorf("create webhook: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return empty, duplicate()
	}

	secret, err := handler.protect(ctx, tx, workspace, id, 1)

	if err != nil {
		return empty, err
	}

	created, err := find(ctx, tx, workspace, id)

	if err != nil {
		return empty, err
	}

	if enabled {
		if err := handler.approve(ctx, tx, workspace, "webhook.update", created); err != nil {
			return empty, err
		}
	}

	details := map[string]any{"enabled": enabled, "types": types}

	err = record(ctx, tx, workspace, created, "webhook.created", details)

	return generated.WebhookSecret{Webhook: created, Secret: secret}, err
}

// checkRoom keeps a workspace from adding webhooks without limit. The lock makes parallel requests count each other.
func checkRoom(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	const serial = "SELECT pg_advisory_xact_lock(hashtextextended('webhooks:' || $1::text, 0))"

	const crowd = "SELECT count(*) FROM webhooks WHERE workspace_id = $1"

	var total int

	if _, err := tx.Exec(ctx, serial, workspace); err != nil {
		return fmt.Errorf("lock webhooks: %w", err)
	}

	if err := tx.QueryRow(ctx, crowd, workspace).Scan(&total); err != nil {
		return fmt.Errorf("count webhooks: %w", err)
	}

	if total >= workspaceLimit {
		return fault.Conflict("too_many_webhooks", "Delete a webhook before you add another.")
	}

	return nil
}

func (handler *Handler) UpdateWebhook(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.WebhookPath,
) {
	ctx := r.Context()

	var body generated.WebhookUpdate
	var changed generated.Webhook

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		changed, err = handler.ChangeWebhook(ctx, tx, workspace, id, body)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, changed)
}

// ChangeWebhook changes a webhook as the context's principal. A policy on administration governs what leaves Runtime:
// whether the webhook is enabled, and which events it gets while it is.
func (handler *Handler) ChangeWebhook(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	body generated.WebhookUpdate,
) (generated.Webhook, error) {
	const store = "UPDATE webhooks SET name = $2, types = $3 WHERE id = $1"

	found, err := handler.hold(ctx, tx, workspace, id)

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

	if body.Types != nil {
		next.Types = arrange(*body.Types)
	}

	if body.Enabled != nil {
		next.Enabled = *body.Enabled
	}

	selected := !slices.Equal(next.Types, found.Types)
	switched := next.Enabled != found.Enabled

	if selected {
		details["types"] = next.Types
	}

	if switched {
		details["enabled"] = next.Enabled
	}

	if switched || (selected && next.Enabled) {
		if err := handler.approve(ctx, tx, workspace, "webhook.update", next); err != nil {
			return found, err
		}
	}

	_, err = tx.Exec(ctx, store, id, next.Name, next.Types)

	if database.Constraint(err) == "webhooks_name" {
		return found, duplicate()
	}

	if err != nil {
		return found, fmt.Errorf("change webhook: %w", err)
	}

	if switched {
		if err := toggle(ctx, tx, id, next.Enabled); err != nil {
			return found, err
		}
	}

	changed, err := find(ctx, tx, workspace, id)

	if err != nil {
		return found, err
	}

	return changed, record(ctx, tx, workspace, changed, "webhook.updated", details)
}

// toggle enables a webhook from now on. Events from the time it was disabled are not sent, but messages that were
// already waiting are.
func toggle(ctx context.Context, tx pgx.Tx, id uuid.UUID, enabled bool) error {
	const disable = "UPDATE webhooks SET enabled = false WHERE id = $1"

	const enable = `
		UPDATE webhooks SET enabled = true, suspended_at = NULL, attempts = 0, failing_since = NULL, code = NULL,
			status = NULL, next_at = now(), transaction = pg_snapshot_xmin(pg_current_snapshot()), event_id = 0
		WHERE id = $1`

	const resume = `
		UPDATE webhook_deliveries SET next_at = now(), expires_at = now() + make_interval(secs => $2)
		WHERE webhook_id = $1 AND state = 'pending'`

	if !enabled {
		if _, err := tx.Exec(ctx, disable, id); err != nil {
			return fmt.Errorf("disable webhook: %w", err)
		}

		return nil
	}

	if _, err := tx.Exec(ctx, enable, id); err != nil {
		return fmt.Errorf("enable webhook: %w", err)
	}

	if _, err := tx.Exec(ctx, resume, id, patience.Seconds()); err != nil {
		return fmt.Errorf("resume webhook deliveries: %w", err)
	}

	return nil
}

func (handler *Handler) DeleteWebhook(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.WebhookPath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.RemoveWebhook(ctx, tx, workspace, id)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// RemoveWebhook deletes a webhook with its history as the context's principal.
func (handler *Handler) RemoveWebhook(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, id uuid.UUID) error {
	found, err := handler.hold(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if err := handler.approve(ctx, tx, workspace, "webhook.delete", found); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM webhooks WHERE id = $1", id); err != nil {
		return fmt.Errorf("delete webhook: %w", err)
	}

	details := map[string]any{"pendingDeliveries": found.PendingDeliveries}

	return record(ctx, tx, workspace, found, "webhook.deleted", details)
}

func (handler *Handler) RotateWebhookSecret(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.WebhookPath,
) {
	ctx := r.Context()

	var body generated.WebhookRotation
	var rotated generated.WebhookSecret

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	overlap := defaultOverlap

	if body.OverlapMinutes != nil {
		overlap = *body.OverlapMinutes
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		rotated, err = handler.rotate(ctx, tx, workspace, id, overlap)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.Header().Set("Cache-Control", "no-store")
	httpapi.Respond(w, r, http.StatusOK, rotated)
}

// rotate adds a secret and lets the previous one sign for the overlap in minutes. Without an overlap, every earlier
// secret stops at once.
func (handler *Handler) rotate(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	overlap int,
) (generated.WebhookSecret, error) {
	const latest = "SELECT coalesce(max(version), 0) FROM webhook_secrets WHERE webhook_id = $1"

	const expire = `
		UPDATE webhook_secrets SET expires_at = least(expires_at, now() + make_interval(mins => $2))
		WHERE webhook_id = $1`

	var empty generated.WebhookSecret

	found, err := handler.hold(ctx, tx, workspace, id)

	if err != nil {
		return empty, err
	}

	if overlap > 0 && found.PreviousSecretExpiresAt != nil {
		return empty, fault.Conflict(
			"rotation_pending",
			"The previous secret still signs. Wait until it expires, or rotate without an overlap to end every earlier one.",
		)
	}

	var version int

	if err := tx.QueryRow(ctx, latest, id).Scan(&version); err != nil {
		return empty, fmt.Errorf("read signing secret: %w", err)
	}

	version++

	if _, err := tx.Exec(ctx, expire, id, overlap); err != nil {
		return empty, fmt.Errorf("end signing secret: %w", err)
	}

	secret, err := handler.protect(ctx, tx, workspace, id, version)

	if err != nil {
		return empty, err
	}

	changed, err := find(ctx, tx, workspace, id)

	if err != nil {
		return empty, err
	}

	details := map[string]any{"overlapMinutes": overlap, "version": version}

	err = record(ctx, tx, workspace, changed, "webhook.secret_rotated", details)

	return generated.WebhookSecret{Webhook: changed, Secret: secret}, err
}

// protect creates a signing secret and stores it encrypted.
func (handler *Handler) protect(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	version int,
) (string, error) {
	const store = `
		INSERT INTO webhook_secrets (id, webhook_id, workspace_id, version, ciphertext, nonce, wrapped_key, key_nonce,
			key_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	secret := generateSecret()
	sealed, err := handler.vault.Seal(ctx, tx, Secrets, workspace, id, version, secret)

	if err != nil {
		return "", err
	}

	_, err = tx.Exec(
		ctx, store, uuid.New(), id, workspace, version, sealed.Ciphertext, sealed.Nonce, sealed.Wrapped,
		sealed.Binding, sealed.KeyID,
	)

	if err != nil {
		return "", fmt.Errorf("store signing secret: %w", err)
	}

	return secret, nil
}

// entry is a delivery with its place in the history.
type entry struct {
	generated.WebhookDelivery

	position int64
}

func (handler *Handler) ListWebhookDeliveries(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.WebhookPath,
	params generated.ListWebhookDeliveriesParams,
) {
	const statement = `
		SELECT d.id, d.message::jsonb, d.state, d.attempts, d.attempted_at, d.delivered_at, d.code, d.status,
			CASE WHEN d.state = 'pending' THEN d.next_at END, d.created_at, d.position
		FROM webhook_deliveries d
		WHERE d.webhook_id = $1 AND ($2::bigint IS NULL OR d.position < $2) AND ($3::text IS NULL OR d.state = $3)
		ORDER BY d.position DESC LIMIT $4`

	ctx := r.Context()

	if err := admit(ctx, handler.pool, workspace, access.AuditRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if _, err := find(ctx, handler.pool, workspace, id); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[int64](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	rows, err := handler.pool.Query(ctx, statement, id, before, params.State, limit+1)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list webhook deliveries: %w", err))

		return
	}

	entries, err := pgx.CollectRows(rows, scanEntry)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list webhook deliveries: %w", err))

		return
	}

	entries, next, err := httpapi.Paginate(entries, limit, func(entry entry) int64 {
		return entry.position
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.WebhookDelivery, len(entries))

	for index, entry := range entries {
		items[index] = entry.WebhookDelivery
	}

	httpapi.Respond(w, r, http.StatusOK, generated.WebhookDeliveryPage{Items: items, NextCursor: next})
}

func (handler *Handler) RetryWebhookDelivery(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.WebhookPath,
	chosen generated.WebhookDeliveryPath,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.repeat(ctx, tx, workspace, id, chosen)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) repeat(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	chosen uuid.UUID,
) error {
	const statement = `
		UPDATE webhook_deliveries SET state = 'pending', next_at = now(), delivered_at = NULL,
			expires_at = now() + make_interval(secs => $3)
		WHERE webhook_id = $1 AND id = $2 RETURNING event_id`

	found, err := handler.hold(ctx, tx, workspace, id)

	if err != nil {
		return err
	}

	if !found.Enabled {
		return fault.Conflict("webhook_disabled", "Enable the webhook before you send a message again.")
	}

	var event string

	err = tx.QueryRow(ctx, statement, id, chosen, patience.Seconds()).Scan(&event)

	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Missing("delivery")
	}

	if err != nil {
		return fmt.Errorf("repeat webhook delivery: %w", err)
	}

	details := map[string]any{"deliveryId": chosen, "eventId": event}

	return record(ctx, tx, workspace, found, "webhook.delivery_retried", details)
}

// hold locks a webhook that the caller may change.
func (handler *Handler) hold(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Webhook, error) {
	const lock = "SELECT 1 FROM webhooks WHERE workspace_id = $1 AND id = $2 FOR UPDATE"

	if err := admit(ctx, tx, workspace, access.PolicyManage); err != nil {
		return generated.Webhook{}, err
	}

	if _, err := tx.Exec(ctx, lock, workspace, id); err != nil {
		return generated.Webhook{}, fmt.Errorf("lock webhook: %w", err)
	}

	return find(ctx, tx, workspace, id)
}

func (handler *Handler) approve(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	action string,
	next generated.Webhook,
) error {
	return handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    action,
		Resource:  next.ID,
		Places:    []access.Place{{}},
		Content:   map[string]any{"name": next.Name, "url": next.URL, "enabled": next.Enabled, "types": next.Types},
	})
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	webhook generated.Webhook,
	action string,
	details map[string]any,
) error {
	outline(details, webhook.Name, webhook.URL)

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "webhook", Resource: webhook.ID, Details: details,
	})
}

func find(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Webhook, error) {
	found, err := read(ctx, source, workspace, &id)

	if err != nil {
		return generated.Webhook{}, err
	}

	if len(found) == 0 {
		return generated.Webhook{}, fault.Missing("webhook")
	}

	return found[0], nil
}

func read(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id *uuid.UUID,
) ([]generated.Webhook, error) {
	rows, err := source.Query(ctx, describe, workspace, id)

	if err != nil {
		return nil, fmt.Errorf("read webhooks: %w", err)
	}

	webhooks, err := pgx.CollectRows(rows, scanWebhook)

	if err != nil {
		return nil, fmt.Errorf("read webhooks: %w", err)
	}

	return webhooks, nil
}

func scanWebhook(row pgx.CollectableRow) (generated.Webhook, error) {
	var found generated.Webhook

	err := row.Scan(
		&found.ID,
		&found.Name,
		&found.URL,
		&found.Enabled,
		&found.Types,
		&found.SuspendedAt,
		&found.DeliveredAt,
		&found.FailingSince,
		&found.Code,
		&found.Status,
		&found.NextAttemptAt,
		&found.CreatedAt,
		&found.PendingDeliveries,
		&found.PreviousSecretExpiresAt,
	)

	switch {
	case found.SuspendedAt != nil:
		found.State = generated.WebhookStateSuspended
	case !found.Enabled:
		found.State = generated.WebhookStateDisabled
	case found.FailingSince != nil:
		found.State = generated.WebhookStateFailing
	case found.PendingDeliveries > 0:
		found.State = generated.WebhookStatePending
	default:
		found.State = generated.WebhookStateCurrent
	}

	return found, err
}

func scanEntry(row pgx.CollectableRow) (entry, error) {
	var found entry
	var message []byte

	err := row.Scan(
		&found.ID,
		&message,
		&found.State,
		&found.Attempts,
		&found.AttemptedAt,
		&found.DeliveredAt,
		&found.Code,
		&found.Status,
		&found.NextAttemptAt,
		&found.CreatedAt,
		&found.position,
	)

	if err != nil {
		return found, err
	}

	return found, json.Unmarshal(message, &found.Message)
}

func checkName(text string) (string, error) {
	name := strings.TrimSpace(text)

	if name == "" || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fault.Invalid("A name needs visible text without control characters.")
	}

	return name, nil
}

func duplicate() error {
	return fault.Conflict("webhook_exists", "Another webhook already has this name.")
}

// arrange makes lists with the same content equal.
func arrange(types []string) []string {
	arranged := slices.Clone(types)

	slices.Sort(arranged)

	return slices.Compact(arranged)
}

// selects reports whether a webhook wants an event of the type.
func selects(types []string, kind string) bool {
	if len(types) == 0 || slices.Contains(types, kind) {
		return true
	}

	family, _, _ := strings.Cut(kind, ".")

	return slices.Contains(types, family+".*")
}
