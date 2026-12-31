package secrets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/keyring"
)

const renewBatch = 200

// Shelf is a table that stores envelopes. It must have the columns id, wrapped_key, key_nonce, and key_id. Its other
// fields are constants of this program and never come from a caller.
type Shelf struct {
	Name string

	Table string

	// Kind separates its values from those of other tables.
	Kind string

	// Identity selects the workspace, owner, and version that the values are bound to.
	Identity string

	// Present selects the rows that hold a value.
	Present string
}

// Versions is the shelf of workspace secrets.
var Versions = Shelf{
	Name: "secretVersions", Table: "secret_versions", Identity: "workspace_id, secret_id, version", Present: "true",
}

// Seal encrypts a value that is not a workspace secret. It is readable only with the same shelf and identity.
func (vault *Vault) Seal(
	ctx context.Context,
	tx pgx.Tx,
	shelf Shelf,
	workspace uuid.UUID,
	owner uuid.UUID,
	version int,
	value string,
) (Envelope, error) {
	return vault.seal(ctx, tx, identity{shelf.Kind, workspace, owner, version}, value)
}

// Unseal decrypts what Seal returned.
func (vault *Vault) Unseal(
	ctx context.Context,
	shelf Shelf,
	workspace uuid.UUID,
	owner uuid.UUID,
	version int,
	sealed Envelope,
) (string, error) {
	return vault.open(ctx, identity{shelf.Kind, workspace, owner, version}, sealed)
}

func (vault *Vault) seal(ctx context.Context, tx pgx.Tx, identity identity, value string) (Envelope, error) {
	key, err := vault.ring.Writer(ctx, tx)

	if err != nil {
		return Envelope{}, err
	}

	master, err := NewLocal(key.Secret)

	if err != nil {
		return Envelope{}, err
	}

	sealed, err := sealValue(ctx, master, identity, value)

	sealed.KeyID = key.ID()

	return sealed, err
}

func (vault *Vault) open(ctx context.Context, identity identity, sealed Envelope) (string, error) {
	failure := errSealed

	for _, key := range vault.candidates(sealed.KeyID) {
		master, err := NewLocal(key.Secret)

		if err != nil {
			return "", err
		}

		value, err := openValue(ctx, master, identity, sealed)

		if err == nil {
			return value, nil
		}

		failure = err
	}

	return "", failure
}

// candidates returns the named key, or every key for a value that names none.
func (vault *Vault) candidates(id string) []keyring.Key {
	if id == "" {
		return vault.ring.Keys()
	}

	key, held := vault.ring.Find(id)

	if !held {
		return nil
	}

	return []keyring.Key{key}
}

// Holding lets the key ring move the shelf to a new master key.
func (vault *Vault) Holding(pool *pgxpool.Pool, shelf Shelf, logger *slog.Logger) keyring.Holding {
	return keyring.Holding{
		Name: shelf.Name,
		Count: func(ctx context.Context, source database.Source) (map[string]int64, error) {
			return countKeys(ctx, source, shelf)
		},
		Renew: func(ctx context.Context) error {
			return vault.renew(ctx, pool, shelf, logger)
		},
	}
}

func countKeys(ctx context.Context, source database.Source, shelf Shelf) (map[string]int64, error) {
	statement := "SELECT coalesce(key_id, ''), count(*) FROM " + shelf.Table + " WHERE " + shelf.Present + " GROUP BY 1"

	counts := map[string]int64{}
	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("count values by master key: %w", err)
	}

	var id string
	var count int64

	_, err = pgx.ForEachRow(rows, []any{&id, &count}, func() error {
		counts[id] = count

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("count values by master key: %w", err)
	}

	return counts, nil
}

// renew wraps the data key of every value with the active master key. The value itself stays as it is, so a batch is
// cheap. Every batch commits on its own and each value names its key, so an interrupted run loses nothing.
func (vault *Vault) renew(ctx context.Context, pool *pgxpool.Pool, shelf Shelf, logger *slog.Logger) error {
	var after uuid.UUID
	var unreadable int

	for {
		var last uuid.UUID

		err := database.Transact(ctx, pool, func(tx pgx.Tx) (err error) {
			var failed int

			last, failed, err = vault.rewrap(ctx, tx, shelf, after)
			unreadable += failed

			return err
		})

		if err != nil {
			return err
		}

		if last == uuid.Nil {
			break
		}

		after = last
	}

	if unreadable > 0 {
		logger.ErrorContext(
			ctx, "Some stored values cannot be decrypted with any master key.", "kind", shelf.Name, "count", unreadable,
		)
	}

	return nil
}

// rewrap handles one batch after an ID. It returns the last ID, or none at the end, and how many values stay unreadable.
func (vault *Vault) rewrap(ctx context.Context, tx pgx.Tx, shelf Shelf, after uuid.UUID) (uuid.UUID, int, error) {
	read := "SELECT id, " + shelf.Identity + ", wrapped_key, key_nonce, coalesce(key_id, '') FROM " + shelf.Table +
		" WHERE key_id IS DISTINCT FROM $1 AND id > $2 AND " + shelf.Present +
		" ORDER BY id LIMIT $3 FOR NO KEY UPDATE SKIP LOCKED"

	store := "UPDATE " + shelf.Table + " AS stored SET wrapped_key = v.wrapped, key_nonce = v.nonce, key_id = $1 " +
		"FROM unnest($2::uuid[], $3::bytea[], $4::bytea[]) AS v (id, wrapped, nonce) WHERE stored.id = v.id"

	type item struct {
		id uuid.UUID

		identity identity

		sealed Envelope
	}

	active, err := vault.ring.Writer(ctx, tx)

	if err != nil {
		return uuid.Nil, 0, err
	}

	rows, err := tx.Query(ctx, read, active.ID(), after, renewBatch)

	if err != nil {
		return uuid.Nil, 0, fmt.Errorf("read values to renew: %w", err)
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item, error) {
		found := item{identity: identity{kind: shelf.Kind}}

		err := row.Scan(
			&found.id,
			&found.identity.workspace,
			&found.identity.secret,
			&found.identity.version,
			&found.sealed.Wrapped,
			&found.sealed.Binding,
			&found.sealed.KeyID,
		)

		return found, err
	})

	if err != nil || len(items) == 0 {
		return uuid.Nil, 0, err
	}

	master, err := NewLocal(active.Secret)

	if err != nil {
		return uuid.Nil, 0, err
	}

	var ids []uuid.UUID
	var wrapped, nonces [][]byte

	for _, found := range items {
		associated := found.identity.associate("key")
		key, err := vault.unwrap(ctx, found.sealed, associated)

		if errors.Is(err, errSealed) {
			continue
		}

		if err != nil {
			return uuid.Nil, 0, err
		}

		next, nonce, err := master.Wrap(ctx, key, associated)

		if err != nil {
			return uuid.Nil, 0, fmt.Errorf("wrap data key: %w", err)
		}

		ids = append(ids, found.id)
		wrapped = append(wrapped, next)
		nonces = append(nonces, nonce)
	}

	if _, err := tx.Exec(ctx, store, active.ID(), ids, wrapped, nonces); err != nil {
		return uuid.Nil, 0, fmt.Errorf("store renewed values: %w", err)
	}

	return items[len(items)-1].id, len(items) - len(ids), nil
}

func (vault *Vault) unwrap(ctx context.Context, sealed Envelope, associated []byte) ([]byte, error) {
	for _, key := range vault.candidates(sealed.KeyID) {
		master, err := NewLocal(key.Secret)

		if err != nil {
			return nil, err
		}

		if content, err := master.Unwrap(ctx, sealed.Wrapped, sealed.Binding, associated); err == nil {
			return content, nil
		}
	}

	return nil, errSealed
}
