// Package keyring holds the installation's master keys. Servers can read with several of them. The database names the
// one that writes, so every replica changes at the same moment.
package keyring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/ledger"
)

const (
	refreshInterval = 10 * time.Second

	renewInterval = 30 * time.Second
)

const (
	// StateAvailable means that this server holds a key that has never written.
	StateAvailable = "available"

	StateActive = "active"

	// StateRetiring means that stored data still needs the key.
	StateRetiring = "retiring"

	StateRetired = "retired"

	// StateAbandoned means that an administrator gave up on a key that no server holds.
	StateAbandoned = "abandoned"
)

// Loader returns every master key that the operator configured. It is called again while the server runs.
type Loader func() ([][]byte, error)

// Key is one master key. Never log or store its secret.
type Key struct {
	Secret []byte

	Signer *ledger.Signer
}

// ID names the key without revealing it.
func (key Key) ID() string {
	return key.Signer.Key().ID
}

// Holding is a kind of stored data that a master key protects.
type Holding struct {
	Name string

	// Count returns how many items each key ID protects. An empty ID stands for items that do not name their key.
	Count func(ctx context.Context, source database.Source) (map[string]int64, error)

	// Renew protects every item that it can with the active key, in batches. It may run in several servers at once.
	Renew func(ctx context.Context) error
}

// Ring is the set of keys that one server holds.
type Ring struct {
	pool *pgxpool.Pool

	load Loader

	logger *slog.Logger

	replica uuid.UUID

	holdings []Holding

	retired func(ctx context.Context, tx pgx.Tx, id string) error

	mutex sync.RWMutex

	keys []Key

	// settled is the active key for which nothing was left to renew.
	settled string
}

// New reads the configured keys. It does not touch the database.
func New(pool *pgxpool.Pool, load Loader, logger *slog.Logger) (*Ring, error) {
	replica, err := uuid.NewV7()

	if err != nil {
		return nil, fmt.Errorf("create replica ID: %w", err)
	}

	ring := &Ring{
		pool: pool, load: load, logger: logger, replica: replica,
		retired: func(context.Context, pgx.Tx, string) error { return nil },
	}

	return ring, ring.reload()
}

// Adopt names everything that the keys protect and what to do when a key retires. Call it before Run.
func (ring *Ring) Adopt(retired func(ctx context.Context, tx pgx.Tx, id string) error, holdings ...Holding) {
	ring.retired = retired
	ring.holdings = holdings
}

func (ring *Ring) reload() error {
	secrets, err := ring.load()

	if err != nil {
		return fmt.Errorf("load master keys: %w", err)
	}

	if len(secrets) == 0 {
		return errors.New("no master key is configured")
	}

	keys := make([]Key, 0, len(secrets))

	for _, secret := range secrets {
		signer, err := ledger.NewSigner(secret)

		if err != nil {
			return err
		}

		keys = append(keys, Key{Secret: bytes.Clone(secret), Signer: signer})
	}

	ring.mutex.Lock()

	defer ring.mutex.Unlock()

	ring.keys = keys

	return nil
}

// Keys returns the keys this server holds, in the operator's order.
func (ring *Ring) Keys() []Key {
	ring.mutex.RLock()

	defer ring.mutex.RUnlock()

	return ring.keys
}

// Find returns a held key.
func (ring *Ring) Find(id string) (Key, bool) {
	keys := ring.Keys()

	index := slices.IndexFunc(keys, func(key Key) bool {
		return key.ID() == id
	})

	if index < 0 {
		return Key{}, false
	}

	return keys[index], true
}

func (ring *Ring) identify() []string {
	var ids []string

	for _, key := range ring.Keys() {
		ids = append(ids, key.ID())
	}

	return ids
}

// Writer returns the active key and keeps it active until the transaction ends. It fails when this server does not hold
// the key, because anything it wrote would then be unreadable or unverifiable.
func (ring *Ring) Writer(ctx context.Context, tx pgx.Tx) (Key, error) {
	id, err := ring.lock(ctx, tx, " FOR SHARE")

	if err != nil {
		return Key{}, err
	}

	if key, held := ring.Find(id); held {
		return key, nil
	}

	return Key{}, ring.lack(id)
}

func (ring *Ring) lack(id string) error {
	return fault.Unavailable(
		"master_key_unavailable", "This server does not hold the active master key.",
		fmt.Errorf("the active master key is %q and this server holds %q", id, ring.identify()),
	)
}

// lock returns the active key ID, or an empty one when none can be chosen. The first call for a database chooses it.
func (ring *Ring) lock(ctx context.Context, tx pgx.Tx, clause string) (string, error) {
	const statement = "SELECT id FROM master_keys WHERE state = 'active'"

	// A change of key that commits while this waits leaves no row to lock, so the second attempt finds the new one.
	for range 3 {
		var id string

		err := tx.QueryRow(ctx, statement+clause).Scan(&id)

		if err == nil {
			return id, nil
		}

		if !errors.Is(err, pgx.ErrNoRows) {
			return "", fmt.Errorf("lock master key: %w", err)
		}

		if err := ring.settle(ctx, tx); err != nil {
			return "", err
		}
	}

	return "", nil
}

// settle chooses the first active key of a database. An installation that already signed records keeps its key. If this
// server does not hold that key, nothing is chosen.
func (ring *Ring) settle(ctx context.Context, tx pgx.Tx) error {
	const read = `
		SELECT EXISTS (SELECT 1 FROM master_keys),
			coalesce((SELECT array_agg(DISTINCT key_id) FROM audit_chains WHERE key_id IS NOT NULL), '{}')`

	const store = `
		INSERT INTO master_keys (id, public_key, state) VALUES ($1, $2, 'active') ON CONFLICT DO NOTHING`

	var known bool
	var signed []string

	if err := tx.QueryRow(ctx, read).Scan(&known, &signed); err != nil {
		return fmt.Errorf("read master keys: %w", err)
	}

	if known {
		return nil
	}

	for _, key := range ring.Keys() {
		if len(signed) > 0 && !slices.Contains(signed, key.ID()) {
			continue
		}

		if _, err := tx.Exec(ctx, store, key.ID(), key.Signer.Key().Bytes()); err != nil {
			return fmt.Errorf("store master key: %w", err)
		}

		return nil
	}

	return nil
}

// Trust separates the keys whose signatures count now from those that count only for older statements.
type Trust struct {
	// Current holds the keys that may have signed the newest state.
	Current ledger.Keys

	// Past also holds every key that a current one vouches for.
	Past ledger.Keys

	// Abandoned lists the IDs of the keys that an administrator gave up.
	Abandoned []string
}

// Trust returns the keys that verify stored signatures. It accepts no key that this server does not hold, unless a held
// one vouches for it, because the database alone cannot be believed. It fails when this server lacks the active key.
func (ring *Ring) Trust(ctx context.Context, source database.Source) (Trust, error) {
	const statement = `
		SELECT coalesce(array_agg(id) FILTER (WHERE state = 'retired'), '{}'),
			coalesce(array_agg(id) FILTER (WHERE state = 'abandoned'), '{}'),
			coalesce(max(id) FILTER (WHERE state = 'active'), '')
		FROM master_keys`

	var trust Trust
	var retired []string
	var active string

	if err := source.QueryRow(ctx, statement).Scan(&retired, &trust.Abandoned, &active); err != nil {
		return trust, fmt.Errorf("read master keys: %w", err)
	}

	// Without the active key every signature would look forged.
	if _, held := ring.Find(active); active != "" && !held {
		return trust, ring.lack(active)
	}

	for _, key := range ring.Keys() {
		if !slices.Contains(retired, key.ID()) && !slices.Contains(trust.Abandoned, key.ID()) {
			trust.Current = append(trust.Current, key.Signer.Key())
		}
	}

	statements, err := ReadStatements(ctx, source)

	if err != nil {
		return trust, err
	}

	trust.Past = trust.Current.Extend(statements, ledger.PurposeEndorse)

	return trust, nil
}

// Active returns the public half of the key that signs now. Before the first use it is the operator's first key.
func (ring *Ring) Active(ctx context.Context, source database.Source) (ledger.Key, error) {
	const statement = "SELECT id FROM master_keys WHERE state = 'active'"

	var id string

	err := source.QueryRow(ctx, statement).Scan(&id)

	if errors.Is(err, pgx.ErrNoRows) {
		return ring.Keys()[0].Signer.Key(), nil
	}

	if err != nil {
		return ledger.Key{}, fmt.Errorf("read active master key: %w", err)
	}

	key, held := ring.Find(id)

	if !held {
		return ledger.Key{}, ring.lack(id)
	}

	return key.Signer.Key(), nil
}

// ReadStatements returns every statement by which one key vouches for another, oldest first.
func ReadStatements(ctx context.Context, source database.Source) ([]ledger.Checkpoint, error) {
	const statement = "SELECT purpose, hash, at, key_id, signature FROM master_key_statements ORDER BY id"

	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("read master key statements: %w", err)
	}

	statements, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ledger.Checkpoint, error) {
		var hash []byte

		stored := ledger.Checkpoint{Chain: ledger.Installation}
		err := row.Scan(&stored.Purpose, &hash, &stored.At, &stored.KeyID, &stored.Signature)

		copy(stored.Hash[:], hash)

		return stored, err
	})

	if err != nil {
		return nil, fmt.Errorf("read master key statements: %w", err)
	}

	return statements, nil
}
