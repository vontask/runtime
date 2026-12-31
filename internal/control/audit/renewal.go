package audit

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
)

// signedState lists each chain once for every key that its current state needs. Older checkpoints need no key, because
// the active key vouches for the ones that signed them.
const signedState = `
	SELECT id AS chain, key_id FROM audit_chains WHERE sequence > 0 AND key_id IS NOT NULL
	UNION
	SELECT id, retention_key FROM audit_chains WHERE retention_days IS NOT NULL
	UNION
	SELECT chain, (array_agg(key_id ORDER BY at DESC, signature))[1]
	FROM audit_checkpoints c WHERE purpose = 'prune' AND sequence = (
		SELECT max(sequence) FROM audit_checkpoints WHERE chain = c.chain AND purpose = 'prune'
	) GROUP BY chain`

// Holding lets the key ring move the signatures of every chain to a new master key.
func (sealer *Sealer) Holding() keyring.Holding {
	return keyring.Holding{Name: "auditChains", Count: countChains, Renew: sealer.renew}
}

func countChains(ctx context.Context, source database.Source) (map[string]int64, error) {
	const statement = "SELECT key_id, count(DISTINCT chain) FROM (" + signedState + ") AS signed GROUP BY key_id"

	counts := map[string]int64{}
	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("count audit chains by key: %w", err)
	}

	var id string
	var count int64

	_, err = pgx.ForEachRow(rows, []any{&id, &count}, func() error {
		counts[id] = count

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("count audit chains by key: %w", err)
	}

	return counts, nil
}

func (sealer *Sealer) renew(ctx context.Context) error {
	const statement = "SELECT DISTINCT chain FROM (" + signedState + `) AS signed
		WHERE key_id <> (SELECT id FROM master_keys WHERE state = 'active')
			AND key_id NOT IN (SELECT id FROM master_keys WHERE state = 'abandoned')
		ORDER BY chain`

	return sealer.visit(ctx, sealer.resign, statement)
}

// resign signs the current state of a chain again. It checks the state first, because a new signature vouches for it.
func (sealer *Sealer) resign(ctx context.Context, chain uuid.UUID) (bool, error) {
	var lost ledger.Link
	var problem *ledger.Problem

	err := database.Transact(ctx, sealer.pool, func(tx pgx.Tx) error {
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

		incarnation, err := incarnate(ctx, tx)

		if err != nil || moved(current.incarnation, incarnation) {
			return err
		}

		problem, err = sealer.examine(ctx, tx, chain, current, trust)
		lost = missed(problem, current.head, sealer.memories(chain, current))

		if err != nil || problem != nil {
			return err
		}

		problem, err = resignState(ctx, tx, chain, current, trust, key)

		return err
	})

	if err != nil {
		return false, err
	}

	if problem != nil {
		return false, sealer.flag(ctx, chain, problem, lost)
	}

	return false, nil
}

func resignState(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	current state,
	trust keyring.Trust,
	key keyring.Key,
) (*ledger.Problem, error) {
	const limit = "UPDATE audit_chains SET retention_key = $2, retention_signature = $3 WHERE id = $1"

	name := title(chain)

	anchor, err := readAnchor(ctx, tx, chain, trust.Current)

	if err != nil {
		return nil, err
	}

	past, problem, err := readPast(ctx, tx, chain, trust.Past)

	if err != nil || problem != nil {
		return problem, err
	}

	anchored := anchor.Sequence > 0 && !past.damaged(anchor)

	switch {
	case anchored && !trust.Current.Accepts(anchor, ledger.PurposePrune, name):
		return &ledger.Problem{Code: ledger.CodeSignature, Sequence: anchor.Sequence}, nil
	case current.retention != nil && !trust.Current.Accepts(*current.retention, ledger.PurposeRetention, name):
		return &ledger.Problem{Code: ledger.CodeSignature}, nil
	}

	if current.head.Sequence > 0 && current.head.KeyID != key.ID() {
		head := key.Signer.Sign(ledger.PurposeHead, name, current.head.Link(), time.Now())

		if err := storeHead(ctx, tx, chain, head); err != nil {
			return nil, err
		}
	}

	if current.retention != nil && current.retention.KeyID != key.ID() {
		signed := key.Signer.Sign(ledger.PurposeRetention, name, current.retention.Link(), current.retention.At)

		if _, err := tx.Exec(ctx, limit, chain, signed.KeyID, signed.Signature); err != nil {
			return nil, fmt.Errorf("sign audit retention: %w", err)
		}
	}

	if anchored && anchor.KeyID != key.ID() {
		return nil, storeCheckpoint(ctx, tx, chain, key.Signer.Sign(ledger.PurposePrune, name, anchor.Link(), time.Now()))
	}

	return nil, nil
}
