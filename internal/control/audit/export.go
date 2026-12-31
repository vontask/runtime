package audit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/ledger"
)

// exportSpan is how many sequences one query covers, whether or not the caller may see them.
const exportSpan = 1000

// extract is one authorised and audited export. Its range is fixed at the start, so it ends however fast the log grows.
type extract struct {
	id uuid.UUID

	chain uuid.UUID

	filter filter

	// complete means that the caller may read the whole chain and selected all of it.
	complete bool

	start ledger.Link

	pruned *ledger.Checkpoint

	head ledger.Checkpoint
}

func (handler *Handler) export(
	w http.ResponseWriter,
	r *http.Request,
	chain uuid.UUID,
	after *int64,
	selected filter,
) {
	ctx := r.Context()
	extract := &extract{chain: chain, filter: selected}

	// Nothing leaves before the record of the export commits.
	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return extract.prepare(ctx, tx, after)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	header := w.Header()
	header.Set("Content-Type", "application/x-ndjson")
	header.Set("Content-Disposition", `attachment; filename="audit-`+title(chain)+`.ndjson"`)
	header.Set("Cache-Control", "no-store")

	w.WriteHeader(http.StatusOK)

	if err := handler.stream(ctx, w, extract); err != nil {
		abort(ctx, "An audit export stopped before it finished.", chain, err)
	}
}

func (extract *extract) prepare(ctx context.Context, tx pgx.Tx, after *int64) error {
	whole, err := covers(ctx, tx, extract.chain)

	if err != nil {
		return err
	}

	current, _, err := readState(ctx, tx, extract.chain, "")

	if err != nil {
		return err
	}

	anchor, err := readAnchor(ctx, tx, extract.chain)

	if err != nil {
		return err
	}

	filters := extract.filter.describe()

	extract.complete = whole && len(filters) == 0
	extract.head = current.head
	extract.start = anchor.Link()

	if after != nil && *after != anchor.Sequence {
		if extract.start, err = locate(ctx, tx, extract.chain, anchor.Sequence, *after); err != nil {
			return err
		}
	} else if anchor.Sequence > 0 {
		extract.pruned = &anchor
	}

	extract.id, err = write(ctx, tx, Record{
		Workspace: extract.chain,
		Action:    "audit.exported",
		Kind:      "audit",
		Details: map[string]any{
			"after":    extract.start.Sequence,
			"through":  extract.head.Sequence,
			"complete": extract.complete,
			"filters":  filters,
		},
	})

	return err
}

// covers returns whether the caller may read every record of the chain. It fails when they may read none.
func covers(ctx context.Context, source database.Source, chain uuid.UUID) (bool, error) {
	if chain == installation {
		return true, admit(ctx, source, chain, access.AuditRead)
	}

	if err := access.Anywhere(ctx, source, chain, access.AuditRead); err != nil {
		return false, err
	}

	held, err := access.Held(ctx, source, access.Request{Workspace: chain})

	return slices.Contains(held, access.AuditRead), err
}

// locate returns the link to continue from.
func locate(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	oldest int64,
	after int64,
) (ledger.Link, error) {
	const statement = "SELECT hash FROM audit_seals WHERE chain = $1 AND sequence = $2"

	var hash []byte

	if after < oldest {
		return ledger.Link{}, fault.Conflict(
			"sequence_pruned", "Records after this sequence were pruned. Export without a sequence to get the rest.",
		).Detailed(map[string]any{"prunedThrough": oldest})
	}

	err := source.QueryRow(ctx, statement, chain, after).Scan(&hash)

	if errors.Is(err, pgx.ErrNoRows) {
		return ledger.Link{}, fault.Conflict("sequence_unknown", "The audit log has no record with this sequence.")
	}

	if err != nil {
		return ledger.Link{}, fmt.Errorf("read audit seal: %w", err)
	}

	link := ledger.Link{Sequence: after}

	copy(link.Hash[:], hash)

	return link, nil
}

func (handler *Handler) stream(ctx context.Context, w http.ResponseWriter, extract *extract) error {
	var buffer bytes.Buffer
	var pruned, checkpoint *ledger.Checkpoint

	last := extract.head.Sequence

	header := ledger.Header{
		Chain:    title(extract.chain),
		ID:       extract.id.String(),
		At:       time.Now().UTC(),
		Complete: extract.complete,
		Filters:  extract.filter.describe(),
		After:    extract.start.Sequence,
		Through:  last,
	}

	if extract.complete {
		header.Previous = &extract.start.Hash
		pruned = extract.pruned
	}

	if extract.complete && last > 0 {
		checkpoint = &extract.head
	}

	output, err := ledger.NewWriter(&buffer, handler.sealer.signer, header, pruned)

	if err != nil {
		return err
	}

	for after := extract.start.Sequence; after < last; after += exportSpan {
		if err := deliver(w, buffer.Bytes()); err != nil {
			return err
		}

		buffer.Reset()

		seals, err := handler.span(ctx, extract, after)

		if err != nil {
			return err
		}

		for _, stored := range seals {
			content, err := stored.entry.encode()

			if err != nil {
				return err
			}

			if err := output.Append(stored.link, content); err != nil {
				return err
			}
		}
	}

	if err := output.Close(checkpoint); err != nil {
		return err
	}

	return deliver(w, buffer.Bytes())
}

// span reads the selected records of one stretch. A missing or altered record is exported as it stands, so the reader's
// own verification finds it.
func (handler *Handler) span(ctx context.Context, extract *extract, after int64) ([]seal, error) {
	statement := `
		SELECT sealed.sequence, sealed.hash, ` + sealedColumns + `
		FROM audit_seals sealed JOIN audits a ON a.id = sealed.audit_id LEFT JOIN scopes s ON s.id = a.scope_id
		WHERE sealed.chain = $1 AND sealed.sequence > $14 AND sealed.sequence <= $15
			AND ` + owned(extract.chain) + " AND " + matching

	if extract.complete || extract.chain == installation {
		statement += unrestricted
	} else {
		statement += permitted
	}

	// Access may be withdrawn while a long export runs.
	whole, err := covers(ctx, handler.pool, extract.chain)

	if err != nil {
		return nil, err
	}

	if extract.complete && !whole {
		return nil, errors.New("access to the whole audit log was withdrawn")
	}

	through := min(after+exportSpan, extract.head.Sequence)
	arguments := append(extract.filter.arguments(ctx, extract.chain), after, through)

	rows, err := handler.pool.Query(ctx, statement+" ORDER BY sealed.sequence", arguments...)

	if err != nil {
		return nil, fmt.Errorf("export audit records: %w", err)
	}

	seals, err := pgx.CollectRows(rows, scanSeal)

	if err != nil {
		return nil, fmt.Errorf("export audit records: %w", err)
	}

	// Pruning removes the oldest records first, so checking after the read is enough to notice a hole.
	anchor, err := readAnchor(ctx, handler.pool, extract.chain)

	if err != nil {
		return nil, err
	}

	if anchor.Sequence > after {
		return nil, errors.New("records were pruned during the export")
	}

	return seals, nil
}
