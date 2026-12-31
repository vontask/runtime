package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
)

const (
	sealInterval = 2 * time.Second

	pruneInterval = time.Hour

	checkInterval = 10 * time.Minute

	retryDelay = 30 * time.Second

	sealBatch = 500

	// A checkpoint is stored after this many records or this much time, whichever comes first.
	checkpointRecords = 1000

	checkpointAge = 5 * time.Minute

	verifySlots = 2
)

// Sealer chains committed records, verifies the chains, and prunes them. Every server replica runs one. They divide the
// work by locking chains, and writers never wait for them.
type Sealer struct {
	pool *pgxpool.Pool

	logger *slog.Logger

	ring *keyring.Ring

	mutex sync.Mutex

	// floors holds the newest link this process has seen in each chain. A lower or different one later means that records
	// were removed, which a chain cut back to an older signed state does not show by itself.
	floors map[uuid.UUID]ledger.Link

	// guard returns the last sequence of a chain that may be pruned.
	guard func(ctx context.Context, source database.Source, chain uuid.UUID) (int64, error)

	failures atomic.Int64

	// slots bounds the verifications that callers can run at once.
	slots chan struct{}
}

// NewSealer signs with the active key of the ring.
func NewSealer(pool *pgxpool.Pool, ring *keyring.Ring, logger *slog.Logger) *Sealer {
	return &Sealer{
		pool:   pool,
		logger: logger,
		ring:   ring,
		floors: map[uuid.UUID]ledger.Link{},
		guard: func(context.Context, database.Source, uuid.UUID) (int64, error) {
			return math.MaxInt64, nil
		},
		slots: make(chan struct{}, verifySlots),
	}
}

// Protect keeps the records after the returned sequence from being pruned. Call it before Run.
func (sealer *Sealer) Protect(guard func(context.Context, database.Source, uuid.UUID) (int64, error)) {
	sealer.guard = guard
}

// Run seals, prunes, and verifies until the context ends.
func (sealer *Sealer) Run(ctx context.Context) {
	var tasks sync.WaitGroup

	if err := sealer.familiarise(ctx); err != nil && ctx.Err() == nil {
		sealer.logger.ErrorContext(ctx, "The state of the audit chains could not be read.", "error", err)
	}

	for _, task := range []struct {
		interval time.Duration

		failure string

		work func(context.Context) error
	}{
		{sealInterval, "Audit records could not be sealed.", sealer.Seal},
		{pruneInterval, "Old audit records could not be pruned.", sealer.Prune},
		{checkInterval, "Audit chains could not be verified.", sealer.check},
	} {
		tasks.Go(func() {
			for ctx.Err() == nil {
				delay := task.interval

				if err := task.work(ctx); err != nil && ctx.Err() == nil {
					sealer.logger.ErrorContext(ctx, task.failure, "error", err)

					delay = max(delay, retryDelay)
				}

				wait(ctx, delay)
			}
		})
	}

	tasks.Wait()
}

// familiarise remembers every chain as it is now, so a later restore is noticed even for a chain that stays quiet.
func (sealer *Sealer) familiarise(ctx context.Context) error {
	const statement = "SELECT id, sequence, hash, incarnation FROM audit_chains WHERE sequence > 0 AND fault IS NULL"

	incarnation, err := incarnate(ctx, sealer.pool)

	if err != nil {
		return err
	}

	rows, err := sealer.pool.Query(ctx, statement)

	if err != nil {
		return fmt.Errorf("read audit chains: %w", err)
	}

	var chain uuid.UUID
	var sequence int64
	var hash []byte
	var stored *string

	_, err = pgx.ForEachRow(rows, []any{&chain, &sequence, &hash, &stored}, func() error {
		// A restored chain must still be handled as one.
		if stored != nil && *stored == incarnation {
			link := ledger.Link{Sequence: sequence}

			copy(link.Hash[:], hash)
			sealer.remember(chain, link)
		}

		return nil
	})

	if err != nil {
		return fmt.Errorf("read audit chains: %w", err)
	}

	return nil
}

// Seal extends every chain until none of the records that were waiting remain. It leaves chains that another replica
// holds. It also visits every chain that was last sealed in another database or with an abandoned key.
func (sealer *Sealer) Seal(ctx context.Context) error {
	// Reads one index entry for each chain instead of the whole backlog.
	const statement = `
		WITH RECURSIVE waiting AS (
			(SELECT chain FROM audit_queue ORDER BY chain LIMIT 1)
			UNION ALL
			SELECT (SELECT q.chain FROM audit_queue q WHERE q.chain > w.chain ORDER BY q.chain LIMIT 1)
			FROM waiting w WHERE w.chain IS NOT NULL
		)
		SELECT chain FROM waiting WHERE chain IS NOT NULL
		UNION
		SELECT id FROM audit_chains WHERE sequence > 0 AND (
			(fault IS NULL AND incarnation IS DISTINCT FROM $1)
			OR key_id IN (SELECT id FROM master_keys WHERE state = 'abandoned')
		)`

	incarnation, err := incarnate(ctx, sealer.pool)

	if err != nil {
		return err
	}

	return sealer.visit(ctx, sealer.extend, statement, incarnation)
}

// visit repeats a batch for each listed chain until it reports that nothing more is due.
func (sealer *Sealer) visit(
	ctx context.Context,
	batch func(context.Context, uuid.UUID) (bool, error),
	statement string,
	arguments ...any,
) error {
	rows, err := sealer.pool.Query(ctx, statement, arguments...)

	if err != nil {
		return fmt.Errorf("list audit chains: %w", err)
	}

	chains, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("list audit chains: %w", err)
	}

	var failure error

	// A chain that fails must not hold back the others.
	for _, chain := range chains {
		for more := true; more; {
			var err error

			more, err = batch(ctx, chain)
			failure = errors.Join(failure, err)
		}
	}

	return failure
}

// extend seals one batch and reports whether more may be waiting.
func (sealer *Sealer) extend(ctx context.Context, chain uuid.UUID) (bool, error) {
	var more bool
	var reached, lost ledger.Link
	var problem *ledger.Problem

	err := database.Transact(ctx, sealer.pool, func(tx pgx.Tx) error {
		if err := createChain(ctx, tx, chain); err != nil {
			return err
		}

		current, free, err := readState(ctx, tx, chain, lockSkipping)

		if err != nil || !free {
			return err
		}

		key, err := sealer.ring.Writer(ctx, tx)

		if err != nil {
			return err
		}

		trust, err := sealer.ring.Trust(ctx, tx)

		if err != nil {
			return err
		}

		current, problem, err = sealer.reconcile(ctx, tx, chain, current, trust)

		if err != nil || problem != nil {
			return err
		}

		// Signing the next link would vouch for whatever stands before it.
		problem, err = sealer.examine(ctx, tx, chain, current, trust)
		lost = missed(problem, current.head, sealer.memories(chain, current))

		if err != nil || problem != nil {
			return err
		}

		reached, more, err = sealer.append(ctx, tx, chain, current.head, key.Signer)

		return err
	})

	if err != nil {
		return false, err
	}

	if problem != nil {
		return false, sealer.flag(ctx, chain, problem, lost)
	}

	sealer.remember(chain, reached)

	return more, nil
}

// reconcile handles a chain that was last sealed in another database or with an abandoned key. Unless this process can
// show that the chain ends where it did before, it continues in a new segment, because records may have been lost. It
// returns the state to continue from.
func (sealer *Sealer) reconcile(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	current state,
	trust keyring.Trust,
) (state, *ledger.Problem, error) {
	const statement = "UPDATE audit_chains SET incarnation = $2 WHERE id = $1"

	incarnation, err := incarnate(ctx, tx)

	if err != nil {
		return current, nil, err
	}

	restart := restart{actor: ledger.Actor{Kind: string(access.System.Kind), Name: access.System.Name}}
	unchanged := sealer.floor(chain) == current.head.Link()

	switch {
	case current.head.Sequence > 0 && slices.Contains(trust.Abandoned, current.head.KeyID):
		restart.cause = ledger.CauseKey
	case current.head.Sequence > 0 && moved(current.incarnation, incarnation) && !unchanged:
		restart.cause = ledger.CauseRestore
	case current.incarnation == incarnation:
		return current, nil, nil
	default:
		if _, err := tx.Exec(ctx, statement, chain, incarnation); err != nil {
			return current, nil, fmt.Errorf("record database: %w", err)
		}

		return current, nil, nil
	}

	// A damaged chain waits for a review, wherever it was sealed.
	if restart.cause == ledger.CauseRestore && current.fault != nil {
		return current, current.fault, nil
	}

	problem, err := sealer.begin(ctx, tx, chain, current, trust, restart)

	if err != nil || problem != nil {
		return current, problem, err
	}

	current, _, err = readState(ctx, tx, chain, "")

	return current, nil, err
}

// examine checks that the newest seal is the one this installation signed and that nothing it remembers is missing.
func (sealer *Sealer) examine(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	current state,
	trust keyring.Trust,
) (*ledger.Problem, error) {
	const statement = "SELECT sequence, hash FROM audit_seals WHERE chain = $1 ORDER BY sequence DESC LIMIT 1"

	var hash []byte
	var link ledger.Link

	err := tx.QueryRow(ctx, statement, chain).Scan(&link.Sequence, &hash)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read newest audit seal: %w", err)
	}

	copy(link.Hash[:], hash)

	if err != nil {
		anchor, err := readAnchor(ctx, tx, chain, trust.Current)

		if err != nil {
			return nil, err
		}

		link = anchor.Link()
	}

	past, problem, err := readPast(ctx, tx, chain, trust.Past)

	if err != nil || problem != nil {
		return problem, err
	}

	memories := sealer.memories(chain, current)
	problem = conclude(chain, current.head, later(link, past.origin), newest(memories).Sequence, trust.Current)

	if problem != nil {
		return problem, nil
	}

	sealer.mourn(ctx, chain, sealer.floor(chain), past)

	return recall(ctx, tx, chain, memories, past)
}

// mourn logs the records that this process saw sealed and that a restart by another server left unproven or lost.
func (sealer *Sealer) mourn(ctx context.Context, chain uuid.UUID, memory ledger.Link, past past) {
	if memory.Sequence == 0 || memory.Sequence >= past.origin.Sequence {
		return
	}

	proven := past.history.Segments[past.history.Find(memory.Sequence)].Proven

	if memory.Sequence > proven.Sequence {
		sealer.logger.ErrorContext(
			ctx, "Sealed audit records are no longer proven.",
			"chain", title(chain), "provenThrough", proven.Sequence, "sealedThrough", memory.Sequence,
			"hash", memory.Hash.String(),
		)
	}
}

// conclude compares the newest link with the signed head and with what this process saw before.
func conclude(
	chain uuid.UUID,
	head ledger.Checkpoint,
	link ledger.Link,
	floor int64,
	keys ledger.Keys,
) *ledger.Problem {
	signed := head.Sequence == 0 || keys.Accepts(head, ledger.PurposeHead, title(chain))

	switch {
	case head.Sequence < floor || link.Sequence < head.Sequence:
		return &ledger.Problem{
			Code: ledger.CodeTruncated, Sequence: link.Sequence, Message: "Records after this sequence were removed.",
		}
	case link != head.Link() || !signed:
		return &ledger.Problem{
			Code: ledger.CodeSignature, Sequence: link.Sequence,
			Message: "This installation's key did not sign the newest seal.",
		}
	default:
		return nil
	}
}

// append returns the last link of the chain and whether more records may be waiting.
func (sealer *Sealer) append(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	head ledger.Checkpoint,
	signer *ledger.Signer,
) (ledger.Link, bool, error) {
	const read = `
		SELECT q.audit_id, q.transaction::text, ` + sealedColumns + `
		FROM audit_queue q LEFT JOIN audits a ON a.id = q.audit_id
			AND coalesce(a.workspace_id, '00000000-0000-0000-0000-000000000000') = q.chain
		WHERE q.chain = $1 ORDER BY q.transaction, q.audit_id LIMIT $2`

	const finish = `
		DELETE FROM audit_queue q USING unnest($2::text[], $3::uuid[]) AS done (transaction, audit_id)
		WHERE q.chain = $1 AND q.transaction = done.transaction::xid8 AND q.audit_id = done.audit_id`

	const store = `
		INSERT INTO audit_seals (chain, sequence, audit_id, hash)
		SELECT $1, sequence, audit_id, hash
		FROM unnest($2::bigint[], $3::uuid[], $4::bytea[]) AS sealed (sequence, audit_id, hash)`

	type waiting struct {
		id uuid.UUID

		transaction string

		entry entry
	}

	rows, err := tx.Query(ctx, read, chain, sealBatch)

	if err != nil {
		return ledger.Link{}, false, fmt.Errorf("read unsealed audit records: %w", err)
	}

	batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item waiting, err error) {
		err = row.Scan(append([]any{&item.id, &item.transaction}, item.entry.targets()...)...)

		return item, err
	})

	if err != nil {
		return ledger.Link{}, false, fmt.Errorf("read unsealed audit records: %w", err)
	}

	if len(batch) == 0 {
		return head.Link(), false, nil
	}

	var absent, sealed []uuid.UUID
	var sequences []int64
	var hashes [][]byte

	link := head.Link()
	taken := make([]uuid.UUID, 0, len(batch))
	transactions := make([]string, 0, len(batch))

	for _, item := range batch {
		taken = append(taken, item.id)
		transactions = append(transactions, item.transaction)

		if item.entry.id == nil {
			absent = append(absent, item.id)

			continue
		}

		content, err := item.entry.encode()

		if err != nil {
			return ledger.Link{}, false, err
		}

		link = link.Extend(content)
		sealed = append(sealed, item.id)
		sequences = append(sequences, link.Sequence)
		hashes = append(hashes, append([]byte(nil), link.Hash[:]...))
	}

	if err := sealer.lament(ctx, tx, chain, absent); err != nil {
		return ledger.Link{}, false, err
	}

	if _, err := tx.Exec(ctx, finish, chain, transactions, taken); err != nil {
		return ledger.Link{}, false, fmt.Errorf("finish audit batch: %w", err)
	}

	more := len(batch) == sealBatch

	if len(sealed) == 0 {
		return head.Link(), more, nil
	}

	if _, err := tx.Exec(ctx, store, chain, sequences, sealed, hashes); err != nil {
		return ledger.Link{}, false, fmt.Errorf("store audit seals: %w", err)
	}

	signed := signer.Sign(ledger.PurposeHead, title(chain), link, time.Now())

	if err := storeHead(ctx, tx, chain, signed); err != nil {
		return link, false, err
	}

	return link, more, preserveHead(ctx, tx, chain, signed)
}

func storeHead(ctx context.Context, tx pgx.Tx, chain uuid.UUID, head ledger.Checkpoint) error {
	const statement = `
		UPDATE audit_chains SET sequence = $2, hash = $3, signed_at = $4, key_id = $5, signature = $6 WHERE id = $1`

	_, err := tx.Exec(ctx, statement, chain, head.Sequence, head.Hash[:], head.At, head.KeyID, head.Signature)

	if err != nil {
		return fmt.Errorf("sign audit chain: %w", err)
	}

	return nil
}

// preserveHead stores the new head as a checkpoint when the previous one is old enough.
func preserveHead(ctx context.Context, tx pgx.Tx, chain uuid.UUID, head ledger.Checkpoint) error {
	const statement = `
		SELECT sequence, at FROM audit_checkpoints
		WHERE chain = $1 AND purpose = 'head' ORDER BY sequence DESC LIMIT 1`

	var sequence int64
	var at time.Time

	err := tx.QueryRow(ctx, statement, chain).Scan(&sequence, &at)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read latest audit checkpoint: %w", err)
	}

	if err == nil && head.Sequence-sequence < checkpointRecords && head.At.Sub(at) < checkpointAge {
		return nil
	}

	return storeCheckpoint(ctx, tx, chain, head)
}

// lament records that someone deleted records before they were sealed. Only their IDs are left.
func (sealer *Sealer) lament(ctx context.Context, tx pgx.Tx, chain uuid.UUID, absent []uuid.UUID) error {
	if len(absent) == 0 {
		return nil
	}

	sealer.failures.Add(1)
	sealer.logger.ErrorContext(
		ctx, "Audit records were deleted before they were sealed.",
		"chain", title(chain), "first", absent[0], "count", len(absent),
	)

	return noteChain(ctx, tx, chain, Record{
		Action:   "audit.record_missing",
		Kind:     "audit",
		Resource: absent[0],
		Outcome:  Failed,
		Code:     ledger.CodeMissing,
		Details:  map[string]any{"count": len(absent)},
	})
}

// flag marks a chain as broken, and records and logs each new problem once. The log can reach places that someone who
// controls the database does not. Lost is a link this process remembers and the chain no longer holds. Storing it makes
// every other server refuse to continue the chain too.
func (sealer *Sealer) flag(ctx context.Context, chain uuid.UUID, problem *ledger.Problem, lost ledger.Link) error {
	const statement = `
		UPDATE audit_chains SET fault = $2, fault_sequence = $3
		WHERE id = $1 AND (fault, fault_sequence) IS DISTINCT FROM ($2::text, $3::bigint)`

	const testify = `
		UPDATE audit_chains SET witness_sequence = $2, witness_hash = $3
		WHERE id = $1 AND coalesce(witness_sequence, 0) < $2`

	var changed bool

	err := database.Transact(ctx, sealer.pool, func(tx pgx.Tx) error {
		if err := createChain(ctx, tx, chain); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, statement, chain, problem.Code, problem.Sequence)

		if err != nil {
			return fmt.Errorf("mark audit chain: %w", err)
		}

		changed = tag.RowsAffected() > 0

		if _, err := tx.Exec(ctx, testify, chain, lost.Sequence, lost.Hash[:]); err != nil {
			return fmt.Errorf("store remembered audit seal: %w", err)
		}

		if !changed {
			return nil
		}

		return noteChain(ctx, tx, chain, Record{
			Action:  "audit.verification_failed",
			Kind:    "audit",
			Outcome: Failed,
			Code:    problem.Code,
			Details: map[string]any{"sequence": problem.Sequence},
		})
	})

	if changed || err != nil {
		sealer.failures.Add(1)
		sealer.logger.ErrorContext(
			ctx, "Audit verification failed.",
			"chain", title(chain), "code", problem.Code, "sequence", problem.Sequence,
		)
	}

	return err
}

// remember raises the newest link that this process expects in a chain.
func (sealer *Sealer) remember(chain uuid.UUID, link ledger.Link) {
	sealer.mutex.Lock()

	defer sealer.mutex.Unlock()

	sealer.floors[chain] = later(sealer.floors[chain], link)
}

func (sealer *Sealer) floor(chain uuid.UUID) ledger.Link {
	sealer.mutex.Lock()

	defer sealer.mutex.Unlock()

	return sealer.floors[chain]
}

// memories returns what this process and the server that marked the chain remember. Both count, because a replica may
// have continued a chain that went back, and then only the older memory shows it.
func (sealer *Sealer) memories(chain uuid.UUID, current state) []ledger.Link {
	return []ledger.Link{sealer.floor(chain), current.witness}
}

// noteChain writes a system record about a chain. A chain whose workspace is gone is reported to the installation.
func noteChain(ctx context.Context, tx pgx.Tx, chain uuid.UUID, record Record) error {
	var present bool

	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = $1)", chain).Scan(&present)

	if err != nil {
		return fmt.Errorf("find audited workspace: %w", err)
	}

	switch {
	case present:
		record.Workspace = chain
	case chain != installation:
		record.Details["workspaceId"] = chain
	}

	return Write(access.Attach(ctx, access.System), tx, record)
}

func wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)

	defer timer.Stop()

	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
