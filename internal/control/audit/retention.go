package audit

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/ledger"
)

const pruneBatch = 5000

// Prune removes the oldest sealed records of every chain with a retention limit. It stops at the first record that is
// young enough, so a chain never has a hole.
func (sealer *Sealer) Prune(ctx context.Context) error {
	const statement = "SELECT id FROM audit_chains WHERE retention_days IS NOT NULL ORDER BY id"

	return sealer.visit(ctx, statement, sealer.shorten)
}

// shorten prunes one batch and reports whether more may be due.
func (sealer *Sealer) shorten(ctx context.Context, chain uuid.UUID) (bool, error) {
	var more bool
	var problem *ledger.Problem

	err := database.Transact(ctx, sealer.pool, func(tx pgx.Tx) error {
		current, free, err := readState(ctx, tx, chain, lockSkipping)

		if err != nil || !free || current.retention == nil {
			return err
		}

		if !sealer.Key().Accepts(*current.retention, ledger.PurposeRetention, title(chain)) {
			problem = &ledger.Problem{
				Code: ledger.CodeSignature, Message: "The retention limit was changed outside Runtime.",
			}

			return nil
		}

		problem, err = sealer.examine(ctx, tx, chain, current.head)

		if err != nil || problem != nil {
			return err
		}

		more, problem, err = sealer.cut(ctx, tx, chain, current.retention.Sequence)

		return err
	})

	if err != nil {
		return false, err
	}

	if problem != nil {
		return false, sealer.flag(ctx, chain, problem)
	}

	return more, nil
}

// cut verifies the records it removes, because evidence of tampering would vanish with them.
func (sealer *Sealer) cut(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	days int64,
) (bool, *ledger.Problem, error) {
	var cutoff time.Time

	if err := tx.QueryRow(ctx, "SELECT now() - make_interval(days => $1::int)", days).Scan(&cutoff); err != nil {
		return false, nil, fmt.Errorf("read retention limit: %w", err)
	}

	anchor, err := readAnchor(ctx, tx, chain)

	if err != nil {
		return false, nil, err
	}

	if anchor.Sequence > 0 && !sealer.Key().Accepts(anchor, ledger.PurposePrune, title(chain)) {
		return false, &ledger.Problem{
			Code: ledger.CodeSignature, Sequence: anchor.Sequence,
			Message: "This installation's key did not sign the last pruning.",
		}, nil
	}

	seals, err := readSeals(ctx, tx, chain, anchor.Sequence, pruneBatch)

	if err != nil {
		return false, nil, err
	}

	var expired []uuid.UUID

	link := anchor.Link()

	for _, stored := range seals {
		next, problem, err := followSeal(link, stored)

		if err != nil || problem != nil {
			return false, problem, err
		}

		at := stored.entry.at

		if at.InfinityModifier != pgtype.Finite || !at.Time.Before(cutoff) {
			break
		}

		link = next
		expired = append(expired, *stored.entry.id)
	}

	if len(expired) == 0 {
		return false, nil, nil
	}

	if err := removePrefix(ctx, tx, chain, link.Sequence, expired); err != nil {
		return false, nil, err
	}

	signed := sealer.signer.Sign(ledger.PurposePrune, title(chain), link, time.Now())

	if err := storeCheckpoint(ctx, tx, chain, signed); err != nil {
		return false, nil, err
	}

	return len(expired) == pruneBatch, nil, noteChain(ctx, tx, chain, Record{
		Action:  "audit.pruned",
		Kind:    "audit",
		Details: map[string]any{"count": len(expired), "through": link.Sequence, "days": days},
	})
}

func removePrefix(ctx context.Context, tx pgx.Tx, chain uuid.UUID, through int64, records []uuid.UUID) error {
	const allow = "SELECT set_config('runtime.audit_prune', $1, true)"

	if _, err := tx.Exec(ctx, allow, title(chain)); err != nil {
		return fmt.Errorf("allow audit pruning: %w", err)
	}

	if _, err := tx.Exec(ctx, "DELETE FROM audits WHERE id = ANY ($1)", records); err != nil {
		return fmt.Errorf("prune audit records: %w", err)
	}

	for _, statement := range []string{
		"DELETE FROM audit_seals WHERE chain = $1 AND sequence <= $2",
		"DELETE FROM audit_checkpoints WHERE chain = $1 AND sequence <= $2",
	} {
		if _, err := tx.Exec(ctx, statement, chain, through); err != nil {
			return fmt.Errorf("prune audit seals: %w", err)
		}
	}

	return nil
}

// retain changes the limit and records the change once approve accepts it. Nil days keep every record. The change takes
// effect when the pruner next runs.
func (sealer *Sealer) retain(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	days *int,
	approve func(details map[string]any) error,
) error {
	const statement = `
		UPDATE audit_chains SET retention_days = $2, retention_at = $3, retention_key = $4, retention_signature = $5
		WHERE id = $1`

	if err := createChain(ctx, tx, chain); err != nil {
		return err
	}

	current, _, err := readState(ctx, tx, chain, lockWaiting)

	if err != nil {
		return err
	}

	details := map[string]any{}
	values := []any{chain, nil, nil, nil, nil}

	if current.retention != nil {
		details["previousDays"] = current.retention.Sequence
	}

	if days != nil {
		link := ledger.Link{Sequence: int64(*days)}
		signed := sealer.signer.Sign(ledger.PurposeRetention, title(chain), link, time.Now())

		details["days"] = *days
		values = []any{chain, signed.Sequence, signed.At, signed.KeyID, signed.Signature}
	}

	if err := approve(details); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, statement, values...); err != nil {
		return fmt.Errorf("change audit retention: %w", err)
	}

	return Write(ctx, tx, Record{
		Workspace: chain, Action: "retention.updated", Kind: "retention", Details: details,
	})
}
