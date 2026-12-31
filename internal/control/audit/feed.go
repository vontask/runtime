package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/ledger"
)

// Batch is a run of sealed records as they are delivered to other systems.
type Batch struct {
	// Content is newline-delimited JSON. It is empty when the chain has nothing after the requested sequence.
	Content []byte

	// Records counts the lines.
	Records int

	// Through is the sequence to continue from once the content was accepted.
	Through int64
}

type feedLine struct {
	Type string `json:"type"`

	Chain string `json:"chain"`

	Sequence int64 `json:"sequence"`

	Hash *ledger.Hash `json:"hash,omitempty"`

	Record json.RawMessage `json:"record,omitempty"`

	Break *ledger.Break `json:"break,omitempty"`
}

// Feed returns the sealed records after a sequence, bounded by a number of records and by a size that only a single
// large record can exceed. A chain and a sequence identify each line for as long as the chain exists. A deleted record
// is delivered as missing, records pruned before their delivery as pruned, and a restart as a break, so a receiver
// never mistakes a hole for a quiet period.
func Feed(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	after int64,
	limit int,
	size int,
) (Batch, error) {
	return FeedThrough(ctx, source, chain, after, math.MaxInt64, limit, size)
}

// FeedThrough is Feed bounded by the last sequence it may reach. Bounded by the end of an earlier batch, it returns that
// batch again although more records were sealed meanwhile.
func FeedThrough(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	after int64,
	until int64,
	limit int,
	size int,
) (Batch, error) {
	const newest = `
		SELECT coalesce((SELECT sequence FROM audit_chains WHERE id = $1), 0),
			coalesce((SELECT max(sequence) FROM audit_checkpoints WHERE chain = $1 AND purpose = 'prune'), 0)`

	var head, pruned int64

	batch := Batch{Through: after}

	if err := source.QueryRow(ctx, newest, chain).Scan(&head, &pruned); err != nil {
		return batch, fmt.Errorf("read audit chain: %w", err)
	}

	head = min(head, until)

	// A receiver that starts late gets everything that is still kept.
	if after < pruned {
		if err := batch.add(feedLine{Type: "pruned", Chain: title(chain), Sequence: pruned}); err != nil {
			return batch, err
		}
	}

	if head <= batch.Through {
		return batch, nil
	}

	breaks, err := readBreaks(ctx, source, chain, batch.Through, head)

	if err != nil {
		return batch, err
	}

	seals, err := readSeals(ctx, source, chain, batch.Through, head, limit)

	if err != nil {
		return batch, err
	}

	for _, stored := range seals {
		content, err := stored.content()

		if err != nil {
			return batch, err
		}

		if len(batch.Content) > 0 && len(batch.Content)+len(content) > size {
			return batch, nil
		}

		if breaks, err = batch.pass(breaks, stored.link.Sequence); err != nil {
			return batch, err
		}

		line := feedLine{Type: "record", Chain: title(chain), Sequence: stored.link.Sequence, Hash: &stored.link.Hash}

		if content == nil {
			line.Type = "missing"
		}

		line.Record = content

		if err := batch.add(line); err != nil {
			return batch, err
		}
	}

	if len(seals) == limit {
		return batch, nil
	}

	if _, err = batch.pass(breaks, head); err != nil {
		return batch, err
	}

	batch.Through = head

	return batch, nil
}

// pass adds the breaks that precede or start at a sequence and returns the rest.
func (batch *Batch) pass(breaks []feedLine, sequence int64) ([]feedLine, error) {
	for len(breaks) > 0 && breaks[0].Sequence <= sequence {
		if err := batch.add(breaks[0]); err != nil {
			return nil, err
		}

		breaks = breaks[1:]
	}

	return breaks, nil
}

func (batch *Batch) add(line feedLine) error {
	content, err := json.Marshal(line)

	if err != nil {
		return fmt.Errorf("encode audit line: %w", err)
	}

	batch.Content = append(append(batch.Content, content...), '\n')
	batch.Records++

	batch.Through = line.Sequence

	return nil
}

func readBreaks(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	after int64,
	through int64,
) ([]feedLine, error) {
	const statement = `
		SELECT after, hash, document FROM audit_breaks
		WHERE chain = $1 AND after > $2 AND after <= $3 ORDER BY after`

	rows, err := source.Query(ctx, statement, chain, after, through)

	if err != nil {
		return nil, fmt.Errorf("read audit breaks: %w", err)
	}

	breaks, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (feedLine, error) {
		var hash, document []byte
		var history ledger.History

		line := feedLine{Type: "break", Chain: title(chain), Hash: &ledger.Hash{}}

		if err := row.Scan(&line.Sequence, &hash, &document); err != nil {
			return line, err
		}

		copy(line.Hash[:], hash)

		// Verification reports a document that was altered. Delivery only has to say that there is a break.
		if json.Unmarshal(document, &history) == nil && len(history.Breaks) > 0 {
			line.Break = &history.Breaks[len(history.Breaks)-1]
		}

		return line, nil
	})

	if err != nil {
		return nil, fmt.Errorf("read audit breaks: %w", err)
	}

	return slices.Clip(breaks), nil
}
