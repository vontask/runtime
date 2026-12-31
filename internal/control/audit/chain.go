package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/ledger"
)

// installation is the chain of records that belong to no workspace. Any other chain has its workspace's ID.
var installation = uuid.Nil

const (
	lockWaiting = " FOR UPDATE"

	lockSkipping = " FOR UPDATE SKIP LOCKED"
)

// sealedColumns lists every column of audits, so a change to any of them breaks the chain. Keep it in step with entry.
const sealedColumns = `a.id, a.transaction::text, a.workspace_id, a.at, a.actor_kind, a.actor_id, a.actor_name,
	a.owner_id, a.owner_name, a.reporter_id, a.action, a.outcome, a.code, a.occurrences, a.repeats_id, a.resource_kind,
	a.resource_id, a.scope_id, to_json(a.lineage)::text, a.environment_id, a.revision, a.release_id, a.operation_id,
	a.policies::text, a.request_id, a.details::text`

// entry is a stored record. Every field is nil when the record itself is missing.
type entry struct {
	id *uuid.UUID

	transaction *string

	workspace *uuid.UUID

	at pgtype.Timestamptz

	kind *string

	actor *uuid.UUID

	name *string

	owner *uuid.UUID

	sponsor *string

	reporter *uuid.UUID

	action *string

	outcome *string

	code *string

	occurrences *int64

	repeats *uuid.UUID

	category *string

	resource *uuid.UUID

	scope *uuid.UUID

	lineage *string

	environment *uuid.UUID

	revision *int64

	release *uuid.UUID

	operation *uuid.UUID

	policies *string

	request *string

	details *string
}

func (entry *entry) targets() []any {
	return []any{
		&entry.id, &entry.transaction, &entry.workspace, &entry.at, &entry.kind, &entry.actor, &entry.name,
		&entry.owner, &entry.sponsor, &entry.reporter, &entry.action, &entry.outcome, &entry.code, &entry.occurrences,
		&entry.repeats, &entry.category, &entry.resource, &entry.scope, &entry.lineage, &entry.environment,
		&entry.revision, &entry.release, &entry.operation, &entry.policies, &entry.request, &entry.details,
	}
}

// encode returns the bytes that are hashed and exported. A column without a value has no member.
func (entry *entry) encode() ([]byte, error) {
	actor := map[string]any{}
	owner := map[string]any{}
	record := map[string]any{"version": int64(ledger.Version), "at": instant(entry.at), "actor": actor}

	insertText(actor, "kind", entry.kind)
	insertText(actor, "name", entry.name)
	insertID(actor, "id", entry.actor)
	insertText(owner, "name", entry.sponsor)
	insertID(owner, "id", entry.owner)

	if len(owner) > 0 {
		record["owner"] = owner
	}

	for name, value := range map[string]*uuid.UUID{
		"id":            entry.id,
		"workspaceId":   entry.workspace,
		"reporterId":    entry.reporter,
		"repeatsId":     entry.repeats,
		"resourceId":    entry.resource,
		"scopeId":       entry.scope,
		"environmentId": entry.environment,
		"releaseId":     entry.release,
		"operationId":   entry.operation,
	} {
		insertID(record, name, value)
	}

	for name, value := range map[string]*string{
		"transaction":  entry.transaction,
		"action":       entry.action,
		"outcome":      entry.outcome,
		"code":         entry.code,
		"resourceKind": entry.category,
		"requestId":    entry.request,
	} {
		insertText(record, name, value)
	}

	if entry.occurrences != nil {
		record["occurrences"] = *entry.occurrences
	}

	if entry.revision != nil {
		record["revision"] = *entry.revision
	}

	for name, value := range map[string]*string{
		"lineage": entry.lineage, "policies": entry.policies, "details": entry.details,
	} {
		if value == nil {
			continue
		}

		var document any

		decoder := json.NewDecoder(strings.NewReader(*value))

		decoder.UseNumber()

		if err := decoder.Decode(&document); err != nil {
			return nil, fmt.Errorf("decode audit %s: %w", name, err)
		}

		record[name] = document
	}

	return ledger.Encode(record), nil
}

func instant(at pgtype.Timestamptz) string {
	if at.InfinityModifier != pgtype.Finite {
		return at.InfinityModifier.String()
	}

	return ledger.Format(at.Time)
}

func insertText(record map[string]any, name string, value *string) {
	if value != nil {
		record[name] = *value
	}
}

func insertID(record map[string]any, name string, value *uuid.UUID) {
	if value != nil {
		record[name] = value.String()
	}
}

// seal is one stored link with the record it covers.
type seal struct {
	link ledger.Link

	entry entry
}

// readSeals returns up to a number of links after one sequence and up to another, in order.
func readSeals(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	after int64,
	through int64,
	limit int,
) ([]seal, error) {
	const statement = `
		SELECT s.sequence, s.hash, ` + sealedColumns + `
		FROM audit_seals s LEFT JOIN audits a ON a.id = s.audit_id
		WHERE s.chain = $1 AND s.sequence > $2 AND s.sequence <= $3 ORDER BY s.sequence LIMIT $4`

	rows, err := source.Query(ctx, statement, chain, after, through, limit)

	if err != nil {
		return nil, fmt.Errorf("read audit seals: %w", err)
	}

	seals, err := pgx.CollectRows(rows, scanSeal)

	if err != nil {
		return nil, fmt.Errorf("read audit seals: %w", err)
	}

	return seals, nil
}

func scanSeal(row pgx.CollectableRow) (seal, error) {
	var stored seal
	var hash []byte

	err := row.Scan(append([]any{&stored.link.Sequence, &hash}, stored.entry.targets()...)...)

	copy(stored.link.Hash[:], hash)

	return stored, err
}

// content returns the encoded record, or nil when it is missing.
func (seal seal) content() ([]byte, error) {
	if seal.entry.id == nil {
		return nil, nil
	}

	return seal.entry.encode()
}

// followSeal checks that a stored seal continues the chain.
func followSeal(link ledger.Link, stored seal) (ledger.Link, *ledger.Problem, error) {
	if stored.entry.id == nil && stored.link.Sequence == link.Sequence+1 {
		return link, &ledger.Problem{
			Code: ledger.CodeMissing, Sequence: stored.link.Sequence, Message: "A sealed record was deleted.",
		}, nil
	}

	content, err := stored.entry.encode()

	if err != nil {
		return link, nil, err
	}

	next, problem := link.Follow(stored.link, content)

	return next, problem, nil
}

// state is the stored condition of a chain. It is empty for a chain without records or settings.
type state struct {
	head ledger.Checkpoint

	retention *ledger.Checkpoint

	// incarnation identifies the database that last sealed the chain. It is empty before the first seal.
	incarnation string

	// witness is a link that a server remembers sealing and that is missing now.
	witness ledger.Link

	// fault is the problem that the latest verification found.
	fault *ledger.Problem
}

// readState returns false when the chain has no row, or when another transaction holds it and the lock clause skips it.
func readState(ctx context.Context, source database.Source, chain uuid.UUID, lock string) (state, bool, error) {
	const statement = `
		SELECT sequence, hash, signed_at, coalesce(key_id, ''), signature, retention_days, retention_at,
			coalesce(retention_key, ''), retention_signature, coalesce(incarnation, ''),
			coalesce(witness_sequence, 0), witness_hash, fault, coalesce(fault_sequence, 0)
		FROM audit_chains WHERE id = $1`

	var current state
	var hash, lost []byte
	var signed, changed *time.Time
	var days *int64
	var code *string
	var place int64

	head := ledger.Checkpoint{Purpose: ledger.PurposeHead, Chain: title(chain)}
	retention := ledger.Checkpoint{Purpose: ledger.PurposeRetention, Chain: title(chain)}

	err := source.QueryRow(ctx, statement+lock, chain).Scan(
		&head.Sequence,
		&hash,
		&signed,
		&head.KeyID,
		&head.Signature,
		&days,
		&changed,
		&retention.KeyID,
		&retention.Signature,
		&current.incarnation,
		&current.witness.Sequence,
		&lost,
		&code,
		&place,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return state{head: head}, false, nil
	}

	if err != nil {
		return state{}, false, fmt.Errorf("read audit chain: %w", err)
	}

	copy(head.Hash[:], hash)
	copy(current.witness.Hash[:], lost)

	if signed != nil {
		head.At = signed.UTC()
	}

	if code != nil {
		current.fault = &ledger.Problem{Code: *code, Sequence: place}
	}

	current.head = head

	if days == nil || changed == nil {
		return current, true, nil
	}

	retention.Sequence = *days
	retention.At = changed.UTC()
	current.retention = &retention

	return current, true, nil
}

// readCheckpoints returns the checkpoints of one purpose between two sequences, in order. It includes the second.
func readCheckpoints(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	purpose string,
	after int64,
	through int64,
) ([]ledger.Checkpoint, error) {
	const statement = `
		SELECT sequence, hash, at, key_id, signature FROM audit_checkpoints
		WHERE chain = $1 AND purpose = $2 AND sequence > $3 AND sequence <= $4 ORDER BY sequence, at`

	rows, err := source.Query(ctx, statement, chain, purpose, after, through)

	if err != nil {
		return nil, fmt.Errorf("read audit checkpoints: %w", err)
	}

	checkpoints, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ledger.Checkpoint, error) {
		var hash []byte
		var at pgtype.Timestamptz

		checkpoint := ledger.Checkpoint{Purpose: purpose, Chain: title(chain)}
		err := row.Scan(&checkpoint.Sequence, &hash, &at, &checkpoint.KeyID, &checkpoint.Signature)

		copy(checkpoint.Hash[:], hash)

		checkpoint.At = at.Time.UTC()

		return checkpoint, err
	})

	if err != nil {
		return nil, fmt.Errorf("read audit checkpoints: %w", err)
	}

	return checkpoints, nil
}

// readAnchor returns the checkpoint left by the latest pruning, or an empty one that precedes the first record. After a
// change of key the same pruning is signed again, and the newest signature that a key accepts counts.
func readAnchor(
	ctx context.Context,
	source database.Source,
	chain uuid.UUID,
	keys ledger.Keys,
) (ledger.Checkpoint, error) {
	anchors, err := readCheckpoints(ctx, source, chain, ledger.PurposePrune, 0, math.MaxInt64)

	if err != nil || len(anchors) == 0 {
		return ledger.Checkpoint{}, err
	}

	last := anchors[len(anchors)-1]

	for _, anchor := range slices.Backward(anchors) {
		if anchor.Sequence == last.Sequence && keys.Accepts(anchor, ledger.PurposePrune, title(chain)) {
			return anchor, nil
		}
	}

	return last, nil
}

func storeCheckpoint(ctx context.Context, tx pgx.Tx, chain uuid.UUID, checkpoint ledger.Checkpoint) error {
	const statement = `
		INSERT INTO audit_checkpoints (chain, purpose, sequence, hash, at, key_id, signature)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`

	_, err := tx.Exec(
		ctx,
		statement,
		chain,
		checkpoint.Purpose,
		checkpoint.Sequence,
		checkpoint.Hash[:],
		checkpoint.At,
		checkpoint.KeyID,
		checkpoint.Signature,
	)

	if err != nil {
		return fmt.Errorf("store audit checkpoint: %w", err)
	}

	return nil
}

func createChain(ctx context.Context, tx pgx.Tx, chain uuid.UUID) error {
	const statement = "INSERT INTO audit_chains (id) VALUES ($1) ON CONFLICT DO NOTHING"

	if _, err := tx.Exec(ctx, statement, chain); err != nil {
		return fmt.Errorf("create audit chain: %w", err)
	}

	return nil
}

// title names a chain in signatures, exports, and responses.
func title(chain uuid.UUID) string {
	if chain == installation {
		return ledger.Installation
	}

	return chain.String()
}

// owned returns the condition that selects a chain's records. The chain is the first parameter.
func owned(chain uuid.UUID) string {
	if chain == installation {
		return "a.workspace_id IS NULL AND $1::uuid IS NOT NULL"
	}

	return "a.workspace_id = $1"
}
