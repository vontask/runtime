// Package delivery sends sealed audit records to systems outside Runtime. Each destination has a stored position that
// moves only after a batch was accepted, so a failure delays records but never loses them and never holds back the
// actions that write them.
package delivery

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/secrets"
)

const (
	pumpInterval = 2 * time.Second

	announceInterval = time.Minute

	leaseTime = 2 * time.Minute

	batchRecords = 500

	batchBytes = 1 << 20

	// workers bounds how many slow endpoints can hold back the others.
	workers = 4

	retryCeiling = 5 * time.Minute

	// noticeAttempts is how many failures in a row are recorded, so one lost connection is not.
	noticeAttempts = 3
)

const (
	kindHTTPS = "https"

	kindStream = "stream"
)

// Credentials is the shelf of the credentials that destinations are sent.
var Credentials = secrets.Shelf{
	Name:     "credentials",
	Table:    "audit_destinations",
	Kind:     "audit-destination:",
	Identity: "coalesce(workspace_id, '00000000-0000-0000-0000-000000000000'), id, credential_version",
	Present:  "ciphertext IS NOT NULL",
}

// Options configures delivery for one server.
type Options struct {
	// Networks lists private or reserved networks that endpoints may be in.
	Networks []netip.Prefix

	// Stream is a file path or StreamOutput. An empty one writes no stream.
	Stream string

	// Roots verifies endpoints instead of the system's certificates when it is set.
	Roots *x509.CertPool
}

// Pump delivers records. Every server replica runs one, and leases divide the work.
type Pump struct {
	pool *pgxpool.Pool

	vault *secrets.Vault

	logger *slog.Logger

	client *http.Client

	stream string
}

func NewPump(pool *pgxpool.Pool, vault *secrets.Vault, options Options, logger *slog.Logger) *Pump {
	return &Pump{
		pool:   pool,
		vault:  vault,
		logger: logger,
		client: newClient(options.Networks, options.Roots),
		stream: options.Stream,
	}
}

// Run delivers until the context ends.
func (pump *Pump) Run(ctx context.Context) {
	var tasks sync.WaitGroup

	for range workers {
		tasks.Go(func() {
			pump.repeat(ctx, pumpInterval, func() error {
				return pump.Drain(ctx, kindHTTPS)
			})
		})
	}

	if pump.stream != "" {
		tasks.Go(func() {
			pump.repeat(ctx, announceInterval, func() error {
				return pump.Announce(ctx)
			})
		})

		// A full pipe blocks standard output, so the stream has its own worker.
		tasks.Go(func() {
			pump.repeat(ctx, pumpInterval, func() error {
				return pump.Drain(ctx, kindStream)
			})
		})
	}

	tasks.Wait()
}

func (pump *Pump) repeat(ctx context.Context, interval time.Duration, work func() error) {
	ticker := time.NewTicker(interval)

	defer ticker.Stop()

	for {
		if err := work(); err != nil && ctx.Err() == nil {
			pump.logger.ErrorContext(ctx, "Audit records could not be delivered.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Announce registers the operator's stream and shows that a server still writes it.
func (pump *Pump) Announce(ctx context.Context) error {
	const statement = `
		INSERT INTO audit_destinations (id, kind, name, seen_at) VALUES ($1, 'stream', 'Operator stream', now())
		ON CONFLICT (kind) WHERE kind = 'stream' DO UPDATE SET seen_at = now()`

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create destination ID: %w", err)
	}

	if _, err := pump.pool.Exec(ctx, statement, id); err != nil {
		return fmt.Errorf("register audit stream: %w", err)
	}

	return nil
}

// job is one leased position.
type job struct {
	lease uuid.UUID

	destination uuid.UUID

	workspace uuid.UUID

	chain uuid.UUID

	name string

	address string

	version int

	sealed secrets.Envelope

	sequence int64

	attempts int
}

// Drain delivers every due batch of one kind of destination, which is https or stream.
func (pump *Pump) Drain(ctx context.Context, kind string) error {
	const follow = `
		INSERT INTO audit_positions (destination_id, chain)
		SELECT d.id, c.id FROM audit_destinations d CROSS JOIN audit_chains c
		WHERE d.kind = 'stream' AND NOT EXISTS (
			SELECT 1 FROM audit_positions p WHERE p.destination_id = d.id AND p.chain = c.id
		) ON CONFLICT DO NOTHING`

	if kind == kindStream {
		if _, err := pump.pool.Exec(ctx, follow); err != nil {
			return fmt.Errorf("follow audit chains: %w", err)
		}
	}

	for ctx.Err() == nil {
		claimed, err := pump.claim(ctx, kind)

		if err != nil || claimed == nil {
			return err
		}

		if err := pump.deliver(ctx, kind, *claimed); err != nil {
			return err
		}
	}

	return nil
}

func (pump *Pump) claim(ctx context.Context, kind string) (*job, error) {
	const statement = `
		WITH due AS (
			SELECT p.destination_id, p.chain FROM audit_positions p
			JOIN audit_destinations d ON d.id = p.destination_id
			JOIN audit_chains c ON c.id = p.chain
			WHERE d.kind = $2 AND d.enabled AND p.next_at <= now() AND c.sequence > p.sequence
				AND (p.leased_until IS NULL OR p.leased_until < now())
			ORDER BY p.next_at LIMIT 1 FOR UPDATE OF p SKIP LOCKED
		)
		UPDATE audit_positions p SET lease_id = $1, leased_until = now() + make_interval(secs => $3)
		FROM due JOIN audit_destinations d ON d.id = due.destination_id
		WHERE p.destination_id = due.destination_id AND p.chain = due.chain
		RETURNING p.lease_id, d.id, coalesce(d.workspace_id, '00000000-0000-0000-0000-000000000000'), p.chain, d.name,
			coalesce(d.url, ''), d.credential_version, d.ciphertext, d.nonce, d.wrapped_key, d.key_nonce,
			coalesce(d.key_id, ''), p.sequence, p.attempts`

	var claimed job

	err := pump.pool.QueryRow(ctx, statement, uuid.New(), kind, leaseTime.Seconds()).Scan(
		&claimed.lease,
		&claimed.destination,
		&claimed.workspace,
		&claimed.chain,
		&claimed.name,
		&claimed.address,
		&claimed.version,
		&claimed.sealed.Ciphertext,
		&claimed.sealed.Nonce,
		&claimed.sealed.Wrapped,
		&claimed.sealed.Binding,
		&claimed.sealed.KeyID,
		&claimed.sequence,
		&claimed.attempts,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim audit delivery: %w", err)
	}

	return &claimed, nil
}

func (pump *Pump) deliver(ctx context.Context, kind string, claimed job) error {
	batch, err := audit.Feed(ctx, pump.pool, claimed.chain, claimed.sequence, batchRecords, batchBytes)

	if err != nil {
		return err
	}

	var failed *failure

	switch {
	case len(batch.Content) == 0:
	case kind == kindStream:
		failed = pump.write(ctx, batch.Content)
	default:
		failed = pump.send(ctx, claimed, batch.Content)
	}

	// A server that is stopping leaves the batch to the next one, which waits for the lease to end.
	if ctx.Err() != nil {
		return nil //nolint:nilerr // Stopping is not a failure.
	}

	if failed != nil {
		return pump.postpone(ctx, claimed, *failed)
	}

	return pump.advance(ctx, claimed, batch.Through)
}

func (pump *Pump) write(ctx context.Context, content []byte) *failure {
	err := appendStream(pump.stream, content)

	if err == nil {
		return nil
	}

	pump.logger.ErrorContext(ctx, "The audit stream could not be written.", "error", err)

	return &failure{code: codeWrite}
}

func (pump *Pump) send(ctx context.Context, claimed job, content []byte) *failure {
	var credential string

	if len(claimed.sealed.Ciphertext) > 0 {
		value, err := pump.vault.Unseal(
			ctx, Credentials, claimed.workspace, claimed.destination, claimed.version, claimed.sealed,
		)

		if err != nil {
			return &failure{code: codeCredential}
		}

		credential = value
	}

	return post(ctx, pump.client, claimed.address, credential, content)
}

func (pump *Pump) advance(ctx context.Context, claimed job, through int64) error {
	const statement = `
		UPDATE audit_positions SET sequence = $4, delivered_at = now(), attempts = 0, next_at = now(),
			failing_since = NULL, code = NULL, status = NULL, lease_id = NULL, leased_until = NULL
		WHERE destination_id = $1 AND chain = $2 AND lease_id = $3`

	return database.Transact(ctx, pump.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, statement, claimed.destination, claimed.chain, claimed.lease, through)

		if err != nil {
			return fmt.Errorf("record audit delivery: %w", err)
		}

		// Another server took over after the lease ended. It delivers the batch again.
		if tag.RowsAffected() == 0 || claimed.attempts < noticeAttempts {
			return nil
		}

		pump.logger.InfoContext(
			ctx, "Audit delivery works again.", "destination", claimed.destination, "attempts", claimed.attempts,
		)

		return note(ctx, tx, claimed, audit.Record{
			Action: "destination.recovered", Details: map[string]any{"attempts": claimed.attempts},
		})
	})
}

func (pump *Pump) postpone(ctx context.Context, claimed job, failed failure) error {
	const statement = `
		UPDATE audit_positions SET attempts = attempts + 1, next_at = now() + make_interval(secs => $4),
			failing_since = coalesce(failing_since, now()), code = $5, status = nullif($6::int, 0), lease_id = NULL,
			leased_until = NULL
		WHERE destination_id = $1 AND chain = $2 AND lease_id = $3`

	attempts := claimed.attempts + 1

	return database.Transact(ctx, pump.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(
			ctx, statement, claimed.destination, claimed.chain, claimed.lease, backoff(attempts).Seconds(), failed.code,
			failed.status,
		)

		if err != nil {
			return fmt.Errorf("postpone audit delivery: %w", err)
		}

		if tag.RowsAffected() == 0 || attempts != noticeAttempts {
			return nil
		}

		pump.logger.ErrorContext(
			ctx, "Audit records wait because their destination does not accept them.",
			"destination", claimed.destination, "code", failed.code, "status", failed.status,
		)

		details := map[string]any{"after": claimed.sequence}

		if failed.status != 0 {
			details["status"] = failed.status
		}

		return note(ctx, tx, claimed, audit.Record{
			Action: "destination.failed", Outcome: audit.Failed, Code: failed.code, Details: details,
		})
	})
}

// backoff doubles from one second and spreads retries over the second half of each step.
func backoff(attempts int) time.Duration {
	step := min(time.Duration(math.Exp2(float64(min(attempts-1, 16))))*time.Second, retryCeiling)

	return step/2 + rand.N(step/2)
}

func note(ctx context.Context, tx pgx.Tx, claimed job, record audit.Record) error {
	record.Workspace = claimed.workspace
	record.Kind = "destination"
	record.Resource = claimed.destination
	record.Details["name"] = claimed.name

	return audit.Write(access.Attach(ctx, access.System), tx, record)
}

// Guard returns the last sequence of a chain that every enabled destination has. The operator's stream counts until no
// server has written it for a day.
func Guard(ctx context.Context, source database.Source, chain uuid.UUID) (int64, error) {
	const statement = `
		SELECT coalesce(min(coalesce(p.sequence, 0)), $2)
		FROM audit_destinations d LEFT JOIN audit_positions p ON p.destination_id = d.id AND p.chain = $1
		WHERE d.enabled AND (
			(d.kind = 'https' AND p.chain IS NOT NULL)
			OR (d.kind = 'stream' AND d.seen_at > now() - interval '1 day')
		)`

	var through int64

	if err := source.QueryRow(ctx, statement, chain, int64(math.MaxInt64)).Scan(&through); err != nil {
		return 0, fmt.Errorf("read audit deliveries: %w", err)
	}

	return through, nil
}
