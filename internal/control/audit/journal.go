package audit

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
)

const (
	// repeatWindow is how long identical refusals are counted before their total is recorded.
	repeatWindow = 5 * time.Minute

	settleInterval = time.Minute

	settleBatch = 500

	// variantLimit bounds the distinct refusals one source can record in a window. Later ones share one record.
	variantLimit = 50

	refusalTimeout = 3 * time.Second

	// lossWindow is how long a lost refusal keeps the audit health signal raised.
	lossWindow = time.Hour
)

// Journal records attempts that did not succeed. It uses its own transactions because theirs were rolled back.
type Journal struct {
	pool *pgxpool.Pool

	logger *slog.Logger

	lost atomic.Int64

	// lostAt is the Unix time of the latest loss.
	lostAt atomic.Int64
}

func NewJournal(pool *pgxpool.Pool, logger *slog.Logger) *Journal {
	return &Journal{pool: pool, logger: logger}
}

// Refuse records a denied or failed attempt by the current principal. The first is recorded immediately. Identical ones
// that follow within the window are counted and recorded together when it ends. Refuse returns nothing because the
// attempt stays refused either way. A record that cannot be written is logged and counted.
func (journal *Journal) Refuse(ctx context.Context, record Record) {
	// The caller may disconnect to avoid being recorded.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), refusalTimeout)

	defer cancel()

	if record.Outcome != Failed {
		record.Outcome = Denied
	}

	err := database.Transact(limited, journal.pool, func(tx pgx.Tx) error {
		return refuse(limited, tx, record)
	})

	if err == nil {
		return
	}

	journal.lostAt.Store(time.Now().Unix())

	journal.logger.ErrorContext(
		limited, "A refused attempt could not be recorded.",
		"action", record.Action, "code", record.Code, "lost", journal.lost.Add(1), "error", err,
	)
}

// Lost returns how many refusals this process could not record.
func (journal *Journal) Lost() int64 {
	return journal.lost.Load()
}

func (journal *Journal) losing() bool {
	return time.Since(time.Unix(journal.lostAt.Load(), 0)) < lossWindow
}

// Run records the totals of finished windows until the context ends.
func (journal *Journal) Run(ctx context.Context) {
	ticker := time.NewTicker(settleInterval)

	defer ticker.Stop()

	for {
		if err := Settle(ctx, journal.pool, repeatWindow); err != nil && ctx.Err() == nil {
			journal.logger.WarnContext(ctx, "Repeated refusals could not be recorded.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func refuse(ctx context.Context, tx pgx.Tx, record Record) error {
	const serial = "SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))"

	const repeat = "UPDATE audit_repeats SET occurrences = occurrences + 1, last_at = now() WHERE key = $1"

	const crowd = "SELECT count(*) >= $2 FROM audit_repeats WHERE source = $1"

	const open = "INSERT INTO audit_repeats (key, source, audit_id) VALUES ($1, $2, $3)"

	record, err := place(ctx, tx, record)

	if err != nil {
		return err
	}

	principal := access.Current(ctx)
	source := summarise(principal.Kind, principal.ID, record.Source)

	var crowded bool

	// Attempts from one source run one at a time so parallel ones cannot open the same window twice.
	if _, err := tx.Exec(ctx, serial, source); err != nil {
		return fmt.Errorf("lock refusals: %w", err)
	}

	if err := tx.QueryRow(ctx, crowd, source, variantLimit).Scan(&crowded); err != nil {
		return fmt.Errorf("count refusals: %w", err)
	}

	key := identify(source, record)
	tag, err := tx.Exec(ctx, repeat, key)

	if err != nil {
		return fmt.Errorf("count refusal: %w", err)
	}

	if tag.RowsAffected() == 0 && crowded {
		record = Record{Action: "refusals.combined", Kind: "refusal", Outcome: Denied, Source: record.Source}
		key = identify(source, record)
		tag, err = tx.Exec(ctx, repeat, key)

		if err != nil {
			return fmt.Errorf("count refusal: %w", err)
		}
	}

	if tag.RowsAffected() > 0 {
		return nil
	}

	id, err := insert(ctx, tx, record)

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, open, key, source, id); err != nil {
		return fmt.Errorf("open refusal window: %w", err)
	}

	return nil
}

// place drops references the caller made up. A record must sit at a real scope, or nobody could read it.
func place(ctx context.Context, tx pgx.Tx, record Record) (Record, error) {
	const statement = `
		SELECT s.id, e.id FROM workspaces w
		LEFT JOIN scopes s ON s.workspace_id = w.id AND s.id = $2
		LEFT JOIN environments e ON e.workspace_id = w.id AND e.id = $3
		WHERE w.id = $1`

	var scope *uuid.UUID

	err := tx.QueryRow(ctx, statement, record.Workspace, record.Scope, record.Environment).
		Scan(&scope, &record.Environment)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Record{}, fmt.Errorf("place refusal: %w", err)
	}

	if err != nil {
		record.Workspace = uuid.Nil
		record.Environment = nil
	}

	record.Scope = uuid.Nil

	if scope != nil {
		record.Scope = *scope
	}

	return record, nil
}

func identify(source []byte, record Record) []byte {
	return summarise(
		source, record.Workspace, record.Action, record.Outcome, record.Code, record.Resource, record.Scope,
		record.Environment, record.Reporter, record.Operation, record.Release,
	)
}

func summarise(parts ...any) []byte {
	// Every part is a string, UUID, or byte slice, so encoding cannot fail.
	content, _ := json.Marshal(parts)
	sum := sha256.Sum256(content)

	return sum[:]
}

// Settle records the repeats counted in windows older than the given age and closes those windows.
func Settle(ctx context.Context, pool *pgxpool.Pool, age time.Duration) error {
	const take = `
		DELETE FROM audit_repeats WHERE key IN (
			SELECT key FROM audit_repeats WHERE window_start <= now() - make_interval(secs => $1)
			ORDER BY window_start LIMIT $2 FOR UPDATE SKIP LOCKED
		) RETURNING audit_id, occurrences, last_at`

	const total = `
		INSERT INTO audits (id, at, occurrences, repeats_id, workspace_id, actor_kind, actor_id, actor_name, owner_id,
			owner_name, reporter_id, action, outcome, code, resource_kind, resource_id, scope_id, lineage,
			environment_id, revision, release_id, operation_id, policies, request_id, details)
		SELECT $2, $3, $4, id, workspace_id, actor_kind, actor_id, actor_name, owner_id,
			owner_name, reporter_id, action, outcome, code, resource_kind, resource_id, scope_id, lineage,
			environment_id, revision, release_id, operation_id, policies, NULL, details
		FROM audits WHERE id = $1`

	type window struct {
		id uuid.UUID

		count int

		last time.Time
	}

	return database.Transact(ctx, pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, take, age.Seconds(), settleBatch)

		if err != nil {
			return fmt.Errorf("close refusal windows: %w", err)
		}

		windows, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (closed window, err error) {
			err = row.Scan(&closed.id, &closed.count, &closed.last)

			return closed, err
		})

		if err != nil {
			return fmt.Errorf("close refusal windows: %w", err)
		}

		batch := &pgx.Batch{}

		for _, closed := range windows {
			if closed.count == 0 {
				continue
			}

			id, err := uuid.NewV7()

			if err != nil {
				return fmt.Errorf("create audit ID: %w", err)
			}

			batch.Queue(total, closed.id, id, closed.last, closed.count)
		}

		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return fmt.Errorf("record repeated refusals: %w", err)
		}

		return nil
	})
}
