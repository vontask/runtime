package audit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/ledger"
)

// past is what the newest break of a chain says about earlier segments. It is empty for a chain that never broke.
type past struct {
	account *ledger.Account

	history ledger.History

	// origin is the link that the newest segment follows.
	origin ledger.Link
}

// readPast returns a problem when the newest account is not one that this installation signed.
func readPast(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	keys ledger.Keys,
) (past, *ledger.Problem, error) {
	const statement = `
		SELECT after, hash, document, at, key_id, signature FROM audit_breaks
		WHERE chain = $1 ORDER BY after DESC LIMIT 1`

	var hash []byte

	signed := ledger.Checkpoint{Purpose: ledger.PurposeRestart, Chain: title(chain)}
	account := &ledger.Account{}

	err := source.QueryRow(ctx, statement, chain).
		Scan(&signed.Sequence, &hash, &account.Document, &signed.At, &signed.KeyID, &signed.Signature)

	if errors.Is(err, pgx.ErrNoRows) {
		return past{}, nil, nil
	}

	if err != nil {
		return past{}, nil, fmt.Errorf("read audit breaks: %w", err)
	}

	copy(signed.Hash[:], hash)

	account.Statement = signed

	history, problem := account.Read(keys, title(chain))

	if problem != nil {
		return past{}, problem, nil
	}

	return past{account: account, history: history, origin: signed.Link()}, nil, nil
}

// damaged reports whether a pruning lies beyond what its closed segment proves. The history then accounts for it.
func (past past) damaged(anchor ledger.Checkpoint) bool {
	segments := past.history.Segments
	index := past.history.Find(anchor.Sequence)

	return index < len(segments) && anchor.Sequence > segments[index].Proven.Sequence
}

// incarnate identifies the database that answers. Restoring a backup, recovering to an earlier time, and promoting a
// replica each change a part of it. A part that the database role may not read is a dash.
func incarnate(ctx context.Context, source database.Source) (string, error) {
	const allowed = `
		SELECT has_function_privilege('pg_control_system()', 'EXECUTE'),
			has_function_privilege('pg_walfile_name(pg_lsn)', 'EXECUTE')`

	const local = `
		SELECT (SELECT oid::text FROM pg_database WHERE datname = current_database()),
			'audit_chains'::regclass::oid::text`

	var control, wal bool

	parts := []string{"-", "-", "", ""}

	if err := source.QueryRow(ctx, allowed).Scan(&control, &wal); err != nil {
		return "", fmt.Errorf("identify database: %w", err)
	}

	if err := source.QueryRow(ctx, local).Scan(&parts[2], &parts[3]); err != nil {
		return "", fmt.Errorf("identify database: %w", err)
	}

	if control {
		const statement = "SELECT system_identifier::text FROM pg_control_system()"

		if err := source.QueryRow(ctx, statement).Scan(&parts[0]); err != nil {
			return "", fmt.Errorf("identify database: %w", err)
		}
	}

	if wal {
		// The first eight digits of a WAL file name are the timeline.
		const statement = "SELECT left(pg_walfile_name(pg_current_wal_insert_lsn()), 8)"

		if err := source.QueryRow(ctx, statement).Scan(&parts[1]); err != nil {
			return "", fmt.Errorf("identify database: %w", err)
		}
	}

	return strings.Join(parts, "/"), nil
}

// moved reports whether two incarnations differ in a part that both know.
func moved(stored string, actual string) bool {
	if stored == "" {
		return false
	}

	before := strings.Split(stored, "/")
	after := strings.Split(actual, "/")

	if len(before) != len(after) {
		return true
	}

	for index := range before {
		if before[index] != after[index] && before[index] != "-" && after[index] != "-" {
			return true
		}
	}

	return false
}

// restart is one decision to stop trusting a chain where it broke and to continue in a new segment.
type restart struct {
	cause string

	reason string

	actor ledger.Actor

	// problem is what a reviewer accepted. It is nil when nobody reviewed the chain.
	problem *ledger.Problem
}

// begin closes the current segment and signs the start of a new one. After a database restore it returns a problem, and
// changes nothing, when the chain was also damaged, because that needs a review. The caller holds the chain's row.
//
// The stored rows of the closed segments stay as they are. The new document says how far they are proven and holds a
// digest of the rest, so a later change to either is found.
func (sealer *Sealer) begin(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	current state,
	trust keyring.Trust,
	restart restart,
) (*ledger.Problem, error) {
	memories := sealer.memories(chain, current)
	floor := newest(memories)
	walk := &walk{sealer: sealer, tx: tx, chain: chain, memories: memories, trust: trust, lenient: true}

	if restart.cause == ledger.CauseRestore {
		walk.memories = nil
	}

	if _, err := walk.run(ctx); err != nil {
		return nil, err
	}

	found := walk.result.Problem

	if restart.cause == ledger.CauseRestore && found != nil {
		return found, nil
	}

	unreadable := current.retention != nil &&
		!trust.Current.Accepts(*current.retention, ledger.PurposeRetention, title(chain))

	if restart.problem != nil {
		if found == nil && !unreadable {
			return nil, fault.Conflict("audit_intact", "The audit log verifies now, so there is nothing to restart.")
		}

		if found != nil && (found.Code != restart.problem.Code || found.Sequence != restart.problem.Sequence) {
			return nil, differ(found)
		}
	}

	strays, err := enqueue(ctx, tx, chain)

	if err != nil {
		return nil, err
	}

	after, err := advance(ctx, tx, chain, max(current.head.Sequence, floor.Sequence))

	if err != nil {
		return nil, err
	}

	segments := walk.segments
	last := &segments[len(segments)-1]
	last.End = after - 1

	broken := ledger.Break{
		Segment:  last.Number + 1,
		Cause:    restart.cause,
		Sequence: last.Proven.Sequence,
		Reason:   restart.reason,
		Actor:    restart.actor,
		At:       time.Now().UTC().Truncate(time.Microsecond),
		Strays:   strays,
	}

	switch restart.cause {
	case ledger.CauseRestore:
		broken.Code = ledger.CodeRestored
	case ledger.CauseKey:
		broken.Code = ledger.CodeAbandoned
	default:
		broken.Code = restart.problem.Code
		broken.Sequence = restart.problem.Sequence
	}

	if lost := missed(found, current.head, memories); lost.Sequence > 0 {
		broken.Known = &lost
	} else if floor.Sequence > last.Proven.Sequence {
		broken.Known = &floor
	}

	history := ledger.History{
		Version: ledger.Version, Chain: title(chain), Segments: segments,
		Breaks: append(slices.Clone(walk.past.history.Breaks), broken),
	}

	if err := sealer.found(ctx, tx, chain, history, after); err != nil {
		return nil, err
	}

	if unreadable {
		if err := forgetRetention(ctx, tx, chain); err != nil {
			return nil, err
		}
	}

	sealer.logger.ErrorContext(
		ctx, "An audit chain continues in a new segment.",
		"chain", title(chain), "cause", broken.Cause, "code", broken.Code, "sequence", broken.Sequence, "after", after,
	)

	record := Record{Action: "audit.restarted", Kind: "audit", Details: explain(broken, *last, unreadable)}

	if restart.problem == nil {
		return nil, noteChain(ctx, tx, chain, record)
	}

	record.Workspace = chain

	return nil, Write(ctx, tx, record)
}

// found stores the history and makes its digest the start of the chain's newest segment.
func (sealer *Sealer) found(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	history ledger.History,
	after int64,
) error {
	const store = `
		INSERT INTO audit_breaks (chain, after, hash, document, at, key_id, signature)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	const apply = `
		UPDATE audit_chains SET sequence = $2, hash = $3, signed_at = $4, key_id = $5, signature = $6,
			incarnation = $7, fault = NULL, fault_sequence = NULL, witness_sequence = NULL, witness_hash = NULL,
			checked_at = now()
		WHERE id = $1`

	incarnation, err := incarnate(ctx, tx)

	if err != nil {
		return err
	}

	key, err := sealer.ring.Writer(ctx, tx)

	if err != nil {
		return err
	}

	document, origin, err := history.Write(after)

	if err != nil {
		return err
	}

	now := time.Now()
	signed := key.Signer.Sign(ledger.PurposeRestart, title(chain), origin, now)
	head := key.Signer.Sign(ledger.PurposeHead, title(chain), origin, now)

	_, err = tx.Exec(
		ctx, store, chain, signed.Sequence, signed.Hash[:], document, signed.At, signed.KeyID, signed.Signature,
	)

	if err != nil {
		return fmt.Errorf("store audit break: %w", err)
	}

	_, err = tx.Exec(
		ctx, apply, chain, head.Sequence, head.Hash[:], head.At, head.KeyID, head.Signature, incarnation,
	)

	if err != nil {
		return fmt.Errorf("start audit segment: %w", err)
	}

	return storeCheckpoint(ctx, tx, chain, head)
}

// forgetRetention removes a limit that no key signed. Keeping every record is the safe choice until it is set again.
func forgetRetention(ctx context.Context, tx pgx.Tx, chain uuid.UUID) error {
	const statement = `
		UPDATE audit_chains SET retention_days = NULL, retention_at = NULL, retention_key = NULL,
			retention_signature = NULL
		WHERE id = $1`

	if _, err := tx.Exec(ctx, statement, chain); err != nil {
		return fmt.Errorf("clear audit retention: %w", err)
	}

	return nil
}

func explain(broken ledger.Break, last ledger.Segment, unreadable bool) map[string]any {
	details := map[string]any{
		"cause":         broken.Cause,
		"code":          broken.Code,
		"sequence":      broken.Sequence,
		"segment":       broken.Segment,
		"after":         last.End + 1,
		"provenThrough": last.Proven.Sequence,
		"unproven":      last.Unproven.Records,
		"strays":        broken.Strays,
	}

	if broken.Reason != "" {
		details["reason"] = broken.Reason
	}

	if broken.Known != nil {
		details["knownThrough"] = broken.Known.Sequence
	}

	if unreadable {
		details["retentionCleared"] = true
	}

	return details
}

func differ(found *ledger.Problem) error {
	return fault.Conflict(
		"audit_break_changed", "The audit log is broken in a different way than the one you reviewed. Verify it again.",
	).Detailed(map[string]any{"code": found.Code, "sequence": found.Sequence})
}

// enqueue queues the records that no seal protects, so the new segment seals them.
func enqueue(ctx context.Context, tx pgx.Tx, chain uuid.UUID) (int64, error) {
	statement := `
		INSERT INTO audit_queue (chain, transaction, audit_id)
		SELECT $1, a.transaction, a.id FROM audits a WHERE ` + owned(chain) + `
			AND NOT EXISTS (SELECT 1 FROM audit_seals s WHERE s.audit_id = a.id AND s.chain = $1)
			AND NOT EXISTS (
				SELECT 1 FROM audit_queue q
				WHERE q.chain = $1 AND q.transaction = a.transaction AND q.audit_id = a.id
			)`

	tag, err := tx.Exec(ctx, statement, chain)

	if err != nil {
		return 0, fmt.Errorf("queue unsealed audit records: %w", err)
	}

	return tag.RowsAffected(), nil
}

// advance returns a sequence above every one that the chain is known to have used.
func advance(ctx context.Context, tx pgx.Tx, chain uuid.UUID, known int64) (int64, error) {
	const statement = `
		SELECT greatest(
			$2::bigint,
			(SELECT max(sequence) FROM audit_seals WHERE chain = $1),
			(SELECT max(sequence) FROM audit_checkpoints WHERE chain = $1),
			(SELECT max(after) FROM audit_breaks WHERE chain = $1)
		)`

	var highest int64

	if err := tx.QueryRow(ctx, statement, chain, known).Scan(&highest); err != nil {
		return 0, fmt.Errorf("read highest audit sequence: %w", err)
	}

	if highest > math.MaxInt64-2*ledger.Stride {
		return 0, errors.New("the audit chain has no sequences left")
	}

	return (highest/ledger.Stride + 1) * ledger.Stride, nil
}

// recall checks that the chain still holds every link that a server remembers sealing. The sealer never forks a chain,
// so a different hash there means that the database went back and was then continued.
func recall(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	memories []ledger.Link,
	past past,
) (*ledger.Problem, error) {
	const statement = `
		SELECT (SELECT hash FROM audit_seals WHERE chain = $1 AND sequence = $2),
			(SELECT coalesce(max(sequence), 0) FROM audit_checkpoints WHERE chain = $1 AND purpose = 'prune')`

	for _, memory := range memories {
		var hash []byte
		var pruned int64

		// An earlier segment is closed, and its history already says what was lost.
		if memory.Sequence <= past.origin.Sequence {
			continue
		}

		if err := source.QueryRow(ctx, statement, chain, memory.Sequence).Scan(&hash, &pruned); err != nil {
			return nil, fmt.Errorf("read remembered audit seal: %w", err)
		}

		if memory.Sequence > pruned && !slices.Equal(hash, memory.Hash[:]) {
			return &ledger.Problem{
				Code: ledger.CodeDiverged, Sequence: memory.Sequence,
				Message: "The chain differs from what a server sealed.",
			}, nil
		}
	}

	return nil, nil
}

// missed returns the remembered link when a problem shows that the chain no longer holds it.
func missed(problem *ledger.Problem, head ledger.Checkpoint, memories []ledger.Link) ledger.Link {
	if problem == nil {
		return ledger.Link{}
	}

	if last := newest(memories); last.Sequence > head.Sequence {
		return last
	}

	for _, memory := range memories {
		if problem.Code == ledger.CodeDiverged && problem.Sequence == memory.Sequence {
			return memory
		}
	}

	return ledger.Link{}
}

func newest(links []ledger.Link) ledger.Link {
	var last ledger.Link

	for _, link := range links {
		last = later(last, link)
	}

	return last
}

func later(first ledger.Link, second ledger.Link) ledger.Link {
	if second.Sequence > first.Sequence {
		return second
	}

	return first
}

// RestartChain begins a new segment of a broken chain, as the context's principal. The caller names the problem they
// reviewed, so damage that they have not seen is never accepted with it.
func (handler *Handler) RestartChain(
	ctx context.Context,
	tx pgx.Tx,
	chain uuid.UUID,
	body generated.AuditRestart,
) error {
	reviewed := ledger.Problem{Code: body.Code, Sequence: body.Sequence}
	reason := strings.TrimSpace(body.Reason)

	if reason == "" {
		return fault.Invalid("Give the reason for continuing a broken audit log.")
	}

	if err := admit(ctx, tx, chain, access.PolicyManage); err != nil {
		return err
	}

	current, _, err := readState(ctx, tx, chain, lockWaiting)

	if err != nil {
		return err
	}

	if current.fault == nil {
		return fault.Conflict("audit_intact", "No verification has found this audit log broken.")
	}

	if current.fault.Code != reviewed.Code || current.fault.Sequence != reviewed.Sequence {
		return differ(current.fault)
	}

	// Policies belong to workspaces, so none can govern the installation.
	if chain != installation {
		err := handler.gate.AdmitChange(ctx, tx, access.Change{
			Workspace: chain,
			Action:    "audit.restart",
			Places:    []access.Place{{}},
			Content:   map[string]any{"code": reviewed.Code, "sequence": reviewed.Sequence, "reason": reason},
		})

		if err != nil {
			return err
		}
	}

	trust, err := handler.sealer.ring.Trust(ctx, tx)

	if err != nil {
		return err
	}

	principal := access.Current(ctx)
	actor := ledger.Actor{Kind: string(principal.Kind), Name: principal.Name}

	if id := principal.Identifier(); id != nil {
		actor.ID = id.String()
	}

	_, err = handler.sealer.begin(ctx, tx, chain, current, trust, restart{
		cause: ledger.CauseReview, reason: reason, actor: actor, problem: &reviewed,
	})

	return err
}
