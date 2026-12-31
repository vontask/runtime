package keyring

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/ledger"
)

// Status describes one key.
type Status struct {
	ID string

	State string

	// Held reports whether this server holds the key.
	Held bool

	// Replicas counts the recent servers that hold the key.
	Replicas int

	ActivatedAt *time.Time

	RetiredAt *time.Time

	// Usage counts the stored items that need the key, by holding.
	Usage map[string]int64
}

// Report describes every key that a server holds or the database names.
type Report struct {
	Keys []Status

	// Replicas counts the servers seen in the last minute.
	Replicas int

	// Unassigned counts items that do not name their key.
	Unassigned map[string]int64
}

// Activate makes a key the one that writes and returns the ID of the one it replaces. Data is encrypted and signed
// again afterwards, in the background. Abandon is needed when nobody holds the previous key any more, and it is refused
// otherwise, because what only that key can read is lost.
func (ring *Ring) Activate(ctx context.Context, tx pgx.Tx, id string, abandon bool) (string, error) {
	const inspect = `
		SELECT coalesce((SELECT state FROM master_keys WHERE id = $1), ''),
			(SELECT count(*) FROM server_replicas WHERE seen_at > now() - interval '1 minute' AND NOT keys @> ARRAY[$1])`

	const leave = "UPDATE master_keys SET state = $2 WHERE id = $1"

	const enter = `
		INSERT INTO master_keys (id, public_key, state) VALUES ($1, $2, 'active')
		ON CONFLICT (id) DO UPDATE SET state = 'active', activated_at = now()`

	var state string
	var lacking int

	previous, err := ring.lock(ctx, tx, " FOR UPDATE")

	if err != nil {
		return "", err
	}

	if err := tx.QueryRow(ctx, inspect, id).Scan(&state, &lacking); err != nil {
		return "", fmt.Errorf("read master key: %w", err)
	}

	next, held := ring.Find(id)

	switch {
	case previous == id:
		return "", fault.Conflict("master_key_active", "This master key is already active.")
	case state == StateRetired || state == StateAbandoned:
		return "", fault.Conflict("master_key_retired", "A retired master key cannot be used again. Add a new one.")
	case !held:
		return "", fault.Missing("master key")
	case lacking > 0:
		return "", fault.Conflict(
			"master_key_missing", "Some running servers do not hold this master key yet. Add it to each of them.",
		).Detailed(map[string]any{"replicas": lacking})
	}

	old, held := ring.Find(previous)

	if !held && !abandon {
		return "", fault.Conflict(
			"master_key_lost", "No server can read what the previous master key protects. Add that key, or abandon it.",
		).Detailed(map[string]any{"keyId": previous})
	}

	if held && abandon {
		return "", fault.Conflict("master_key_held", "The previous master key is still held, so it is not abandoned.")
	}

	if held {
		err = ring.vouch(ctx, tx, old, next)
	} else {
		err = ring.forsake(ctx, tx)
	}

	if err != nil {
		return "", err
	}

	outcome := StateRetiring

	if !held {
		outcome = StateAbandoned
	}

	if _, err := tx.Exec(ctx, leave, previous, outcome); err != nil {
		return "", fmt.Errorf("replace master key: %w", err)
	}

	if _, err := tx.Exec(ctx, enter, id, next.Signer.Key().Bytes()); err != nil {
		return "", fmt.Errorf("activate master key: %w", err)
	}

	return previous, nil
}

// vouch lets either key verify what the other signed.
func (ring *Ring) vouch(ctx context.Context, tx pgx.Tx, old Key, next Key) error {
	const statement = `
		INSERT INTO master_key_statements (purpose, hash, at, key_id, signature) VALUES ($1, $2, $3, $4, $5)`

	now := time.Now()

	for _, signed := range []ledger.Checkpoint{
		next.Signer.Name(ledger.PurposeEndorse, old.Signer.Key(), now),
		old.Signer.Name(ledger.PurposeSucceed, next.Signer.Key(), now),
	} {
		_, err := tx.Exec(
			ctx, statement, signed.Purpose, signed.Hash[:], signed.At, signed.KeyID, signed.Signature,
		)

		if err != nil {
			return fmt.Errorf("store master key statement: %w", err)
		}
	}

	return nil
}

// forsake records the keys that signed something but that nobody holds, so the sealer may start again after them.
func (ring *Ring) forsake(ctx context.Context, tx pgx.Tx) error {
	const statement = `
		INSERT INTO master_keys (id, state)
		SELECT DISTINCT key_id, 'abandoned' FROM audit_chains WHERE key_id IS NOT NULL AND key_id <> ALL ($1::text[])
		ON CONFLICT DO NOTHING`

	if _, err := tx.Exec(ctx, statement, ring.identify()); err != nil {
		return fmt.Errorf("abandon master keys: %w", err)
	}

	return nil
}

// Inspect reports every key and what still needs it.
func (ring *Ring) Inspect(ctx context.Context, source database.Source) (Report, error) {
	const read = "SELECT id, state, activated_at, retired_at FROM master_keys ORDER BY activated_at DESC, id"

	const present = "SELECT keys FROM server_replicas WHERE seen_at > now() - interval '1 minute'"

	report := Report{Unassigned: map[string]int64{}}

	rows, err := source.Query(ctx, read)

	if err != nil {
		return report, fmt.Errorf("read master keys: %w", err)
	}

	report.Keys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (status Status, err error) {
		err = row.Scan(&status.ID, &status.State, &status.ActivatedAt, &status.RetiredAt)

		return status, err
	})

	if err != nil {
		return report, fmt.Errorf("read master keys: %w", err)
	}

	for _, id := range ring.identify() {
		listed := slices.ContainsFunc(report.Keys, func(status Status) bool {
			return status.ID == id
		})

		if !listed {
			report.Keys = append(report.Keys, Status{ID: id, State: StateAvailable})
		}
	}

	rows, err = source.Query(ctx, present)

	if err != nil {
		return report, fmt.Errorf("read servers: %w", err)
	}

	replicas, err := pgx.CollectRows(rows, pgx.RowTo[[]string])

	if err != nil {
		return report, fmt.Errorf("read servers: %w", err)
	}

	report.Replicas = len(replicas)

	for index := range report.Keys {
		status := &report.Keys[index]

		_, status.Held = ring.Find(status.ID)
		status.Usage = map[string]int64{}

		for _, held := range replicas {
			if slices.Contains(held, status.ID) {
				status.Replicas++
			}
		}
	}

	for _, holding := range ring.holdings {
		counts, err := holding.Count(ctx, source)

		if err != nil {
			return report, err
		}

		report.Unassigned[holding.Name] = counts[""]

		for index := range report.Keys {
			report.Keys[index].Usage[holding.Name] = counts[report.Keys[index].ID]
		}
	}

	return report, nil
}

// Run keeps this server's keys current, tells other servers which ones it holds, and finishes changes of key.
func (ring *Ring) Run(ctx context.Context) {
	var renewed time.Time

	ticker := time.NewTicker(refreshInterval)

	defer ticker.Stop()

	defer ring.withdraw(ctx)

	for {
		if err := ring.Refresh(ctx); err != nil && ctx.Err() == nil {
			ring.logger.ErrorContext(ctx, "Master keys could not be refreshed.", "error", err)
		}

		if time.Since(renewed) >= renewInterval {
			if err := ring.Renew(ctx); err != nil && ctx.Err() == nil {
				ring.logger.ErrorContext(ctx, "Stored data could not be moved to the active master key.", "error", err)
			}

			renewed = time.Now()
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// withdraw removes this server's entry, so that stopping one does not delay a change of key.
func (ring *Ring) withdraw(ctx context.Context) {
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)

	defer cancel()

	if _, err := ring.pool.Exec(limited, "DELETE FROM server_replicas WHERE id = $1", ring.replica); err != nil {
		ring.logger.WarnContext(limited, "This server's entry could not be removed.", "error", err)
	}
}

// Refresh loads the configured keys again and reports them. A failed load keeps the previous keys.
func (ring *Ring) Refresh(ctx context.Context) error {
	const statement = `
		WITH stale AS (DELETE FROM server_replicas WHERE seen_at < now() - interval '1 hour')
		INSERT INTO server_replicas (id, keys) VALUES ($1, $2)
		ON CONFLICT (id) DO UPDATE SET keys = excluded.keys, seen_at = now()`

	failure := ring.reload()

	if _, err := ring.pool.Exec(ctx, statement, ring.replica, ring.identify()); err != nil {
		return errors.Join(failure, fmt.Errorf("report master keys: %w", err))
	}

	return failure
}

// Renew moves stored data to the active key and retires the keys that nothing needs any more. It continues where an
// interrupted run stopped, because each item names its key.
func (ring *Ring) Renew(ctx context.Context) error {
	var active string

	// This also chooses the first key of a new installation.
	err := database.Transact(ctx, ring.pool, func(tx pgx.Tx) error {
		key, err := ring.Writer(ctx, tx)

		if err == nil {
			active = key.ID()
		}

		return err
	})

	if err != nil || ring.settled == active {
		return err
	}

	var failure error

	for _, holding := range ring.holdings {
		if err := holding.Renew(ctx); err != nil {
			failure = errors.Join(failure, fmt.Errorf("renew %s: %w", holding.Name, err))
		}
	}

	return errors.Join(failure, ring.retire(ctx, active))
}

// retire counts first without a lock, because the lock makes every writer wait.
func (ring *Ring) retire(ctx context.Context, active string) error {
	const statement = "UPDATE master_keys SET state = 'retired', retired_at = now() WHERE id = $1 AND state = 'retiring'"

	report, err := ring.Inspect(ctx, ring.pool)

	if err != nil {
		return err
	}

	unused, finished := report.assess(active)

	if finished {
		ring.settled = active
	}

	if len(unused) == 0 {
		return nil
	}

	return database.Transact(ctx, ring.pool, func(tx pgx.Tx) error {
		current, err := ring.lock(ctx, tx, " FOR UPDATE")

		if err != nil || current != active {
			return err
		}

		report, err := ring.Inspect(ctx, tx)

		if err != nil {
			return err
		}

		unused, _ := report.assess(active)

		for _, id := range unused {
			tag, err := tx.Exec(ctx, statement, id)

			if err != nil {
				return fmt.Errorf("retire master key: %w", err)
			}

			if tag.RowsAffected() == 0 {
				continue
			}

			if err := ring.retired(ctx, tx, id); err != nil {
				return err
			}

			ring.logger.InfoContext(ctx, "A master key is no longer needed.", "key", id)
		}

		return nil
	})
}

// assess returns the retiring keys that nothing needs, and whether everything readable uses the active key.
func (report Report) assess(active string) ([]string, bool) {
	var unused []string

	finished := true

	for _, count := range report.Unassigned {
		finished = finished && count == 0
	}

	// An item that does not name its key may need any of them.
	assigned := finished

	for _, status := range report.Keys {
		used := int64(0)

		for _, count := range status.Usage {
			used += count
		}

		if used > 0 && status.ID != active && status.State != StateAbandoned {
			finished = false
		}

		if used == 0 && assigned && status.State == StateRetiring {
			unused = append(unused, status.ID)
		}
	}

	return unused, finished && len(unused) == 0
}
