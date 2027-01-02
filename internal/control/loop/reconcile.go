package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	inventories "github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	// claimPeriod outlasts any reconciliation. A target whose server disappeared is taken over after it.
	claimPeriod = 5 * time.Minute

	claimMargin = 30 * time.Second

	firstDelay = time.Minute

	lastDelay = time.Hour

	extendedReason = "Live changes that the policy does not let Runtime publish by itself."
)

// errClaim means that another server took the target over.
var errClaim = errors.New("another server works on this live change target")

// claim is the right to reconcile one target until it expires.
type claim struct {
	target target

	id uuid.UUID

	touched int64

	attempts int

	revision int64

	policies int64
}

// policyStamp changes whenever a policy of the workspace does. Deleting one adds a version and keeps the row.
const policyStamp = "(SELECT coalesce(sum(p.version), 0) + count(*) FROM policies p WHERE p.workspace_id = t.workspace_id)"

// ReconcileNext works on one target that is due and returns false when none is. A failure delays the target, for longer
// each time, and never blocks another one.
func (handler *Handler) ReconcileNext(ctx context.Context) (bool, error) {
	ctx = access.Attach(ctx, principal)
	claimed, err := handler.claimTarget(ctx, nil)

	if err != nil || claimed == nil {
		return false, err
	}

	limited, cancel := context.WithTimeout(ctx, claimPeriod-claimMargin)

	defer cancel()

	next, failure := handler.reconcileTarget(limited, *claimed)

	if errors.Is(failure, errClaim) {
		return true, nil
	}

	return true, errors.Join(failure, handler.releaseClaim(ctx, *claimed, next, failure))
}

// claimTarget takes a due target, or the given one whether it is due or not. It returns nil when there is none or
// another server has it. Every server ends its own claims, so one that expired belonged to a server that stopped in the
// middle of its work, and makes the target due.
func (handler *Handler) claimTarget(ctx context.Context, wanted *target) (*claim, error) {
	statement := `
		WITH chosen AS (
			SELECT t.application_id, t.environment_id, w.revision, ` + policyStamp + ` AS policies
			FROM loop_targets t JOIN workspaces w ON w.id = t.workspace_id
			WHERE (t.claimed_until IS NULL OR t.claimed_until < now())
				AND CASE WHEN $1::uuid IS NOT NULL THEN t.application_id = $1 AND t.environment_id = $2
					ELSE t.due_at <= now() OR t.claimed_until IS NOT NULL OR (t.attempts = 0 AND (
						((t.revision <> w.revision OR t.policies <> ` + policyStamp + `) AND EXISTS (
							SELECT 1 FROM loop_changes c WHERE c.application_id = t.application_id
								AND c.environment_id = t.environment_id AND c.current AND c.state IN ('observed', 'pending',
								'held', 'conflict', 'proposed', 'suppressed')
							UNION ALL
							SELECT 1 FROM instances i JOIN discovery_files f ON f.instance_id = i.id
							WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
								AND f.adoption IN ('waiting', 'held', 'proposed')
						)) OR EXISTS (
							SELECT 1 FROM loop_changes c JOIN proposals p ON p.id = c.proposal_id
							WHERE c.application_id = t.application_id AND c.environment_id = t.environment_id
								AND c.state = 'proposed' AND p.state <> 'open'
							UNION ALL
							SELECT 1 FROM instances i JOIN discovery_files f ON f.instance_id = i.id
							JOIN proposals p ON p.draft_id = f.adoption_draft_id
							WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
								AND f.adoption = 'proposed' AND p.state <> 'open' AND NOT EXISTS (
									SELECT 1 FROM proposals o WHERE o.draft_id = p.draft_id AND o.state = 'open'
								)
						) OR (t.suspended_at IS NOT NULL AND EXISTS (
							SELECT 1 FROM deployments d WHERE d.application_id = t.application_id
								AND d.environment_id = t.environment_id AND d.state = 'succeeded'
								AND d.created_at > t.suspended_at
						))
					)) END
			ORDER BY t.due_at NULLS LAST LIMIT 1 FOR UPDATE OF t SKIP LOCKED
		)
		UPDATE loop_targets t SET claim_id = $3, claimed_until = now() + $4 * interval '1 second'
		FROM chosen WHERE t.application_id = chosen.application_id AND t.environment_id = chosen.environment_id
		RETURNING t.workspace_id, t.application_id, t.environment_id, t.touched, t.attempts, chosen.revision,
			chosen.policies`

	var application, environment *uuid.UUID

	if wanted != nil {
		application, environment = &wanted.application, &wanted.environment
	}

	claimed := &claim{id: uuid.New()}

	row := handler.pool.QueryRow(ctx, statement, application, environment, claimed.id, claimPeriod.Seconds())

	err := row.Scan(
		&claimed.target.workspace, &claimed.target.application, &claimed.target.environment, &claimed.touched,
		&claimed.attempts, &claimed.revision, &claimed.policies,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim Loop target: %w", err)
	}

	return claimed, nil
}

// releaseClaim records what the reconciliation covered. Something that arrived in the meantime makes the target due at
// once.
func (handler *Handler) releaseClaim(ctx context.Context, claim claim, next time.Time, failure error) error {
	const finish = `
		UPDATE loop_targets SET claim_id = NULL, claimed_until = NULL, attempts = 0, revision = $4, policies = $5,
			due_at = CASE WHEN touched = $6 THEN $7::timestamptz
				ELSE least(due_at, coalesce($7::timestamptz, due_at)) END
		WHERE application_id = $1 AND environment_id = $2 AND claim_id = $3`

	const delay = `
		UPDATE loop_targets SET claim_id = NULL, claimed_until = NULL, attempts = attempts + 1,
			due_at = now() + $4 * interval '1 second'
		WHERE application_id = $1 AND environment_id = $2 AND claim_id = $3`

	target := claim.target
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimMargin)

	defer cancel()

	var err error

	if failure == nil {
		_, err = handler.pool.Exec(
			ctx, finish, target.application, target.environment, claim.id, claim.revision, claim.policies,
			claim.touched, optionalTime(next),
		)
	} else {
		wait := min(lastDelay, firstDelay<<min(claim.attempts, 10))

		_, err = handler.pool.Exec(ctx, delay, target.application, target.environment, claim.id, wait.Seconds())
	}

	if err != nil {
		return fmt.Errorf("release Loop target: %w", err)
	}

	return nil
}

func optionalTime(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}

	return &at
}

// hold locks the target and confirms that this server still has it.
func (claim claim) hold(ctx context.Context, tx pgx.Tx) error {
	const statement = `
		SELECT claim_id IS NOT DISTINCT FROM $3 AND claimed_until > now() FROM loop_targets
		WHERE application_id = $1 AND environment_id = $2 FOR UPDATE`

	var held bool

	row := tx.QueryRow(ctx, statement, claim.target.application, claim.target.environment, claim.id)

	if err := row.Scan(&held); err != nil {
		return fmt.Errorf("lock Loop target: %w", err)
	}

	if !held {
		return errClaim
	}

	return nil
}

// reconcileTarget brings every open change of a target in line with current configuration and policy. It returns when to
// look again, or zero when only something new makes that worthwhile.
func (handler *Handler) reconcileTarget(ctx context.Context, claim claim) (time.Time, error) {
	var changes []change
	var suspended bool

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		if err := handler.absorbDrafts(ctx, tx, claim.target); err != nil {
			return err
		}

		if err := handler.dropStrays(ctx, tx, claim.target); err != nil {
			return err
		}

		suspended, err = handler.reviewSuspension(ctx, tx, claim.target)

		if err != nil {
			return err
		}

		changes, err = readOpen(ctx, tx, claim.target)

		return err
	})

	if err != nil {
		return time.Time{}, err
	}

	if suspended {
		return time.Time{}, errors.Join(
			handler.holdAll(ctx, claim, changes), handler.requestUploads(ctx, claim.target, plan{}),
		)
	}

	waiting, next, err := handler.advanceChoices(ctx, claim, uuid.Nil)

	if err != nil {
		return time.Time{}, err
	}

	var planned plan

	err = handler.readStage(ctx, func(tx pgx.Tx) error {
		now, err := readClock(ctx, tx)

		if err != nil {
			return err
		}

		changes, err := readOpen(ctx, tx, claim.target)

		if err != nil {
			return err
		}

		// What a person decided waits for the agent, and policy must not overtake it.
		changes = slices.DeleteFunc(changes, func(change change) bool { return waiting[change.ID] })
		planned, err = handler.planTarget(ctx, tx, claim.target, changes, now)

		if !next.IsZero() {
			planned.wait(next)
		}

		return err
	})

	if err != nil {
		return time.Time{}, err
	}

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		moves, err := confirmMoves(ctx, tx, planned.moves)

		if err != nil {
			return err
		}

		if err := handler.moveAll(ctx, tx, moves); err != nil {
			return err
		}

		if err := handler.requestSecrets(ctx, tx, planned.requests); err != nil {
			return err
		}

		target := claim.target

		return inventories.RecordAdoptions(ctx, tx, target.workspace, target.destination(), planned.rulings)
	})

	if err != nil {
		return time.Time{}, err
	}

	if err := handler.requestUploads(ctx, claim.target, planned); err != nil {
		return time.Time{}, err
	}

	refused, err := handler.publishDirect(ctx, claim, planned.direct)

	if err != nil {
		return time.Time{}, err
	}

	return planned.next, handler.proposeRest(ctx, claim, append(planned.proposed, refused...), planned.settling)
}

// readOpen returns the current changes that Loop decides about. What a person proposed belongs to that proposal.
func readOpen(ctx context.Context, source database.Source, target target) ([]change, error) {
	statement := selectChanges(true) + `
		LEFT JOIN drafts d ON d.id = c.draft_id
		WHERE c.application_id = $1 AND c.environment_id = $2 AND c.current
			AND c.state IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'suppressed', 'withheld')
			AND (c.state <> 'proposed' OR d.loop_application_id IS NOT NULL)
		ORDER BY c.path, c.instance_id`

	return readChanges(ctx, source, statement, target.application, target.environment)
}

// confirmMoves leaves out changes that newer content or a person's decision overtook.
func confirmMoves(ctx context.Context, tx pgx.Tx, moves []move) ([]move, error) {
	changes := make([]change, len(moves))

	for index, move := range moves {
		changes[index] = move.change
	}

	present, err := confirmChanges(ctx, tx, changes)

	return slices.DeleteFunc(moves, func(move move) bool { return !present[move.change.ID] }), err
}

// confirmChanges returns which of the changes are still as they were read. The target must be locked. A change whose draft
// was published, or whose proposal was decided, in the meantime is left to absorbDrafts. Otherwise the draft of a
// rejected proposal, which is open again, would be proposed a second time.
func confirmChanges(ctx context.Context, tx pgx.Tx, changes []change) (map[uuid.UUID]bool, error) {
	const statement = `
		SELECT c.id FROM loop_changes c JOIN unnest($1::uuid[], $2::text[], $3::text[]) AS seen (id, state, payload)
			ON seen.id = c.id AND seen.state = c.state AND seen.payload = c.payload
		WHERE c.current AND NOT EXISTS (SELECT 1 FROM drafts d WHERE d.id = c.draft_id AND d.state = 'published')
			AND NOT EXISTS (
				SELECT 1 FROM proposals p WHERE p.id = c.proposal_id AND p.state <> 'open' AND c.state = 'proposed'
			)`

	ids := make([]uuid.UUID, len(changes))
	states := make([]string, len(changes))
	payloads := make([]string, len(changes))

	for index, change := range changes {
		ids[index] = change.ID
		states[index] = string(change.State)
		payloads[index] = change.Payload
	}

	rows, err := tx.Query(ctx, statement, ids, states, payloads)

	if err != nil {
		return nil, fmt.Errorf("confirm live changes: %w", err)
	}

	found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("confirm live changes: %w", err)
	}

	present := make(map[uuid.UUID]bool, len(found))

	for _, id := range found {
		present[id] = true
	}

	return present, nil
}

// outcome is what became of a draft that holds live changes.
type outcome struct {
	draft uuid.UUID

	state generated.DraftState

	revision *int64

	own bool

	proposal *uuid.UUID

	decision *generated.ProposalState
}

// absorbable selects the changes c that the result of their draft can still alter. Replaced content only learns that it was
// published after all. A change that was kept or rejected counts when a person's later decision put it into another draft
// than the one it was rejected with.
const absorbable = `(
	c.state IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'suppressed', 'withheld')
	OR (c.state = 'superseded' AND c.updated_at > now() - interval '30 days')
	OR (c.state IN ('rejected', 'kept') AND NOT EXISTS (
		SELECT 1 FROM proposals q WHERE q.id = c.proposal_id AND q.draft_id = c.draft_id
	))
)`

// absorbDrafts carries the result of every draft over to the changes and files in it. It also completes what a server that
// stopped after creating or publishing a draft did not record.
func (handler *Handler) absorbDrafts(ctx context.Context, tx pgx.Tx, target target) error {
	const statement = `
		SELECT d.id, d.state, d.revision, d.loop_application_id IS NOT NULL, p.id, p.state
		FROM drafts d LEFT JOIN LATERAL (
			SELECT p.id, p.state FROM proposals p WHERE p.draft_id = d.id ORDER BY p.id DESC LIMIT 1
		) p ON true
		WHERE d.id IN (
			SELECT c.draft_id FROM loop_changes c WHERE c.application_id = $1 AND c.environment_id = $2
				AND c.draft_id IS NOT NULL AND ` + absorbable + `
		)`

	if err := rejoinProposal(ctx, tx, target); err != nil {
		return err
	}

	rows, err := tx.Query(ctx, statement, target.application, target.environment)

	if err != nil {
		return fmt.Errorf("read drafts of live changes: %w", err)
	}

	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (found outcome, err error) {
		err = row.Scan(&found.draft, &found.state, &found.revision, &found.own, &found.proposal, &found.decision)

		return found, err
	})

	if err != nil {
		return fmt.Errorf("read drafts of live changes: %w", err)
	}

	for _, outcome := range found {
		if err := handler.absorbDraft(ctx, tx, target, outcome); err != nil {
			return err
		}

		if err := handler.discardDraft(ctx, tx, target, outcome); err != nil {
			return err
		}
	}

	return inventories.AbsorbDrafts(ctx, tx, target.workspace, target.destination())
}

func (handler *Handler) absorbDraft(ctx context.Context, tx pgx.Tx, target target, outcome outcome) error {
	statement := selectChanges(false) + `
		WHERE c.application_id = $1 AND c.environment_id = $2 AND c.draft_id = $3 AND ` + absorbable + `
		ORDER BY c.id`

	changes, err := readChanges(ctx, tx, statement, target.application, target.environment, outcome.draft)

	if err != nil {
		return err
	}

	remainders, err := readRemainders(ctx, tx, outcome.draft)

	if err != nil {
		return err
	}

	rules, err := handler.readRules(ctx, tx, target, changes)

	if err != nil {
		return err
	}

	moves := make([]move, 0, len(changes))

	for _, change := range changes {
		if !outcome.concerns(change) {
			continue
		}

		held := outcome.restore(change, remainders)
		next, changed := outcome.describe(held, rules[change.ID])

		if !changed {
			continue
		}

		next.remains = next.state == generated.LoopPublished && len(held.Conflicts) > 0 && change.Current
		moves = append(moves, move{change: change, verdict: next})

		// The keys that were left out are still undecided, so the change goes on as a conflict about them.
		if next.remains {
			moves = append(moves, change.continueWith(next, deref(held.Reason), held.Conflicts))
		}
	}

	return handler.moveAll(ctx, tx, moves)
}

// continueWith keeps a change open after its other keys were published, about the keys that were left out.
func (change change) continueWith(published verdict, reason string, places []string) move {
	change.State = published.state
	change.Reason = optional(published.reason)
	change.Message = optional(published.message)
	change.Ruling = optional(published.ruling)

	if reason == partlyWithheld {
		return move{change: change, verdict: inspection{}.protect(places).verdict}
	}

	return move{change: change, verdict: inspection{}.conflict(
		places, "The source changed in the same place since the release.",
	).verdict}
}

// discardDraft ends a person's draft that a server wrote for their decision and did not get to use. One that its author has
// edited since, or that had a proposal, is theirs.
func (handler *Handler) discardDraft(ctx context.Context, tx pgx.Tx, target target, outcome outcome) error {
	const release = "UPDATE loop_changes SET draft_id = NULL WHERE draft_id = $1"

	if outcome.own || outcome.state != generated.Open || outcome.proposal != nil {
		return nil
	}

	discarded, err := handler.drafts.DiscardUnused(ctx, tx, target.workspace, outcome.draft)

	if err != nil || !discarded {
		return err
	}

	if _, err := tx.Exec(ctx, release, outcome.draft); err != nil {
		return fmt.Errorf("release live changes: %w", err)
	}

	return nil
}

// remainder is what a draft leaves undecided in one change.
type remainder struct {
	reason *string

	message *string

	conflicts []string
}

// recordRemainders stores what a draft leaves undecided in the changes that it was just made from.
func recordRemainders(ctx context.Context, tx pgx.Tx, draft uuid.UUID, moves []move) error {
	const clear = "DELETE FROM loop_draft_changes WHERE draft_id = $1"

	const record = `
		INSERT INTO loop_draft_changes (workspace_id, draft_id, change_id, reason, message, conflicts)
		VALUES ($1, $2, $3, nullif($4, ''), nullif($5, ''), coalesce($6::text[], '{}'))`

	if _, err := tx.Exec(ctx, clear, draft); err != nil {
		return fmt.Errorf("clear undecided keys of draft: %w", err)
	}

	for _, move := range moves {
		_, err := tx.Exec(
			ctx, record, move.change.Workspace, draft, move.change.ID, move.verdict.reason, move.verdict.message,
			move.verdict.conflicts,
		)

		if err != nil {
			return fmt.Errorf("record undecided keys of draft: %w", err)
		}
	}

	return nil
}

func readRemainders(ctx context.Context, tx pgx.Tx, draft uuid.UUID) (map[uuid.UUID]remainder, error) {
	const statement = "SELECT change_id, reason, message, conflicts FROM loop_draft_changes WHERE draft_id = $1"

	rows, err := tx.Query(ctx, statement, draft)

	if err != nil {
		return nil, fmt.Errorf("read undecided keys of draft: %w", err)
	}

	remainders := map[uuid.UUID]remainder{}

	var change uuid.UUID
	var found remainder

	_, err = pgx.ForEachRow(rows, []any{&change, &found.reason, &found.message, &found.conflicts}, func() error {
		remainders[change] = found

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read undecided keys of draft: %w", err)
	}

	return remainders, nil
}

// restore returns a change as it stands in the draft. The row itself may not say yet what the draft leaves undecided, or
// say it about another draft. Drafts of earlier versions have no record, so the row counts for them.
func (outcome outcome) restore(change change, remainders map[uuid.UUID]remainder) change {
	found, recorded := remainders[change.ID]

	if !recorded {
		return change
	}

	// Once the change is in the proposal, its message is the reason that somebody gave.
	if change.State != generated.LoopProposed || !equalPointers(change.Proposal, outcome.proposal) {
		change.Message = found.message
	}

	change.Reason = found.reason
	change.Conflicts = found.conflicts

	return change
}

// concerns reports whether the outcome can alter a change that somebody or something has settled already.
func (outcome outcome) concerns(change change) bool {
	switch change.State {
	case generated.LoopSuperseded:
		return outcome.state == generated.Published
	case generated.LoopRejected, generated.LoopKept:
		return outcome.state == generated.Published || deref(outcome.decision) == generated.ProposalOpen
	}

	return true
}

// describe returns what a change of the draft becomes, and false when it stays as it is.
func (outcome outcome) describe(change change, rule rule) (verdict, bool) {
	undecided := verdict{state: generated.LoopPending}

	// Without its content, a change has nothing to wait for.
	if change.State == generated.LoopWithheld {
		undecided = verdict{state: change.State, reason: deref(change.Reason)}
	}

	switch {
	case outcome.state == generated.Published:
		published := verdict{
			state: generated.LoopPublished, draft: &outcome.draft, proposal: outcome.proposal,
			revision: outcome.revision, ruling: tolerate, carried: true, closed: !change.Current,
		}

		// Nothing goes on about the keys that were left out of replaced content, so they stay named here.
		if !change.Current {
			published.conflicts = change.Conflicts
		}

		return published, true
	case outcome.decision == nil:
		// A draft without a proposal was meant to be published at once, and was not.
		return undecided, true
	case *outcome.decision == generated.ProposalOpen:
		proposed := verdict{
			state: generated.LoopProposed, draft: &outcome.draft, proposal: outcome.proposal, ruling: tolerate,
			reason: deref(change.Reason), message: deref(change.Message), conflicts: change.Conflicts,
		}

		if rule.drift == generated.DriftRestore {
			proposed.ruling = ""
		}

		return proposed, true
	case *outcome.decision == generated.ProposalRejected:
		rejected := verdict{
			state: generated.LoopRejected, reason: "proposal_rejected", draft: &outcome.draft, proposal: outcome.proposal,
		}

		// Rejecting applies at once what policy provides for the end of a tolerated change.
		if rule.followUp == generated.FollowRestore || rule.drift == generated.DriftRestore {
			rejected.ruling = restore
		}

		return rejected, true
	default:
		return undecided, true
	}
}

// dropStrays ends changes of instances that were removed or that another machine took over.
func (handler *Handler) dropStrays(ctx context.Context, tx pgx.Tx, target target) error {
	statement := selectChanges(false) + `
		JOIN instances i ON i.id = c.instance_id
		WHERE c.application_id = $1 AND c.environment_id = $2 AND c.current
			AND c.state IN ('observed', 'pending', 'held', 'conflict', 'suppressed', 'withheld')
			AND (i.removed_at IS NOT NULL OR i.placement <> c.placement)`

	strays, err := readChanges(ctx, tx, statement, target.application, target.environment)

	if err != nil {
		return err
	}

	moves := make([]move, len(strays))

	for index, stray := range strays {
		moves[index] = move{change: stray, verdict: verdict{
			state: generated.LoopSuperseded, reason: "instance_moved", closed: true,
		}}
	}

	return handler.moveAll(ctx, tx, moves)
}

// reviewSuspension ends a suspension once a later deployment was verified, and returns whether one remains.
func (handler *Handler) reviewSuspension(ctx context.Context, tx pgx.Tx, target target) (bool, error) {
	const statement = `
		SELECT t.suspended_at IS NOT NULL, coalesce((
			SELECT d.id FROM deployments d WHERE d.application_id = t.application_id
				AND d.environment_id = t.environment_id AND d.state = 'succeeded' AND d.created_at > t.suspended_at
			ORDER BY d.created_at DESC LIMIT 1
		), '00000000-0000-0000-0000-000000000000')
		FROM loop_targets t WHERE t.application_id = $1 AND t.environment_id = $2`

	var suspended bool
	var deployment uuid.UUID

	err := tx.QueryRow(ctx, statement, target.application, target.environment).Scan(&suspended, &deployment)

	if err != nil {
		return false, fmt.Errorf("read suspension: %w", err)
	}

	if !suspended || deployment == uuid.Nil {
		return suspended, nil
	}

	return false, handler.resumeTarget(
		ctx, tx, target, "deployment_verified", "A later deployment succeeded, so the files are complete again.",
	)
}

// holdAll keeps every change and new file of a suspended target back and withdraws Loop's own proposal.
func (handler *Handler) holdAll(ctx context.Context, claim claim, changes []change) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		if err := handler.retractDraft(ctx, tx, claim.target, "Live changes were suspended."); err != nil {
			return err
		}

		moves := []move{}

		for _, change := range changes {
			if change.State != generated.LoopObserved && change.State != generated.LoopWithheld {
				moves = append(moves, move{change: change, verdict: verdict{
					state: generated.LoopHeld, reason: "suspended",
					message: "Live changes are suspended for this application and environment.",
				}})
			}
		}

		moves, err := confirmMoves(ctx, tx, moves)

		if err != nil {
			return err
		}

		if err := handler.moveAll(ctx, tx, moves); err != nil {
			return err
		}

		return inventories.SuspendAdoptions(ctx, tx, claim.target.workspace, claim.target.destination())
	})
}

func (handler *Handler) retractDraft(ctx context.Context, tx pgx.Tx, target target, comment string) error {
	draft, _, err := findOwn(ctx, tx, target, generated.Submitted)

	if err != nil || draft == uuid.Nil {
		return err
	}

	return handler.proposals.RetractProposal(ctx, tx, target.workspace, draft, comment)
}

// findOwn returns Loop's draft of a target in a state, and the digest of what it was made from. The ID is zero when
// there is none, and the database allows no second one.
func findOwn(
	ctx context.Context,
	source database.Source,
	target target,
	state generated.DraftState,
) (uuid.UUID, string, error) {
	const statement = `
		SELECT id, coalesce(provenance->>'digest', '') FROM drafts
		WHERE loop_application_id = $1 AND loop_environment_id = $2 AND state = $3`

	var draft uuid.UUID
	var digest string

	err := source.QueryRow(ctx, statement, target.application, target.environment, state).Scan(&draft, &digest)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", nil
	}

	if err != nil {
		return uuid.Nil, "", fmt.Errorf("read draft of Loop: %w", err)
	}

	return draft, digest, nil
}

func (handler *Handler) entrust(ctx context.Context, target target, items []item) context.Context {
	contributors := map[string][]uuid.UUID{}
	variables := map[string]string{}
	files := map[string]bool{}

	for _, item := range items {
		item.contribute(contributors)

		for _, offer := range item.offers {
			files[offer.Path] = true
		}

		for _, adopted := range item.adoptions {
			variables[adopted.name] = item.path
		}
	}

	return configuration.Entrust(ctx, mandate{
		handler: handler, target: target, instances: contributors, variables: variables, files: files,
	})
}

// publishDirect publishes items in one revision. It returns the ones that need an approval, which are all or none.
func (handler *Handler) publishDirect(ctx context.Context, claim claim, items []item) ([]item, error) {
	if len(items) == 0 {
		return nil, nil
	}

	entrusted := handler.entrust(ctx, claim.target, items)
	draft, err := handler.composeItems(entrusted, claim, items, generated.Open)

	// Without a draft, the content changed in the meantime and the target is already due again.
	if err == nil && draft != uuid.Nil {
		_, err = handler.drafts.Publish(entrusted, configuration.Request{
			Workspace: claim.target.workspace, Draft: draft, Origin: configuration.OriginLoop,
		})
	}

	if err == nil {
		return nil, handler.settleDrafts(ctx, claim)
	}

	var refused *fault.Error

	// The open draft stays and is used again, for the proposal or by the next attempt.
	if errors.As(err, &refused) && refused.Code == "approval_required" {
		return items, handler.returnItems(ctx, claim)
	}

	if !permanent(err) {
		return nil, fmt.Errorf("publish live changes: %w", err)
	}

	if len(items) == 1 {
		return nil, handler.refuseItems(ctx, claim, items, err)
	}

	// One of them is at fault, and the others need not wait for it.
	unapproved := []item{}

	for index := range items {
		rest, err := handler.publishDirect(ctx, claim, items[index:index+1])

		if err != nil {
			return nil, err
		}

		unapproved = append(unapproved, rest...)
	}

	return unapproved, nil
}

// returnItems takes what Loop's proposal already holds out of the open draft that publication refused.
func (handler *Handler) returnItems(ctx context.Context, claim claim) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		return rejoinProposal(ctx, tx, claim.target)
	})
}

// rejoinProposal returns proposed changes and files from an open draft of Loop, where an attempt to publish them had put
// them, to the draft of their proposal. Left there, no decision about the proposal would reach them. It does not matter
// whether the proposal is still open. The target must be locked.
func rejoinProposal(ctx context.Context, tx pgx.Tx, target target) error {
	const statement = `
		UPDATE loop_changes c SET draft_id = p.draft_id FROM proposals p, drafts d
		WHERE c.application_id = $1 AND c.environment_id = $2 AND c.state = 'proposed' AND p.id = c.proposal_id
			AND d.id = c.draft_id AND d.id <> p.draft_id AND d.loop_application_id IS NOT NULL AND d.state <> 'published'`

	if _, err := tx.Exec(ctx, statement, target.application, target.environment); err != nil {
		return fmt.Errorf("return live changes to their proposal: %w", err)
	}

	return inventories.ReturnOffers(ctx, tx, target.workspace, target.destination())
}

// permanent reports whether an error says that a change can never be made as it is, and not that the moment was wrong.
func permanent(err error) bool {
	var refused *fault.Error

	return errors.As(err, &refused) &&
		(refused.Status == http.StatusForbidden || refused.Status == http.StatusUnprocessableEntity)
}

// refuseItems holds changes and files that publication found a fault with which the evaluation could not see.
func (handler *Handler) refuseItems(ctx context.Context, claim claim, items []item, failure error) error {
	var refused *fault.Error

	if !errors.As(failure, &refused) {
		return failure
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		// A change that was refused before it reached a draft still has the state that it was read with.
		statement := selectChanges(false) + `
			WHERE c.id = ANY ($1) AND c.current
				AND c.state IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'suppressed', 'withheld')`
		changes, err := readChanges(ctx, tx, statement, listIDs(listChanges(items)))

		if err != nil {
			return err
		}

		moves := make([]move, len(changes))

		for index, change := range changes {
			moves[index] = move{change: change, verdict: verdict{
				state: generated.LoopHeld, reason: refused.Code, message: refused.Message,
			}}
		}

		if err := handler.moveAll(ctx, tx, moves); err != nil {
			return err
		}

		return refuseFiles(ctx, tx, claim.target, items, detain(refused.Code, refused.Message))
	})
}

func (handler *Handler) settleDrafts(ctx context.Context, claim claim) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		return handler.absorbDrafts(ctx, tx, claim.target)
	})
}

// proposeRest makes Loop's proposal hold exactly the items. Without any, the proposal ends.
func (handler *Handler) proposeRest(ctx context.Context, claim claim, items []item, settling bool) error {
	draft, digest, err := findOwn(ctx, handler.pool, claim.target, generated.Submitted)

	if err != nil {
		return err
	}

	if draft != uuid.Nil && digest == digestItems(items) {
		return handler.attachItems(ctx, claim, items, draft)
	}

	// Newer content may be about to replace what the proposal holds. Changing it once spares its reviewers.
	if draft != uuid.Nil && settling {
		return nil
	}

	if len(items) == 0 {
		if draft == uuid.Nil {
			return nil
		}

		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			if err := claim.hold(ctx, tx); err != nil {
				return err
			}

			return handler.retractDraft(ctx, tx, claim.target, "Nothing in it is changed any more.")
		})
	}

	ctx = handler.entrust(ctx, claim.target, items)
	state := generated.Open

	if draft != uuid.Nil {
		state = generated.Submitted
	}

	draft, err = handler.composeItems(ctx, claim, items, state)

	if permanent(err) {
		return handler.refuseItems(ctx, claim, items, err)
	}

	if err != nil || draft == uuid.Nil {
		return err
	}

	if state == generated.Open {
		if _, err := handler.proposals.ProposeDraft(ctx, claim.target.workspace, draft, extendedReason); err != nil {
			return fmt.Errorf("propose live changes: %w", err)
		}
	}

	return handler.settleDrafts(ctx, claim)
}

// attachItems records that Loop's proposal holds the items when its draft was made from exactly these, but they do not say
// so. The content under review stays the same, so approvals still count.
func (handler *Handler) attachItems(ctx context.Context, claim claim, items []item, draft uuid.UUID) error {
	target, changes, offers := claim.target, listChanges(items), slices.Clone(listOffers(items))

	detached := slices.ContainsFunc(changes, func(change change) bool {
		return change.State != generated.LoopProposed
	}) || slices.ContainsFunc(offers, func(offer inventories.Offer) bool {
		return offer.Adoption.State != generated.AdoptionProposed
	})

	if !detached {
		return nil
	}

	// The proposal imported these files before, so this is no other import.
	for index := range offers {
		offers[index].Adoption.Draft = draft
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		present, err := confirmChanges(ctx, tx, changes)

		if err != nil {
			return err
		}

		current, _, err := findOwn(ctx, tx, target, generated.Submitted)

		if err != nil {
			return err
		}

		if len(present) < len(changes) || current != draft {
			return errOvertaken
		}

		if err := handler.moveAll(ctx, tx, placeItems(items, draft)); err != nil {
			return err
		}

		assigned, err := inventories.AssignOffers(ctx, tx, target.workspace, target.destination(), draft, offers)

		if err != nil {
			return err
		}

		if !assigned {
			return errOvertaken
		}

		return handler.absorbDrafts(ctx, tx, target)
	})

	if errors.Is(err, errOvertaken) {
		return handler.repeatTarget(ctx, claim)
	}

	return err
}

// placeItems returns the moves that put the changes of the items into a draft.
func placeItems(items []item, draft uuid.UUID) []move {
	moves := []move{}

	for _, item := range items {
		for _, change := range item.changes {
			waiting := item.waiting()
			waiting.draft = &draft

			if change.State == generated.LoopProposed {
				waiting.state = change.State
				waiting.proposal = change.Proposal
				waiting.ruling = deref(change.Ruling)
			}

			moves = append(moves, move{change: change, verdict: waiting})
		}
	}

	return moves
}

// composeItems writes the items to Loop's draft in a state, and creates an open one if there is none. It returns zero
// when a change or file was overtaken.
func (handler *Handler) composeItems(
	ctx context.Context,
	claim claim,
	items []item,
	state generated.DraftState,
) (uuid.UUID, error) {
	target := claim.target
	changes := listChanges(items)

	var draft uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		present, err := confirmChanges(ctx, tx, changes)

		if err != nil || len(present) < len(changes) {
			return err
		}

		existing, _, err := findOwn(ctx, tx, target, state)

		if err != nil {
			return err
		}

		if existing == uuid.Nil && state == generated.Submitted {
			return nil
		}

		if existing != uuid.Nil {
			if err := vacateDraft(ctx, tx, target, existing, items); err != nil {
				return err
			}
		}

		draft, err = handler.composeDraft(ctx, tx, existing, target, items)

		if err != nil {
			return err
		}

		moves := placeItems(items, draft)

		if err := recordRemainders(ctx, tx, draft, moves); err != nil {
			return err
		}

		if err := handler.moveAll(ctx, tx, moves); err != nil {
			return err
		}

		assigned, err := inventories.AssignOffers(
			ctx, tx, target.workspace, target.destination(), draft, listOffers(items),
		)

		if err != nil {
			return err
		}

		if !assigned {
			return errOvertaken
		}

		if state == generated.Submitted {
			return handler.proposals.ExtendProposal(ctx, tx, target.workspace, draft)
		}

		return nil
	})

	if errors.Is(err, errOvertaken) {
		return uuid.Nil, handler.repeatTarget(ctx, claim)
	}

	if err != nil || draft == uuid.Nil {
		return uuid.Nil, err
	}

	// A second attempt within this reconciliation must recognise the rows that this one wrote.
	for _, item := range items {
		for index := range item.changes {
			change := &item.changes[index]

			waiting := item.waiting()

			change.Draft = &draft
			change.Reason = optional(waiting.reason)
			change.Message = optional(waiting.message)
			change.Violations = nil
			change.Conflicts = waiting.conflicts

			if change.State != generated.LoopProposed {
				change.State = waiting.state
			}
		}

		for index := range item.offers {
			item.offers[index].Adoption.Draft = draft
		}
	}

	return draft, nil
}

// vacateDraft takes everything but the items out of a draft of Loop that is about to hold only these. Otherwise, whatever
// else the draft held before would count as published with it.
func vacateDraft(ctx context.Context, tx pgx.Tx, target target, draft uuid.UUID, items []item) error {
	const statement = `
		UPDATE loop_changes SET draft_id = NULL WHERE draft_id = $1 AND state <> 'proposed' AND id <> ALL ($2)`

	if err := rejoinProposal(ctx, tx, target); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, statement, draft, listIDs(listChanges(items))); err != nil {
		return fmt.Errorf("release live changes from draft: %w", err)
	}

	return inventories.ReleaseOffers(ctx, tx, draft, listOffers(items))
}

// repeatTarget makes a target due again at once, after something changed that nobody reports to Loop.
func (handler *Handler) repeatTarget(ctx context.Context, claim claim) error {
	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		return touchTarget(ctx, tx, claim.target, 0)
	})
}

// composeDraft writes the items to a draft, or to a new one, and names it on their changes.
func (handler *Handler) composeDraft(
	ctx context.Context,
	tx pgx.Tx,
	draft uuid.UUID,
	target target,
	items []item,
) (uuid.UUID, error) {
	const record = "UPDATE loop_changes SET result = nullif($2, ''), draft_id = $3 WHERE id = ANY ($1)"

	const name = `
		SELECT s.name || ' (' || e.name || ')' FROM scopes s, environments e WHERE s.id = $1 AND e.id = $2`

	var title string

	if err := tx.QueryRow(ctx, name, target.application, target.environment).Scan(&title); err != nil {
		return uuid.Nil, fmt.Errorf("read name of target: %w", err)
	}

	stages, err := reserveSecrets(ctx, tx, target, items)

	if err != nil {
		return uuid.Nil, err
	}

	draft, err = handler.drafts.ComposeDraft(ctx, tx, draft, configuration.Composition{
		Workspace:  target.workspace,
		Title:      truncate("Live changes of "+title, 200),
		Changes:    listEntries(items),
		Stages:     stages,
		Authors:    authors(items),
		Provenance: provenance(items),
	})

	if err != nil {
		return uuid.Nil, err
	}

	for _, item := range items {
		if _, err := tx.Exec(ctx, record, listIDs(item.changes), item.result, draft); err != nil {
			return uuid.Nil, fmt.Errorf("record draft of live change: %w", err)
		}
	}

	return draft, nil
}

func truncate(content string, limit int) string {
	runes := []rune(content)

	if len(runes) <= limit {
		return content
	}

	return string(runes[:limit])
}

func listIDs(changes []change) []uuid.UUID {
	ids := make([]uuid.UUID, len(changes))

	for index, change := range changes {
		ids[index] = change.ID
	}

	return ids
}

// PruneChanges removes content some time after a decision, and closed records later. It also makes targets due whose
// instances are gone.
func (handler *Handler) PruneChanges(ctx context.Context) error {
	const purge = `
		UPDATE loop_changes SET patch = NULL, content = NULL, purged_at = now()
		WHERE updated_at < now() - interval '30 days' AND purged_at IS NULL
			AND state NOT IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'withheld', 'suppressed')`

	const remove = `
		DELETE FROM loop_changes WHERE updated_at < now() - interval '180 days' AND NOT current
			AND state NOT IN ('observed', 'pending', 'held', 'conflict', 'proposed', 'withheld', 'suppressed')`

	const revisit = `
		UPDATE loop_targets t SET due_at = now() WHERE t.due_at IS NULL AND EXISTS (
			SELECT 1 FROM loop_changes c JOIN instances i ON i.id = c.instance_id
			WHERE c.application_id = t.application_id AND c.environment_id = t.environment_id AND c.current
				AND c.state IN ('observed', 'pending', 'held', 'conflict', 'suppressed', 'withheld')
				AND (i.removed_at IS NOT NULL OR i.placement <> c.placement)
		)`

	// A secret without a version was reserved for a change that was never published. A discarded draft may still name it.
	const forget = `
		DELETE FROM secrets s WHERE s.latest_version = 0
			AND NOT EXISTS (SELECT 1 FROM secret_stages g WHERE g.secret_id = s.id)
			AND NOT EXISTS (SELECT 1 FROM draft_changes c WHERE c.secret_id = s.id)`

	for _, statement := range []string{purge, remove, revisit, forget} {
		if _, err := handler.pool.Exec(ctx, statement); err != nil {
			return fmt.Errorf("prune live changes: %w", err)
		}
	}

	return nil
}

// ResumeChanges makes targets due whose changes or files wait although nothing would look at them again. An interrupted
// publication of an earlier version could leave them like this. Any number of servers may call it.
func (handler *Handler) ResumeChanges(ctx context.Context) error {
	const statement = `
		WITH stranded AS (
			SELECT t.application_id, t.environment_id FROM loop_targets t
			WHERE t.due_at IS NULL AND t.claim_id IS NULL AND (EXISTS (
				SELECT 1 FROM loop_changes c WHERE c.application_id = t.application_id
					AND c.environment_id = t.environment_id AND c.current AND c.state = 'pending'
			) OR EXISTS (
				SELECT 1 FROM loop_changes c JOIN proposals p ON p.id = c.proposal_id
				WHERE c.application_id = t.application_id AND c.environment_id = t.environment_id
					AND c.state = 'proposed' AND c.draft_id <> p.draft_id
			) OR EXISTS (
				SELECT 1 FROM instances i JOIN discovery_files f ON f.instance_id = i.id
				WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
					AND i.removed_at IS NULL AND (f.adoption = 'waiting' OR (f.adoption = 'proposed' AND NOT EXISTS (
						SELECT 1 FROM proposals p WHERE p.draft_id = f.adoption_draft_id
					)))
			)) FOR UPDATE OF t SKIP LOCKED
		)
		UPDATE loop_targets t SET due_at = now(), touched = touched + 1 FROM stranded s
		WHERE t.application_id = s.application_id AND t.environment_id = s.environment_id`

	if _, err := handler.pool.Exec(ctx, statement); err != nil {
		return fmt.Errorf("resume stranded live changes: %w", err)
	}

	return nil
}
