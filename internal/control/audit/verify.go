package audit

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/ledger"
)

const verifyBatch = 1000

// Verification is the result of recalculating a chain.
type Verification struct {
	Checked int64

	// Pending counts records that no seal protects yet.
	Pending int64

	// Unproven counts the records that earlier breaks left without proof.
	Unproven int64

	Problem *ledger.Problem

	// Segments and Breaks describe the past of a chain that was restarted. They stay after every later verification.
	Segments []ledger.Segment

	Breaks []ledger.Break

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
		UPDATE audit_chains SET fault = NULL, fault_sequence = NULL, witness_sequence = NULL, witness_hash = NULL,
			checked_at = now()
		WHERE id = $1`

	var result Verification
	var claimed bool

	var lost ledger.Link

	// The memory is read first because the chain may grow before the snapshot is taken.
	memory := sealer.floor(chain)

	// One snapshot keeps a concurrent sealer or pruner from looking like tampering.
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

	err := pgx.BeginTxFunc(ctx, sealer.pool, options, func(tx pgx.Tx) error {
		trust, err := sealer.ring.Trust(ctx, tx)

		if err != nil {
			return err
		}

		current, _, err := readState(ctx, tx, chain, "")

		if err != nil {
			return err
		}

		memories := []ledger.Link{memory, current.witness}
		walk := &walk{
			sealer: sealer, tx: tx, chain: chain, memories: memories, trust: trust, known: known, progress: progress,
		}

		result, err = walk.run(ctx)
		claimed = walk.claimed
		lost = missed(result.Problem, current.head, memories)

		return err
	})

	if err != nil {
		return Verification{}, err
	}

	if result.Problem != nil {
		if claimed {
			return result, nil
		}

		return result, sealer.flag(ctx, chain, result.Problem, lost)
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
