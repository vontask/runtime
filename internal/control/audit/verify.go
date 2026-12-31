package audit

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/ledger"
)

const verifyBatch = 1000

// Verification is the result of recalculating a chain.
type Verification struct {
	Checked int64

	// Pending counts records that no seal protects yet.
	Pending int64

	Problem *ledger.Problem

	// Head is nil for a chain without sealed records.
	Head *ledger.Checkpoint

	// Pruned is where the chain begins when older records were pruned.
	Pruned *ledger.Checkpoint
}

// Verify recalculates a chain and marks it as sound or broken. Known is a link from a checkpoint kept elsewhere, or
// nil. A mismatch with it is reported but never marks the chain, because the caller may have supplied a wrong one.
// Verify calls progress, unless it is nil, before it starts and after each batch.
func (sealer *Sealer) Verify(
	ctx context.Context,
	chain uuid.UUID,
	known *ledger.Link,
	progress func() error,
) (Verification, error) {
	const statement = `
		UPDATE audit_chains SET fault = NULL, fault_sequence = NULL, checked_at = now() WHERE id = $1`

	var result Verification
	var claimed bool

	// The floor is read first because the chain may grow before the snapshot is taken.
	floor := sealer.floor(chain)

	// One snapshot keeps a concurrent sealer or pruner from looking like tampering.
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	err := pgx.BeginTxFunc(ctx, sealer.pool, options, func(tx pgx.Tx) (err error) {
		walk := &walk{sealer: sealer, tx: tx, chain: chain, floor: floor, known: known, progress: progress}

		result, err = walk.run(ctx)
		claimed = walk.claimed

		return err
	})

	if err != nil {
		return Verification{}, err
	}

	if result.Problem != nil {
		if claimed {
			return result, nil
		}

		return result, sealer.flag(ctx, chain, result.Problem)
	}

	if _, err := sealer.pool.Exec(ctx, statement, chain); err != nil {
		return Verification{}, fmt.Errorf("mark audit chain: %w", err)
	}

	return result, nil
}

// check verifies the chains that are due. A broken one is due sooner so that a repair is noticed.
func (sealer *Sealer) check(ctx context.Context) error {
	const statement = `
		UPDATE audit_chains SET checked_at = now() WHERE id = (
			SELECT id FROM audit_chains
			WHERE checked_at < now() - CASE WHEN fault IS NULL THEN interval '1 day' ELSE interval '1 hour' END
			ORDER BY checked_at LIMIT 1 FOR UPDATE SKIP LOCKED
		) RETURNING id`

	for {
		var chain uuid.UUID

		err := sealer.pool.QueryRow(ctx, statement).Scan(&chain)

		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("claim audit chain: %w", err)
		}

		if _, err := sealer.Verify(ctx, chain, nil, nil); err != nil {
			return err
		}
	}
}

// walk is one pass over a chain inside a single snapshot.
type walk struct {
	sealer *Sealer

	tx pgx.Tx

	chain uuid.UUID

	floor int64

	known *ledger.Link

	progress func() error

	link ledger.Link

	// claimed means that the only problem is a mismatch with the link the caller supplied.
	claimed bool

	result Verification
}

func (walk *walk) run(ctx context.Context) (Verification, error) {
	current, _, err := readState(ctx, walk.tx, walk.chain, "")

	if err != nil {
		return walk.result, err
	}

	if current.head.Sequence > 0 {
		walk.result.Head = &current.head
	}

	anchor, err := readAnchor(ctx, walk.tx, walk.chain)

	if err != nil {
		return walk.result, err
	}

	if walk.known != nil && walk.known.Sequence < anchor.Sequence {
		return walk.result, fault.Conflict(
			"sequence_pruned", "The records around this checkpoint were pruned, so it can no longer be compared.",
		)
	}

	for _, step := range []func() error{
		func() error { return walk.begin(ctx, anchor) },
		func() error { return walk.proceed(ctx) },
		func() error { return walk.finish(ctx, current.head) },
		func() error { return walk.sweep(ctx) },
	} {
		if err := step(); err != nil || walk.result.Problem != nil {
			return walk.result, err
		}
	}

	return walk.result, nil
}

func (walk *walk) begin(ctx context.Context, anchor ledger.Checkpoint) error {
	const statement = "SELECT EXISTS (SELECT 1 FROM audit_seals WHERE chain = $1 AND sequence <= $2)"

	if err := walk.tick(); err != nil {
		return err
	}

	if anchor.Sequence > 0 {
		if !walk.sealer.Key().Accepts(anchor, ledger.PurposePrune, title(walk.chain)) {
			walk.fail(ledger.CodeSignature, anchor.Sequence, "This installation's key did not sign the last pruning.")

			return nil
		}

		walk.result.Pruned = &anchor
	}

	walk.link = anchor.Link()

	var found bool

	if err := walk.tx.QueryRow(ctx, statement, walk.chain, anchor.Sequence).Scan(&found); err != nil {
		return fmt.Errorf("read pruned audit seals: %w", err)
	}

	if found {
		walk.fail(ledger.CodeGap, anchor.Sequence, "Seals exist before the start of the chain.")
	}

	walk.compare()

	return nil
}

func (walk *walk) proceed(ctx context.Context) error {
	for {
		first := walk.link.Sequence
		seals, err := readSeals(ctx, walk.tx, walk.chain, first, verifyBatch)

		if err != nil || len(seals) == 0 {
			return err
		}

		last := seals[len(seals)-1].link.Sequence
		checkpoints, err := readCheckpoints(ctx, walk.tx, walk.chain, ledger.PurposeHead, first, last)

		if err != nil {
			return err
		}

		for _, stored := range seals {
			next, problem, err := followSeal(walk.link, stored)

			if err != nil {
				return err
			}

			if problem != nil {
				walk.result.Problem = problem

				return nil
			}

			walk.result.Checked++

			walk.link = next

			if len(checkpoints) > 0 && checkpoints[0].Sequence == next.Sequence {
				walk.confirm(checkpoints[0])

				checkpoints = checkpoints[1:]
			}

			walk.compare()

			if walk.result.Problem != nil {
				return nil
			}
		}

		if err := walk.tick(); err != nil {
			return err
		}
	}
}

func (walk *walk) confirm(checkpoint ledger.Checkpoint) {
	if !walk.sealer.Key().Accepts(checkpoint, ledger.PurposeHead, title(walk.chain)) {
		walk.fail(ledger.CodeSignature, checkpoint.Sequence, "This installation's key did not sign this checkpoint.")

		return
	}

	if checkpoint.Link() != walk.link {
		walk.fail(ledger.CodeDiverged, checkpoint.Sequence, "The chain differs from a signed checkpoint.")
	}
}

// compare runs after every other check of a link, so a broken chain is never mistaken for a wrong claim.
func (walk *walk) compare() {
	if walk.result.Problem != nil || walk.known == nil || walk.known.Sequence != walk.link.Sequence {
		return
	}

	if walk.known.Hash != walk.link.Hash {
		walk.claimed = true

		walk.fail(ledger.CodeDiverged, walk.link.Sequence, "The chain differs from the checkpoint you supplied.")
	}
}

func (walk *walk) finish(ctx context.Context, head ledger.Checkpoint) error {
	last := walk.link.Sequence
	beyond, err := readCheckpoints(ctx, walk.tx, walk.chain, ledger.PurposeHead, last, math.MaxInt64)

	if err != nil {
		return err
	}

	if len(beyond) > 0 {
		walk.fail(ledger.CodeTruncated, last, "Records after this sequence were removed.")

		return nil
	}

	walk.result.Problem = walk.sealer.conclude(walk.chain, head, walk.link, walk.floor)

	if walk.result.Problem == nil && walk.known != nil && walk.known.Sequence > last {
		walk.claimed = true

		walk.fail(ledger.CodeTruncated, last, "The chain ends here, before the checkpoint you supplied.")
	}

	return nil
}

// sweep finds records that no seal covers and that the sealer will never see.
func (walk *walk) sweep(ctx context.Context) error {
	statement := `
		SELECT EXISTS (
			SELECT 1 FROM audits a WHERE ` + owned(walk.chain) + `
				AND NOT EXISTS (SELECT 1 FROM audit_seals s WHERE s.audit_id = a.id AND s.chain = $1)
				AND NOT EXISTS (
					SELECT 1 FROM audit_queue q
					WHERE q.chain = $1 AND q.transaction = a.transaction AND q.audit_id = a.id
				)
		), (SELECT count(*) FROM audit_queue WHERE chain = $1)`

	var found bool

	if err := walk.tx.QueryRow(ctx, statement, walk.chain).Scan(&found, &walk.result.Pending); err != nil {
		return fmt.Errorf("find unsealed audit records: %w", err)
	}

	if found {
		walk.fail(ledger.CodeUnsealed, 0, "A record is neither sealed nor waiting to be sealed.")
	}

	return nil
}

func (walk *walk) fail(code string, sequence int64, message string) {
	if walk.result.Problem == nil {
		walk.result.Problem = &ledger.Problem{Code: code, Sequence: sequence, Message: message}
	}
}

func (walk *walk) tick() error {
	if walk.progress == nil {
		return nil
	}

	return walk.progress()
}
