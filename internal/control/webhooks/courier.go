// Package webhooks tells systems outside Runtime about events. A message identifies what changed and never carries
// configuration, and nothing that an endpoint answers has any effect except whether the message counts as delivered.
package webhooks

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	defaultPollInterval = 2 * time.Second

	pruneInterval = time.Hour

	// answerTimeout is how long an endpoint has to accept one message.
	answerTimeout = 15 * time.Second

	leaseTime = 2 * time.Minute

	// workers bounds how many slow endpoints can hold back the others.
	workers = 8

	collectLimit = 500

	// probeCeiling is the longest time between two attempts at an endpoint that accepts nothing.
	probeCeiling = 5 * time.Minute

	// retryCeiling is the longest time between two attempts at one message while others succeed.
	retryCeiling = time.Hour

	// patience is how long a message is retried, and how long an endpoint may fail before it is disabled.
	patience = 72 * time.Hour

	// retention is as long as events themselves are kept.
	retention = 7 * 24 * time.Hour

	// noticeAttempts is how many failures in a row are recorded, so one lost connection is not.
	noticeAttempts = 3
)

// Secrets is the shelf of the secrets that sign messages.
var Secrets = secrets.Shelf{
	Name:     "webhookSecrets",
	Table:    "webhook_secrets",
	Kind:     "webhook:",
	Identity: "workspace_id, webhook_id, version",
	Present:  "true",
}

// Options configures the courier for one server.
type Options struct {
	// Networks lists private or reserved networks that endpoints may be in.
	Networks []netip.Prefix

	// Roots verifies endpoints instead of the system's certificates when it is set.
	Roots *x509.CertPool

	// PollInterval is how often messages are sent. It defaults to two seconds.
	PollInterval time.Duration
}

// Courier sends messages. Every server replica runs one, and leases divide the work.
type Courier struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	logger *slog.Logger

	client *http.Client

	pollInterval time.Duration
}

func NewCourier(
	pool *pgxpool.Pool,
	vault *secrets.Vault,
	options Options,
	logger *slog.Logger,
) *Courier {
	courier := &Courier{
		pool: pool, vault: vault, logger: logger, client: delivery.NewClient(options.Networks, options.Roots),
		pollInterval: options.PollInterval,
	}

	if courier.pollInterval <= 0 {
		courier.pollInterval = defaultPollInterval
	}

	return courier
}

// Run sends until the context ends.
func (courier *Courier) Run(ctx context.Context) {
	var tasks sync.WaitGroup

	for range workers {
		tasks.Go(func() {
			courier.repeat(ctx, courier.pollInterval, courier.Drain)
		})
	}

	tasks.Go(func() {
		courier.repeat(ctx, pruneInterval, courier.Prune)
	})

	tasks.Wait()
}

func (courier *Courier) repeat(ctx context.Context, interval time.Duration, work func(context.Context) error) {
	ticker := time.NewTicker(interval)

	defer ticker.Stop()

	for {
		if err := work(ctx); err != nil && ctx.Err() == nil {
			courier.logger.ErrorContext(ctx, "Webhooks could not be processed.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Prune deletes the history that is older than any event, and secrets that no longer sign.
func (courier *Courier) Prune(ctx context.Context) error {
	const history = "DELETE FROM webhook_deliveries WHERE created_at < now() - make_interval(secs => $1)"

	const expired = "DELETE FROM webhook_secrets WHERE expires_at < now()"

	if _, err := courier.pool.Exec(ctx, history, retention.Seconds()); err != nil {
		return fmt.Errorf("prune webhook deliveries: %w", err)
	}

	if _, err := courier.pool.Exec(ctx, expired); err != nil {
		return fmt.Errorf("prune webhook secrets: %w", err)
	}

	return nil
}

// job is one leased webhook.
type job struct {
	lease uuid.UUID

	webhook uuid.UUID

	workspace uuid.UUID

	name string

	address string

	types []string

	attempts int
}

// parcel is one message that is due.
type parcel struct {
	id uuid.UUID

	event string

	message string

	attempts int
}

// Drain sends every message that is due. One webhook has one message under way at a time, over all servers.
func (courier *Courier) Drain(ctx context.Context) error {
	for ctx.Err() == nil {
		claimed, err := courier.claim(ctx)

		if err != nil || claimed == nil {
			return err
		}

		if err := courier.serve(ctx, *claimed); err != nil {
			return err
		}
	}

	return nil
}

func (courier *Courier) claim(ctx context.Context) (*job, error) {
	// The webhook that waited longest comes first, so a busy one cannot hold back the others.
	const statement = `
		WITH due AS (
			SELECT w.id FROM webhooks w
			WHERE w.enabled AND w.next_at <= now() AND (w.leased_until IS NULL OR w.leased_until < now()) AND (
				EXISTS (
					SELECT 1 FROM webhook_deliveries d
					WHERE d.webhook_id = w.id AND d.state = 'pending' AND d.next_at <= now()
				) OR EXISTS (
					SELECT 1 FROM events e
					WHERE e.workspace_id = w.workspace_id AND (e.transaction, e.id) > (w.transaction, w.event_id)
						AND e.transaction < ` + database.Settled + `
				)
			)
			ORDER BY w.next_at LIMIT 1 FOR UPDATE OF w SKIP LOCKED
		)
		UPDATE webhooks w SET lease_id = $1, leased_until = now() + make_interval(secs => $2)
		FROM due WHERE w.id = due.id
		RETURNING w.lease_id, w.id, w.workspace_id, w.name, w.url, w.types, w.attempts`

	var claimed job

	err := courier.pool.QueryRow(ctx, statement, uuid.New(), leaseTime.Seconds()).Scan(
		&claimed.lease,
		&claimed.webhook,
		&claimed.workspace,
		&claimed.name,
		&claimed.address,
		&claimed.types,
		&claimed.attempts,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim webhook: %w", err)
	}

	return &claimed, nil
}

func (courier *Courier) serve(ctx context.Context, claimed job) error {
	if err := courier.collect(ctx, claimed); err != nil {
		return err
	}

	due, err := courier.pick(ctx, claimed)

	if err != nil {
		return err
	}

	if due == nil {
		return courier.release(ctx, claimed)
	}

	failed := courier.send(ctx, claimed, *due)

	// A server that is stopping leaves the message to the next one, which waits for the lease to end.
	if ctx.Err() != nil {
		return nil //nolint:nilerr // Stopping is not a failure.
	}

	if failed != nil {
		return courier.postpone(ctx, claimed, *due, *failed)
	}

	return courier.confirm(ctx, claimed, *due)
}

// collect turns new events into deliveries. The state is the one that the resource has now, which can already be a
// later one than when the event happened.
func (courier *Courier) collect(ctx context.Context, claimed job) error {
	const lock = `
		SELECT transaction::text, event_id FROM webhooks WHERE id = $1 AND lease_id = $2 FOR NO KEY UPDATE`

	const read = `
		SELECT e.transaction::text, e.id, e.type, e.resource_id, e.scope_id, e.environment_id, e.at,
			CASE split_part(e.type, '.', 1)
				WHEN 'deployment' THEN (SELECT d.state FROM deployments d WHERE d.id = e.resource_id)
				WHEN 'operation' THEN (SELECT o.state FROM operations o WHERE o.id = e.resource_id)
				WHEN 'instance' THEN (
					SELECT o.state FROM instance_observations o WHERE o.instance_id = e.resource_id
				)
				WHEN 'proposal' THEN (SELECT p.state FROM proposals p WHERE p.id = e.resource_id)
				WHEN 'draft' THEN (SELECT d.state FROM drafts d WHERE d.id = e.resource_id)
				WHEN 'agent' THEN (
					SELECT CASE WHEN a.revoked_at IS NOT NULL THEN 'revoked'
						WHEN a.reported_at IS NULL OR a.reported_at <= now() - make_interval(secs => $5) THEN 'offline'
						WHEN NOT coalesce(a.protocol = ANY ($6), false) THEN 'incompatible' ELSE 'online' END
					FROM agents a WHERE a.id = e.resource_id
				)
			END
		FROM events e
		WHERE e.workspace_id = $1 AND (e.transaction, e.id) > ($2::text::xid8, $3::bigint)
			AND e.transaction < ` + database.Settled + `
		ORDER BY e.transaction, e.id LIMIT $4`

	const store = `
		INSERT INTO webhook_deliveries (id, webhook_id, event_id, message, expires_at)
		SELECT item.id, $1, item.event, item.message, now() + make_interval(secs => $2)
		FROM unnest($3::uuid[], $4::text[], $5::text[]) WITH ORDINALITY AS item (id, event, message, number)
		ORDER BY item.number ON CONFLICT (webhook_id, event_id) DO NOTHING`

	const advance = "UPDATE webhooks SET transaction = $2::text::xid8, event_id = $3 WHERE id = $1"

	return database.Transact(ctx, courier.pool, func(tx pgx.Tx) error {
		var transaction string
		var number int64

		err := tx.QueryRow(ctx, lock, claimed.webhook, claimed.lease).Scan(&transaction, &number)

		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("lock webhook: %w", err)
		}

		rows, err := tx.Query(
			ctx, read, claimed.workspace, transaction, number, collectLimit, protocol.ReportDeadline.Seconds(),
			protocol.Supported(),
		)

		if err != nil {
			return fmt.Errorf("read events: %w", err)
		}

		var message generated.WebhookMessage
		var ids []uuid.UUID
		var names, messages []string

		targets := []any{
			&transaction, &number, &message.Type, &message.ResourceID, &message.ScopeID, &message.EnvironmentID,
			&message.At, &message.State,
		}

		tag, err := pgx.ForEachRow(rows, targets, func() error {
			if !selects(claimed.types, message.Type) {
				return nil
			}

			id, err := uuid.NewV7()

			if err != nil {
				return fmt.Errorf("create delivery ID: %w", err)
			}

			message.ID = fmt.Sprintf("%s-%d", transaction, number)
			message.WorkspaceID = claimed.workspace
			message.At = message.At.UTC()

			content, err := json.Marshal(message)

			if err != nil {
				return fmt.Errorf("encode message: %w", err)
			}

			ids = append(ids, id)
			names = append(names, message.ID)
			messages = append(messages, string(content))

			return nil
		})

		if err != nil {
			return fmt.Errorf("read events: %w", err)
		}

		if tag.RowsAffected() == 0 {
			return nil
		}

		if len(ids) > 0 {
			_, err := tx.Exec(ctx, store, claimed.webhook, patience.Seconds(), ids, names, messages)

			if err != nil {
				return fmt.Errorf("store webhook deliveries: %w", err)
			}
		}

		if _, err := tx.Exec(ctx, advance, claimed.webhook, transaction, number); err != nil {
			return fmt.Errorf("move webhook position: %w", err)
		}

		return nil
	})
}

func (courier *Courier) pick(ctx context.Context, claimed job) (*parcel, error) {
	const statement = `
		SELECT id, event_id, message, attempts FROM webhook_deliveries
		WHERE webhook_id = $1 AND state = 'pending' AND next_at <= now() ORDER BY position LIMIT 1`

	var due parcel

	err := courier.pool.QueryRow(ctx, statement, claimed.webhook).
		Scan(&due.id, &due.event, &due.message, &due.attempts)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read webhook delivery: %w", err)
	}

	return &due, nil
}

func (courier *Courier) release(ctx context.Context, claimed job) error {
	const statement = `
		UPDATE webhooks SET next_at = now(), lease_id = NULL, leased_until = NULL WHERE id = $1 AND lease_id = $2`

	if _, err := courier.pool.Exec(ctx, statement, claimed.webhook, claimed.lease); err != nil {
		return fmt.Errorf("release webhook: %w", err)
	}

	return nil
}

func (courier *Courier) send(ctx context.Context, claimed job, due parcel) *delivery.Failure {
	keys, err := courier.unlock(ctx, claimed)

	if err != nil {
		if ctx.Err() == nil {
			courier.logger.ErrorContext(
				ctx, "A webhook's signing secret could not be read.", "webhook", claimed.webhook, "error", err,
			)
		}

		return &delivery.Failure{Code: delivery.CodeCredential}
	}

	content := []byte(due.message)
	header, err := signMessage(due.event, content, keys, time.Now())

	if err != nil {
		return &delivery.Failure{Code: delivery.CodeCredential}
	}

	limited, cancel := context.WithTimeout(ctx, answerTimeout)

	defer cancel()

	return delivery.Post(limited, courier.client, claimed.address, header, content)
}

// unlock returns every secret that still signs, newest first.
func (courier *Courier) unlock(ctx context.Context, claimed job) ([]string, error) {
	const statement = `
		SELECT version, ciphertext, nonce, wrapped_key, key_nonce, key_id FROM webhook_secrets
		WHERE webhook_id = $1 AND (expires_at IS NULL OR expires_at > now()) ORDER BY version DESC`

	var version int
	var sealed secrets.Envelope
	var keys []string

	rows, err := courier.pool.Query(ctx, statement, claimed.webhook)

	if err != nil {
		return nil, fmt.Errorf("read signing secrets: %w", err)
	}

	targets := []any{
		&version, &sealed.Ciphertext, &sealed.Nonce, &sealed.Wrapped, &sealed.Binding, &sealed.KeyID,
	}

	_, err = pgx.ForEachRow(rows, targets, func() error {
		key, err := courier.vault.Unseal(ctx, Secrets, claimed.workspace, claimed.webhook, version, sealed)

		if err != nil {
			return err
		}

		keys = append(keys, key)

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read signing secrets: %w", err)
	}

	if len(keys) == 0 {
		return nil, errors.New("no secret signs this webhook")
	}

	return keys, nil
}

func (courier *Courier) confirm(ctx context.Context, claimed job, due parcel) error {
	const settle = `
		UPDATE webhooks SET delivered_at = now(), attempts = 0, next_at = now(), failing_since = NULL, code = NULL,
			status = NULL, lease_id = NULL, leased_until = NULL
		WHERE id = $1 AND lease_id = $2`

	const finish = `
		UPDATE webhook_deliveries SET state = 'delivered', attempts = attempts + 1, attempted_at = now(),
			delivered_at = now(), code = NULL, status = NULL
		WHERE id = $1`

	// The others failed for the same reason, which is gone.
	const hasten = "UPDATE webhook_deliveries SET next_at = now() WHERE webhook_id = $1 AND state = 'pending'"

	return database.Transact(ctx, courier.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, settle, claimed.webhook, claimed.lease)

		if err != nil {
			return fmt.Errorf("record webhook delivery: %w", err)
		}

		// Another server took over after the lease ended. It sends the message again.
		if tag.RowsAffected() == 0 {
			return nil
		}

		if _, err := tx.Exec(ctx, finish, due.id); err != nil {
			return fmt.Errorf("record webhook delivery: %w", err)
		}

		if claimed.attempts < noticeAttempts {
			return nil
		}

		if _, err := tx.Exec(ctx, hasten, claimed.webhook); err != nil {
			return fmt.Errorf("resume webhook deliveries: %w", err)
		}

		return note(ctx, tx, claimed, audit.Record{
			Action: "webhook.recovered", Details: map[string]any{"attempts": claimed.attempts},
		})
	})
}

// postpone schedules another attempt. The webhook as a whole waits too, so an endpoint that is down gets one request
// at a time instead of one for every message.
func (courier *Courier) postpone(ctx context.Context, claimed job, due parcel, failed delivery.Failure) error {
	const settle = `
		UPDATE webhooks SET attempts = attempts + 1, next_at = now() + make_interval(secs => $3),
			failing_since = coalesce(failing_since, now()), code = $4, status = nullif($5::int, 0), lease_id = NULL,
			leased_until = NULL
		WHERE id = $1 AND lease_id = $2
		RETURNING enabled AND failing_since < now() - make_interval(secs => $6)`

	const retry = `
		UPDATE webhook_deliveries SET attempts = attempts + 1, attempted_at = now(), code = $3,
			next_at = now() + make_interval(secs => $2), status = nullif($4::int, 0),
			state = CASE WHEN expires_at <= now() THEN 'failed' ELSE 'pending' END
		WHERE id = $1`

	const suspend = "UPDATE webhooks SET enabled = false, suspended_at = now() WHERE id = $1"

	attempts := claimed.attempts + 1

	return database.Transact(ctx, courier.pool, func(tx pgx.Tx) error {
		var exhausted bool

		err := tx.QueryRow(
			ctx, settle, claimed.webhook, claimed.lease, delivery.Backoff(attempts, probeCeiling).Seconds(), failed.Code,
			failed.Status, patience.Seconds(),
		).Scan(&exhausted)

		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("postpone webhook: %w", err)
		}

		delay := delivery.Backoff(due.attempts+1, retryCeiling)

		if _, err := tx.Exec(ctx, retry, due.id, delay.Seconds(), failed.Code, failed.Status); err != nil {
			return fmt.Errorf("postpone webhook delivery: %w", err)
		}

		details := map[string]any{"attempts": attempts}

		if failed.Status != 0 {
			details["status"] = failed.Status
		}

		record := audit.Record{Action: "webhook.failed", Outcome: audit.Failed, Code: failed.Code, Details: details}

		if exhausted {
			if _, err := tx.Exec(ctx, suspend, claimed.webhook); err != nil {
				return fmt.Errorf("disable webhook: %w", err)
			}

			record.Action = "webhook.disabled"
		} else if attempts != noticeAttempts {
			return nil
		}

		courier.logger.WarnContext(
			ctx, "A webhook does not accept messages.", "webhook", claimed.webhook, "code", failed.Code,
			"status", failed.Status, "disabled", exhausted,
		)

		return note(ctx, tx, claimed, record)
	})
}

func note(ctx context.Context, tx pgx.Tx, claimed job, record audit.Record) error {
	record.Workspace = claimed.workspace
	record.Kind = "webhook"
	record.Resource = claimed.webhook

	outline(record.Details, claimed.name, claimed.address)

	return audit.Write(access.Attach(ctx, access.System), tx, record)
}

// outline records only the host, because some receivers put a token in the path.
func outline(details map[string]any, name string, address string) {
	details["name"] = name

	if target, err := url.Parse(address); err == nil {
		details["host"] = target.Host
	}
}
