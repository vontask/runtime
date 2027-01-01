package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// recordLimit bounds one batch. An agent with more to deliver sends several.
	recordLimit = 500

	pathLimit = 100
)

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// intake takes one batch of evidence into the audit log. Nothing an agent sends can stop its later evidence from being
// taken: a record that cannot be believed is itself recorded, and its sequence counts as received.
type intake struct {
	tx pgx.Tx

	caller agentIdentity

	journal uuid.UUID

	now time.Time

	// sequence is the highest received so far. Everything before it was recorded, either as evidence or as a gap.
	sequence int64

	// loss is the digest of the last loss summary, which an agent repeats until it is acknowledged.
	loss string

	known map[int64]stamp

	fresh map[int64]stamp

	instances map[uuid.UUID]place

	operations map[uuid.UUID]place

	releases map[uuid.UUID]bool
}

// stamp is what is remembered of a received record.
type stamp struct {
	hash string

	// altered is true once the record has been reported as changed.
	altered bool
}

// place is where an instance belongs.
type place struct {
	instance uuid.UUID

	application uuid.UUID

	environment uuid.UUID
}

// reference holds the resources one record names, once they are known to belong to the agent.
type reference struct {
	place *place

	operation uuid.UUID

	release uuid.UUID
}

// acceptEvidence commits a batch together with what it acknowledges. It ignores leases, because evidence says what
// happened and not what was allowed.
func (handler *Handler) acceptEvidence(
	ctx context.Context,
	caller agentIdentity,
	batch protocol.Batch,
) (protocol.Receipt, error) {
	journal, err := checkBatch(batch)

	if err != nil {
		return protocol.Receipt{}, err
	}

	var receipt protocol.Receipt

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		current := &intake{tx: tx, caller: caller, journal: journal, now: now, fresh: map[int64]stamp{}}

		if err := current.open(ctx); err != nil {
			return err
		}

		if err := current.load(ctx, batch.Records); err != nil {
			return err
		}

		for _, record := range batch.Records {
			if err := current.take(ctx, record); err != nil {
				return err
			}
		}

		if batch.Lost != nil {
			if err := current.lose(ctx, *batch.Lost); err != nil {
				return err
			}
		}

		receipt = protocol.Receipt{Sequence: current.sequence, Lost: batch.Lost != nil}

		return current.close(ctx)
	})

	if err != nil {
		return protocol.Receipt{}, err
	}

	return receipt, nil
}

func checkBatch(batch protocol.Batch) (uuid.UUID, error) {
	journal, err := uuid.Parse(batch.Journal)

	if err != nil {
		return uuid.Nil, fault.Invalid("The journal must be a UUID.")
	}

	if len(batch.Records) > recordLimit {
		return uuid.Nil, fault.Invalid(fmt.Sprintf("A batch can have at most %d records.", recordLimit))
	}

	last := int64(0)

	for _, record := range batch.Records {
		if record.Sequence <= last {
			return uuid.Nil, fault.Invalid("Records must be in order, with positive sequences that do not repeat.")
		}

		last = record.Sequence
	}

	return journal, nil
}

// open locks the agent, so its batches are taken one at a time and none is taken after it is revoked.
func (intake *intake) open(ctx context.Context) error {
	const lock = "SELECT id FROM agents WHERE id = $1 AND revoked_at IS NULL FOR NO KEY UPDATE"

	const find = "SELECT sequence, loss FROM agent_journals WHERE agent_id = $1 AND journal_id = $2"

	const last = `
		SELECT journal_id, sequence FROM agent_journals WHERE agent_id = $1
		ORDER BY received_at DESC, created_at DESC LIMIT 1`

	const insert = `
		INSERT INTO agent_journals (workspace_id, agent_id, journal_id, created_at, received_at)
		VALUES ($1, $2, $3, $4, $4)`

	var agent, former uuid.UUID
	var sequence int64

	err := intake.tx.QueryRow(ctx, lock, intake.caller.id).Scan(&agent)

	if errors.Is(err, pgx.ErrNoRows) {
		return refusedCredential()
	}

	if err != nil {
		return fmt.Errorf("lock agent: %w", err)
	}

	err = intake.tx.QueryRow(ctx, find, agent, intake.journal).Scan(&intake.sequence, &intake.loss)

	if err == nil {
		return nil
	}

	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read journal: %w", err)
	}

	err = intake.tx.QueryRow(ctx, last, agent).Scan(&former, &sequence)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read last journal: %w", err)
	}

	if err == nil {
		details := map[string]any{"previousJournalId": former, "lastSequence": sequence}

		if err := intake.report(ctx, "evidence.replaced", "journal_replaced", details); err != nil {
			return err
		}
	}

	return runStatement(
		ctx, intake.tx, "open journal", insert, intake.caller.workspace, agent, intake.journal, intake.now,
	)
}

// load reads everything the batch refers to, so that taking a record needs no further queries for most records.
func (intake *intake) load(ctx context.Context, records []protocol.Record) error {
	const stamps = `
		SELECT sequence, hash, altered FROM agent_evidence
		WHERE agent_id = $1 AND journal_id = $2 AND sequence = ANY ($3)`

	const instances = `
		SELECT i.id, i.id, i.application_id, i.environment_id FROM instances i
		WHERE i.workspace_id = $1 AND i.id = ANY ($3) AND (i.agent_id = $2
			OR EXISTS (SELECT 1 FROM operations o WHERE o.instance_id = i.id AND o.agent_id = $2))`

	const operations = `
		SELECT o.id, i.id, i.application_id, i.environment_id
		FROM operations o JOIN instances i ON i.id = o.instance_id
		WHERE o.workspace_id = $1 AND o.agent_id = $2 AND o.id = ANY ($3)`

	// An operation that ends at the same time then sees the evidence, or is seen to have ended. Operations are locked
	// in the same order everywhere.
	const overdue = `
		SELECT o.id FROM operations o
		WHERE o.workspace_id = $1 AND o.agent_id = $2 AND o.id = ANY ($3) AND EXISTS (
			SELECT 1 FROM operation_attempts a WHERE a.operation_id = o.id AND a.state = 'expired')
		ORDER BY o.id FOR NO KEY UPDATE OF o`

	const releases = `
		SELECT DISTINCT release_id FROM operations WHERE workspace_id = $1 AND agent_id = $2 AND release_id = ANY ($3)`

	sequences := []int64{}
	named := map[string][]uuid.UUID{"instance": {}, "operation": {}, "release": {}}

	for _, record := range records {
		sequences = append(sequences, record.Sequence-1, record.Sequence)

		for kind, text := range map[string]string{
			"instance": record.InstanceID, "operation": record.OperationID, "release": record.ReleaseID,
		} {
			if id, err := uuid.Parse(text); err == nil {
				named[kind] = append(named[kind], id)
			}
		}
	}

	rows, err := intake.tx.Query(ctx, stamps, intake.caller.id, intake.journal, sequences)

	if err != nil {
		return fmt.Errorf("read evidence: %w", err)
	}

	var sequence int64
	var seen stamp

	intake.known = map[int64]stamp{}

	_, err = pgx.ForEachRow(rows, []any{&sequence, &seen.hash, &seen.altered}, func() error {
		intake.known[sequence] = seen

		return nil
	})

	if err != nil {
		return fmt.Errorf("read evidence: %w", err)
	}

	intake.instances, err = intake.locate(ctx, instances, named["instance"])

	if err != nil {
		return err
	}

	intake.operations, err = intake.locate(ctx, operations, named["operation"])

	if err != nil {
		return err
	}

	_, err = collectRows(
		ctx, intake.tx, pgx.RowTo[uuid.UUID], "lock overdue operations", overdue,
		intake.caller.workspace, intake.caller.id, named["operation"],
	)

	if err != nil {
		return err
	}

	found, err := collectRows(
		ctx, intake.tx, pgx.RowTo[uuid.UUID], "read evidence releases", releases,
		intake.caller.workspace, intake.caller.id, named["release"],
	)

	if err != nil {
		return err
	}

	intake.releases = make(map[uuid.UUID]bool, len(found))

	for _, id := range found {
		intake.releases[id] = true
	}

	return nil
}

func (intake *intake) locate(ctx context.Context, statement string, ids []uuid.UUID) (map[uuid.UUID]place, error) {
	rows, err := intake.tx.Query(ctx, statement, intake.caller.workspace, intake.caller.id, ids)

	if err != nil {
		return nil, fmt.Errorf("read evidence references: %w", err)
	}

	var id uuid.UUID
	var item place

	found := make(map[uuid.UUID]place, len(ids))

	_, err = pgx.ForEachRow(rows, []any{&id, &item.instance, &item.application, &item.environment}, func() error {
		found[id] = item

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read evidence references: %w", err)
	}

	return found, nil
}

// take records one event, or records why it cannot be believed.
func (intake *intake) take(ctx context.Context, record protocol.Record) error {
	hash, err := protocol.HashRecord(record)

	if err != nil {
		return fault.Invalid("A record could not be encoded.")
	}

	intact := hash == record.Hash
	position := map[string]any{"sequence": record.Sequence}

	if seen, repeated := intake.known[record.Sequence]; repeated {
		if seen.altered || (intact && seen.hash == hash) {
			return nil
		}

		intake.stamp(record.Sequence, stamp{hash: seen.hash, altered: true})

		return intake.report(ctx, "evidence.altered", "repeat_altered", position)
	}

	if record.Sequence > intake.sequence+1 {
		missing := map[string]any{"firstSequence": intake.sequence + 1, "lastSequence": record.Sequence - 1}

		if err := intake.report(ctx, "evidence.missing", "sequence_gap", missing); err != nil {
			return err
		}
	}

	previous, certain := intake.known[record.Sequence-1]
	received := stamp{altered: !intact}

	if digestPattern.MatchString(record.Hash) {
		received.hash = record.Hash
	}

	intake.stamp(record.Sequence, received)

	intake.sequence = max(intake.sequence, record.Sequence)

	if !intact {
		return intake.report(ctx, "evidence.altered", "hash_mismatch", position)
	}

	if (certain || record.Sequence == 1) && previous.hash != record.Previous {
		if err := intake.report(ctx, "evidence.altered", "chain_broken", position); err != nil {
			return err
		}
	}

	if !recognises(record) {
		return intake.refuse(ctx, "event_unrecognised", position)
	}

	about, owned := intake.resolve(record)

	if !owned {
		return intake.refuse(ctx, "reference_refused", position)
	}

	confirmed, err := intake.confirmExchange(ctx, record, about)

	if err != nil {
		return err
	}

	if !confirmed {
		return intake.refuse(ctx, "provenance_mismatch", position)
	}

	return intake.write(ctx, record, about)
}

func parseIdentifier(text string) (uuid.UUID, bool) {
	id, err := uuid.Parse(text)

	return id, err == nil
}

// confirmExchange checks a takeover's exchange evidence against the recorded source and advances verification.
// Evidence from an older agent carries no exchange and is still accepted without changing the record.
func (intake *intake) confirmExchange(
	ctx context.Context,
	record protocol.Record,
	about reference,
) (bool, error) {
	exchange := record.Exchange

	if exchange == nil {
		return true, nil
	}

	if record.Action != protocol.ActionExchange || about.operation == uuid.Nil || record.Phase == protocol.PhaseObserved {
		return false, nil
	}

	verification := protocol.VerificationUnverified

	switch {
	case record.Phase == protocol.PhaseAnnounced:
		verification = protocol.VerificationPending
	case record.Phase == protocol.PhaseEnded && record.Outcome == protocol.StatusSucceeded:
		verification = protocol.VerificationVerified
	case record.Phase != protocol.PhaseEnded:
		return false, nil
	}

	if exchange.Verification != verification {
		return false, nil
	}

	sourceInstance, parsed := parseIdentifier(exchange.SourceInstanceID)

	if !parsed {
		return false, nil
	}

	const read = `
		SELECT source_instance_name, source_application_id, source_environment_id, source_agent_id,
			source_placement, source_provider, captured_at, verification
		FROM volume_takeovers
		WHERE workspace_id = $1 AND operation_id = $2 AND volume = $3
			AND source_instance_id = $4 AND source_volume = $5
		FOR UPDATE`

	var name, provider *string
	var application, environment, agent *uuid.UUID
	var placement *int64
	var captured time.Time
	var current string

	err := intake.tx.QueryRow(
		ctx, read, intake.caller.workspace, about.operation, exchange.Volume, sourceInstance, exchange.SourceVolume,
	).Scan(&name, &application, &environment, &agent, &placement, &provider, &captured, &current)

	found := true

	if errors.Is(err, pgx.ErrNoRows) {
		found, err = false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read takeover provenance: %w", err)
	}

	if !found {
		return false, nil
	}

	if exchange.Source != nil {
		source := exchange.Source

		if name == nil || application == nil || environment == nil || agent == nil || placement == nil ||
			provider == nil || source.AgentID != agent.String() || source.Placement != *placement ||
			source.InstanceName != *name || source.ApplicationID != application.String() ||
			source.EnvironmentID != environment.String() || source.Provider != *provider ||
			!source.CapturedAt.Equal(captured) || current == protocol.VerificationUnavailable {
			return false, nil
		}
	}

	if current == protocol.VerificationUnavailable {
		return false, nil
	}

	const update = `
		UPDATE volume_takeovers SET
			verification = CASE
				WHEN $6 = 'verified' THEN 'verified'
				WHEN $6 = 'unverified' AND verification = 'pending' THEN 'unverified'
				ELSE verification END,
			verified_at = CASE
				WHEN $6 = 'verified' THEN coalesce(verified_at, $7)
				ELSE verified_at END
		WHERE workspace_id = $1 AND operation_id = $2 AND volume = $3
			AND source_instance_id = $4 AND source_volume = $5`

	_, err = intake.tx.Exec(
		ctx, update, intake.caller.workspace, about.operation, exchange.Volume, sourceInstance, exchange.SourceVolume,
		verification, intake.now,
	)

	if err != nil {
		return false, fmt.Errorf("record exchange verification: %w", err)
	}

	return true, nil
}

func (intake *intake) stamp(sequence int64, received stamp) {
	intake.known[sequence] = received
	intake.fresh[sequence] = received
}

// recognises limits what an agent can put into the audit log to words this server knows.
func recognises(record protocol.Record) bool {
	if _, err := uuid.Parse(record.ID); err != nil {
		return false
	}

	switch record.Phase {
	case protocol.PhaseAnnounced, protocol.PhaseObserved:
		if record.Outcome != "" {
			return false
		}
	case protocol.PhaseEnded:
		if checkStatus(record.Outcome) != nil {
			return false
		}
	default:
		return false
	}

	return knownAction(record.Action)
}

func knownAction(action string) bool {
	if kind, found := strings.CutPrefix(action, protocol.ActionOperation); found {
		return slices.Contains([]protocol.Kind{
			protocol.KindDeploy, protocol.KindStart, protocol.KindStop, protocol.KindRestart, protocol.KindRemove,
			protocol.KindErase, protocol.KindReinstall, protocol.KindTakeover, protocol.KindRestore,
			protocol.KindRunHooks,
		}, protocol.Kind(kind))
	}

	if phase, found := strings.CutPrefix(action, protocol.ActionHook); found {
		return phase == release.PhaseChange || slices.Contains(release.ListPhases(), phase)
	}

	if name, found := strings.CutPrefix(action, protocol.ActionProcedure); found {
		return slices.Contains(release.ListProcedures(), name)
	}

	return slices.Contains([]string{
		protocol.ActionPromote, protocol.ActionRollback, protocol.ActionRecover, protocol.ActionResume,
		protocol.ActionDrift, protocol.ActionLost, protocol.ActionRegained, protocol.ActionPressure,
		protocol.ActionAltered, protocol.ActionFence, protocol.ActionErase, protocol.ActionExpire,
		protocol.ActionRebuild, protocol.ActionAdopt, protocol.ActionFile,
		protocol.ActionCrash, protocol.ActionExceed, protocol.ActionImage, protocol.ActionExchange,
		protocol.ActionPolicy, protocol.ActionRestore, protocol.ActionEscalate, protocol.ActionLapse,
		protocol.ActionComply, protocol.ActionQuarantine, protocol.ActionReadmit, protocol.ActionShutdown,
		protocol.ActionRetain, protocol.ActionMovedErase,
	}, action)
}

// resolve reports false when the record names something that never belonged to the agent.
func (intake *intake) resolve(record protocol.Record) (reference, bool) {
	var about reference

	if record.OperationID != "" {
		id, err := uuid.Parse(record.OperationID)
		found, exists := intake.operations[id]

		if err != nil || !exists {
			return reference{}, false
		}

		about.operation = id
		about.place = &found
	}

	if record.InstanceID != "" {
		id, err := uuid.Parse(record.InstanceID)
		found, exists := intake.instances[id]

		if err != nil || !exists || (about.place != nil && about.place.instance != id) {
			return reference{}, false
		}

		about.place = &found
	}

	if record.ReleaseID != "" {
		id, err := uuid.Parse(record.ReleaseID)

		if err != nil || !intake.releases[id] {
			return reference{}, false
		}

		about.release = id
	}

	return about, true
}

func (intake *intake) write(ctx context.Context, record protocol.Record, about reference) error {
	details := map[string]any{
		"journalId":  intake.journal,
		"sequence":   record.Sequence,
		"eventId":    uuid.MustParse(record.ID),
		"phase":      record.Phase,
		"count":      max(record.Count, 1),
		"connected":  record.Connected,
		"reportedAt": record.At.UTC(),
		// The agent's clock may be wrong, so this only helps a reader and decides nothing.
		"late": !record.Connected || intake.now.Sub(record.At) > protocol.ReportDeadline,
	}

	if record.Exchange != nil {
		exchange := map[string]any{
			"volume":           record.Exchange.Volume,
			"sourceInstanceId": record.Exchange.SourceInstanceID,
			"sourceVolume":     record.Exchange.SourceVolume,
			"verification":     record.Exchange.Verification,
		}

		if source := record.Exchange.Source; source != nil {
			exchange["source"] = source
		}

		details["exchange"] = exchange
	}

	entry := audit.Record{
		Workspace: intake.caller.workspace,
		Action:    record.Action,
		Kind:      "agent",
		Resource:  intake.caller.id,
		Outcome:   audit.Succeeded,
		Code:      checkCode(record.Code),
		Release:   about.release,
		Operation: about.operation,
		Details:   details,
	}

	if record.Attempt > 0 {
		details["attempt"] = record.Attempt
	}

	// The session's own record names the person and every path.
	if session, err := uuid.Parse(record.SessionID); err == nil {
		details["sessionId"] = session
	}

	if record.PolicyVersion > 0 {
		details["policyVersion"] = record.PolicyVersion
	}

	if policy, err := uuid.Parse(record.PolicyID); err == nil {
		details["policyId"] = policy
	}

	if record.Phase == protocol.PhaseEnded {
		details["status"] = record.Outcome

		if record.Outcome != protocol.StatusSucceeded {
			entry.Outcome = audit.Failed
		}
	}

	if about.place != nil {
		entry.Kind = "instance"
		entry.Resource = about.place.instance
		entry.Scope = about.place.application
		entry.Environment = &about.place.environment

		if err := intake.trace(ctx, record.Paths, about.place.instance, details); err != nil {
			return err
		}
	}

	// Nobody knows who changed a live file. The agent only found it.
	if record.Action == protocol.ActionDrift {
		ctx = access.Attach(ctx, access.Unknown)
		entry.Reporter = intake.caller.id
	}

	if err := audit.Write(ctx, intake.tx, entry); err != nil {
		return err
	}

	return intake.attest(ctx, record, about.operation)
}

// trace keeps paths of files that Runtime itself gave the instance. Any other path is only counted.
func (intake *intake) trace(
	ctx context.Context,
	reported []string,
	instance uuid.UUID,
	details map[string]any,
) error {
	const statement = `
		SELECT DISTINCT f.path FROM release_files f
		WHERE f.workspace_id = $1 AND f.path = ANY ($4) AND f.release_id IN (
			SELECT o.release_id FROM operations o WHERE o.instance_id = $2 AND o.agent_id = $3)
		ORDER BY f.path`

	paths := []string{}

	for _, path := range reported[:min(len(reported), pathLimit)] {
		if release.CheckPath(path) == nil {
			paths = append(paths, path)
		}
	}

	if len(reported) == 0 {
		return nil
	}

	managed, err := collectRows(
		ctx, intake.tx, pgx.RowTo[string], "read managed paths", statement,
		intake.caller.workspace, instance, intake.caller.id, paths,
	)

	if err != nil {
		return err
	}

	details["paths"] = managed

	if omitted := len(reported) - len(managed); omitted > 0 {
		details["pathsOmitted"] = omitted
	}

	return nil
}

// lose records events the agent could not keep. A summary that was already recorded is acknowledged again.
func (intake *intake) lose(ctx context.Context, lost protocol.Loss) error {
	content, err := json.Marshal(lost)

	if err != nil {
		return fault.Invalid("The loss summary could not be encoded.")
	}

	digest := release.HashContent(content)

	if digest == intake.loss {
		return nil
	}

	counts := map[string]int64{}

	for action, count := range lost.Counts {
		if !knownAction(action) {
			action = "unrecognised"
		}

		counts[action] += max(count, 0)
	}

	intake.loss = digest

	return intake.report(ctx, "evidence.lost", "journal_exhausted", map[string]any{
		"counts": counts, "firstReportedAt": lost.First.UTC(), "lastReportedAt": lost.Last.UTC(),
	})
}

// report records a fault in the evidence itself. Runtime found it, so the agent is the subject and not the actor.
func (intake *intake) report(ctx context.Context, action string, code string, details map[string]any) error {
	return intake.flag(ctx, action, code, audit.Failed, details)
}

func (intake *intake) refuse(ctx context.Context, code string, details map[string]any) error {
	return intake.flag(ctx, "evidence.refused", code, audit.Denied, details)
}

func (intake *intake) flag(
	ctx context.Context,
	action string,
	code string,
	result audit.Outcome,
	details map[string]any,
) error {
	combined := map[string]any{"journalId": intake.journal}

	for name, value := range details {
		combined[name] = value
	}

	return audit.Write(access.Attach(ctx, access.System), intake.tx, audit.Record{
		Workspace: intake.caller.workspace,
		Action:    action,
		Kind:      "agent",
		Resource:  intake.caller.id,
		Outcome:   result,
		Code:      code,
		Reporter:  intake.caller.id,
		Details:   combined,
	})
}

func (intake *intake) close(ctx context.Context) error {
	const store = `
		INSERT INTO agent_evidence (workspace_id, agent_id, journal_id, sequence, hash, altered)
		SELECT $1, $2, $3, item.sequence, item.hash, item.altered
		FROM unnest($4::bigint[], $5::text[], $6::boolean[]) AS item (sequence, hash, altered)
		ON CONFLICT (agent_id, journal_id, sequence) DO UPDATE SET altered = excluded.altered`

	const advance = `
		UPDATE agent_journals SET sequence = $3, loss = $4, received_at = $5 WHERE agent_id = $1 AND journal_id = $2`

	sequences := make([]int64, 0, len(intake.fresh))
	hashes := make([]string, 0, len(intake.fresh))
	alterations := make([]bool, 0, len(intake.fresh))

	for sequence, received := range intake.fresh {
		sequences = append(sequences, sequence)
		hashes = append(hashes, received.hash)
		alterations = append(alterations, received.altered)
	}

	err := runStatement(
		ctx, intake.tx, "store evidence", store, intake.caller.workspace, intake.caller.id, intake.journal, sequences,
		hashes, alterations,
	)

	if err != nil {
		return err
	}

	return runStatement(
		ctx, intake.tx, "advance journal", advance, intake.caller.id, intake.journal, intake.sequence, intake.loss,
		intake.now,
	)
}
