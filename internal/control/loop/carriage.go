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
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/patch"
)

// choicePatience is how long a decision waits for the agent. An agent that was offline can still answer then.
const choicePatience = 15 * time.Minute

// pending is a decision that waits, and whether the agent has answered it.
type pending struct {
	choice

	Answered bool `db:"answered"`
}

// carryNow carries out a batch whose values are all there. While something else works on the target, the batch stays
// with the next reconciliation.
func (handler *Handler) carryNow(ctx context.Context, target target, batch uuid.UUID) error {
	claimed, err := handler.awaitClaim(ctx, target)

	var refused *fault.Error

	if errors.As(err, &refused) && refused.Code == "loop_busy" {
		return nil
	}

	if err != nil {
		return err
	}

	limited, cancel := context.WithTimeout(ctx, claimPeriod-claimMargin)

	defer cancel()

	_, _, err = handler.advanceChoices(limited, *claimed, batch)

	if errors.Is(err, errClaim) {
		err = nil
	}

	return errors.Join(err, handler.abandonClaim(ctx, *claimed))
}

// advanceChoices carries out every decision of a target that needs nothing more, each batch as its author, or only the
// given one. It returns the changes that still wait, and when to look at them again.
func (handler *Handler) advanceChoices(
	ctx context.Context,
	claim claim,
	only uuid.UUID,
) (map[uuid.UUID]bool, time.Time, error) {
	const statement = `
		SELECT d.*, EXISTS (
			SELECT 1 FROM secret_stages g WHERE g.change_id = d.change_id AND g.reference = d.reference
				AND g.answered_at IS NOT NULL
		) AS answered
		FROM (` + selectChoices + `) d JOIN loop_changes c ON c.id = d.change_id
		WHERE d.state = 'waiting' AND c.application_id = $1 AND c.environment_id = $2
			AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR d.batch_id = $3)
		ORDER BY d.created_at, d.id`

	waiting := map[uuid.UUID]bool{}

	var next, now time.Time
	var rows []pending

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		if err := recoverChoices(ctx, tx, claim.target); err != nil {
			return err
		}

		found, err := tx.Query(ctx, statement, claim.target.application, claim.target.environment, only)

		if err != nil {
			return fmt.Errorf("read waiting decisions: %w", err)
		}

		rows, err = pgx.CollectRows(found, pgx.RowToStructByName[pending])

		if err != nil {
			return fmt.Errorf("read waiting decisions: %w", err)
		}

		now, err = readClock(ctx, tx)

		return err
	})

	if err != nil {
		return nil, next, err
	}

	batches := map[uuid.UUID][]pending{}
	order := []uuid.UUID{}

	for _, row := range rows {
		order = appendNew(order, row.Batch)
		batches[row.Batch] = append(batches[row.Batch], row)
	}

	for _, id := range order {
		ready, missing := []choice{}, []refusal{}

		for _, row := range batches[id] {
			if row.fetches() && !row.Answered {
				missing = append(missing, refusal{row.choice, obstacle{
					"agent_unanswered", "The agent did not deliver the credential in time. Check that it is connected.",
				}})
			} else {
				ready = append(ready, row.choice)
			}
		}

		if deadline := batches[id][0].Created.Add(choicePatience); len(missing) > 0 && now.Before(deadline) {
			for _, row := range batches[id] {
				waiting[row.Change] = true
			}

			if next.IsZero() || deadline.Before(next) {
				next = deadline
			}

			continue
		}

		if err := handler.refuseChoices(ctx, claim, missing); err != nil {
			return nil, next, err
		}

		if err := handler.carryBatch(ctx, claim, ready); err != nil {
			return nil, next, err
		}
	}

	return waiting, next, nil
}

// recoverChoices completes what a server that stopped after creating a draft did not record. A decision was carried out once
// its draft was published or proposed, whatever became of the proposal. A rejection reopens the draft, so its state alone
// does not tell.
func recoverChoices(ctx context.Context, tx pgx.Tx, target target) error {
	const statement = `
		UPDATE credential_decisions d SET
			state = CASE WHEN f.used THEN 'done' ELSE d.state END,
			draft_id = CASE WHEN f.used THEN d.draft_id END, revision = f.revision, proposal_id = f.proposal_id
		FROM (
			SELECT f.id, f.revision, p.id AS proposal_id, f.state = 'published' OR p.id IS NOT NULL AS used
			FROM drafts f LEFT JOIN LATERAL (
				SELECT p.id FROM proposals p WHERE p.draft_id = f.id ORDER BY p.id DESC LIMIT 1
			) p ON true
		) f, loop_changes c
		WHERE f.id = d.draft_id AND c.id = d.change_id AND d.state = 'waiting' AND c.application_id = $1
			AND c.environment_id = $2`

	if _, err := tx.Exec(ctx, statement, target.application, target.environment); err != nil {
		return fmt.Errorf("recover decisions about credentials: %w", err)
	}

	return nil
}

// refusal says why a stored decision cannot be carried out.
type refusal struct {
	choice choice

	obstacle obstacle
}

// refuseChoices ends decisions and erases the values that they waited for. Their changes return to what policy says.
func (handler *Handler) refuseChoices(ctx context.Context, claim claim, refusals []refusal) error {
	const settle = `
		UPDATE credential_decisions SET state = 'refused', code = $2, message = $3, draft_id = NULL
		WHERE id = $1 AND state = 'waiting'`

	const erase = "DELETE FROM secret_stages WHERE change_id = $1 AND reference = $2"

	if len(refusals) == 0 {
		return nil
	}

	ctx = access.Attach(ctx, principal)

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		for _, refusal := range refusals {
			choice, reason := refusal.choice, refusal.obstacle
			settled, err := tx.Exec(ctx, settle, choice.ID, reason.code, truncate(reason.message, textLimit))

			if err != nil {
				return fmt.Errorf("refuse decision about credential: %w", err)
			}

			if settled.RowsAffected() == 0 {
				continue
			}

			if choice.fetches() {
				if _, err := tx.Exec(ctx, erase, choice.Change, choice.Reference); err != nil {
					return fmt.Errorf("erase staged secret: %w", err)
				}
			}

			changes, err := readChanges(ctx, tx, selectChanges(false)+" WHERE c.id = $1", choice.Change)

			if err != nil {
				return err
			}

			choice.Code = &reason.code

			if err := auditChoice(ctx, tx, changes[0], choice, "loop.credential_refused"); err != nil {
				return err
			}
		}

		return touchTarget(ctx, tx, claim.target, 0)
	})
}

// parcel is what one batch does to one path.
type parcel struct {
	path string

	changes []change

	choices []choice

	item item

	// settled is set when configuration holds everything already.
	settled *verdict
}

// carriage collects the results while a batch is prepared.
type carriage struct {
	handler *Handler

	target target

	refusals []refusal
}

func (carriage *carriage) refuse(choices []choice, code string, message string) {
	for _, choice := range choices {
		carriage.refusals = append(carriage.refusals, refusal{choice, obstacle{code, message}})
	}
}

// fail refuses decisions because of an error, or returns the error when it is not about them.
func (carriage *carriage) fail(choices []choice, err error) error {
	var refused *fault.Error

	if !errors.As(err, &refused) || refused.Status >= http.StatusInternalServerError {
		return err
	}

	carriage.refuse(choices, refused.Code, refused.Message)

	return nil
}

// carryBatch brings the decisions of one request into one draft of their author, and publishes or proposes it.
func (handler *Handler) carryBatch(ctx context.Context, claim claim, choices []choice) error {
	if len(choices) == 0 {
		return nil
	}

	batch := &carriage{handler: handler, target: claim.target}
	ctx, known, err := handler.restoreAuthor(ctx, choices[0])

	if err != nil {
		return err
	}

	var parcels []parcel

	if known {
		err = handler.readStage(ctx, func(tx pgx.Tx) (err error) {
			parcels, err = batch.prepare(ctx, tx, choices)

			return err
		})

		if err != nil {
			batch.refusals = nil

			if err := batch.fail(choices, err); err != nil {
				return err
			}
		}
	} else {
		batch.refuse(choices, "author_unusable", "The access token that decided this was revoked or has expired.")
	}

	if err := handler.refuseChoices(ctx, claim, batch.refusals); err != nil {
		return err
	}

	return handler.carryParcels(ctx, claim, parcels)
}

// restoreAuthor attaches whoever decided, so that every check is about them. It returns false for a token that can no
// longer be used. A member who left has no grants.
func (handler *Handler) restoreAuthor(ctx context.Context, choice choice) (context.Context, bool, error) {
	const statement = `
		SELECT t.owner_id, u.name FROM tokens t JOIN users u ON u.id = t.owner_id
		WHERE t.id = $1 AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > now())`

	if current := access.Current(ctx); current.ID == choice.AuthorID && current.Kind == choice.AuthorKind {
		return ctx, true, nil
	}

	author := access.Principal{Kind: choice.AuthorKind, ID: choice.AuthorID, Name: choice.AuthorName}

	if author.Kind != access.KindToken && author.Kind != access.KindPlugin {
		return access.Attach(ctx, author), true, nil
	}

	author.Workspace = choice.Workspace

	if author.Kind == access.KindPlugin {
		author.Activation = author.ID

		return access.Attach(ctx, author), true, nil
	}

	err := handler.pool.QueryRow(ctx, statement, author.ID).Scan(&author.Owner, &author.OwnerName)

	if errors.Is(err, pgx.ErrNoRows) {
		return ctx, false, nil
	}

	if err != nil {
		return ctx, false, fmt.Errorf("read token: %w", err)
	}

	return access.Attach(ctx, author), true, nil
}

// prepare checks everything again that may have changed since the decisions, and compares them with current
// configuration.
func (carriage *carriage) prepare(ctx context.Context, tx pgx.Tx, choices []choice) ([]parcel, error) {
	if err := refuseSuspended(ctx, tx, carriage.target); err != nil {
		return nil, err
	}

	ids := []uuid.UUID{}

	for _, choice := range choices {
		ids = appendNew(ids, choice.Change)
	}

	changes, err := readPlaced(ctx, tx, ids, true)

	if err != nil {
		return nil, err
	}

	rules, err := carriage.handler.readRules(ctx, tx, carriage.target, changes)

	if err != nil {
		return nil, err
	}

	parcels, err := carriage.sortChoices(ctx, tx, choices, changes, rules)

	if err != nil || len(parcels) == 0 {
		return nil, err
	}

	evaluator, err := openEvaluator(ctx, tx, carriage.target, false)

	if err != nil {
		return nil, err
	}

	evaluator.vault = carriage.handler.vault
	evaluator.personal = true

	if err := evaluator.readStages(ctx, changes); err != nil {
		return nil, err
	}

	prepared, items := []parcel{}, []item{}

	for _, parcel := range parcels {
		usable, err := carriage.inspectParcel(ctx, evaluator, &parcel, combineRoutes(rules, parcel.changes))

		if err != nil {
			return nil, err
		}

		if !usable {
			continue
		}

		prepared = append(prepared, parcel)

		if parcel.settled == nil {
			items = append(items, parcel.item)
		}
	}

	refused := plan{}

	if _, err := evaluator.assessTogether(ctx, &refused, items); err != nil {
		return nil, err
	}

	for _, move := range refused.moves {
		index := slices.IndexFunc(prepared, func(parcel parcel) bool { return parcel.path == move.change.Path })

		if index >= 0 {
			carriage.refuse(prepared[index].choices, move.verdict.reason, move.verdict.message)

			prepared = slices.Delete(prepared, index, index+1)
		}
	}

	return prepared, nil
}

// sortChoices groups decisions by path and refuses those whose change or author no longer allows them.
func (carriage *carriage) sortChoices(
	ctx context.Context,
	tx pgx.Tx,
	choices []choice,
	changes []change,
	rules map[uuid.UUID]rule,
) ([]parcel, error) {
	standing := map[uuid.UUID][]choice{}

	for _, item := range choices {
		single := []choice{item}
		index := slices.IndexFunc(changes, func(change change) bool { return change.ID == item.Change })

		if index < 0 {
			carriage.refuse(single, "instance_moved", "The instance moved to another machine, or it was removed.")

			continue
		}

		change := changes[index]

		if barrier := checkChoice(change); barrier.code != "" {
			carriage.refuse(single, barrier.code, barrier.message)

			continue
		}

		if change.Digest != item.Digest {
			carriage.refuse(single, "content_changed", "The file changed since the decision.")

			continue
		}

		err := admitChoice(ctx, tx, change, item, rules[change.ID].route().place(carriage.target))

		if err == nil {
			standing[change.ID] = append(standing[change.ID], item)
		} else if err := carriage.fail(single, err); err != nil {
			return nil, err
		}
	}

	parcels := []parcel{}

	for _, change := range changes {
		chosen := standing[change.ID]

		if len(chosen) == 0 {
			continue
		}

		index := slices.IndexFunc(parcels, func(parcel parcel) bool { return parcel.path == change.Path })

		if index < 0 {
			index = len(parcels)
			parcels = append(parcels, parcel{path: change.Path})
		}

		parcels[index].changes = append(parcels[index].changes, change)
		parcels[index].choices = append(parcels[index].choices, chosen...)
	}

	return slices.DeleteFunc(parcels, func(parcel parcel) bool {
		reason := parcel.compareChanges(standing)

		if reason.code != "" {
			carriage.refuse(parcel.choices, reason.code, reason.message)
		}

		return reason.code != ""
	}), nil
}

// compareChanges returns why the changes of several instances cannot become one.
func (parcel parcel) compareChanges(standing map[uuid.UUID][]choice) obstacle {
	first := parcel.changes[0]

	for _, change := range parcel.changes[1:] {
		hidden := first.Form == generated.LoopFormWithheld && change.Form == first.Form &&
			slices.EqualFunc(listCredentials(change), listCredentials(first), credential.matches)

		if change.Payload != first.Payload && !hidden {
			return obstacle{"instances_diverge", "Choose one content for each path."}
		}

		alike := len(standing[change.ID]) == len(standing[first.ID])

		for _, item := range standing[change.ID] {
			alike = alike && slices.ContainsFunc(standing[first.ID], func(other choice) bool {
				other.Digest = item.Digest

				return slices.Equal(item.Key, other.Key) && item.matches(other)
			})
		}

		if !alike {
			return obstacle{"conflicting_decisions", "Decide the same about this file for every instance."}
		}
	}

	return obstacle{}
}

// inspectParcel turns the decisions about one path into a change of configuration. It returns false when nothing is left
// of them.
func (carriage *carriage) inspectParcel(
	ctx context.Context,
	evaluator *evaluator,
	parcel *parcel,
	route route,
) (bool, error) {
	wishes := []*wish{}

	for _, choice := range parcel.choices {
		if choice.Change == parcel.changes[0].ID {
			wishes = append(wishes, &wish{choice: choice})
		}
	}

	divergent, err := evaluator.readWishes(ctx, parcel.changes, wishes)

	if err != nil {
		return false, err
	}

	if len(divergent) > 0 {
		carriage.refuse(parcel.choices, "instances_diverge", "Instances hold different credentials. Decide about one of them.")

		return false, nil
	}

	found, err := evaluator.inspectChange(ctx, parcel.changes, route)

	if err != nil {
		return false, err
	}

	for _, wish := range wishes {
		if wish.refusal == nil {
			continue
		}

		parcel.choices = slices.DeleteFunc(parcel.choices, func(item choice) bool {
			same := slices.Equal(item.Key, wish.Key)

			if same {
				carriage.refuse([]choice{item}, wish.refusal.reason, wish.refusal.message)
			}

			return same
		})
	}

	if len(parcel.choices) == 0 {
		return false, nil
	}

	if found.settled && found.verdict.state != generated.LoopPublished {
		carriage.refuse(parcel.choices, found.verdict.reason, found.verdict.message)

		return false, nil
	}

	if found.settled {
		parcel.settled = &found.verdict

		return true, nil
	}

	parcel.item = found.item
	parcel.item.protected, err = evaluator.listRemaining(ctx, parcel.changes[0], wishes, found.item.protected)

	return true, err
}

// listRemaining adds the changed secrets that nobody has decided about, which a change reports apart from its edit.
func (evaluator *evaluator) listRemaining(
	ctx context.Context,
	change change,
	wishes []*wish,
	protected []string,
) ([]string, error) {
	for _, found := range listFindings(change) {
		decided := slices.ContainsFunc(wishes, func(wish *wish) bool {
			return wish.refusal == nil && slices.Equal(wish.Key, found.key)
		})

		if found.reason == changedSecret && !decided {
			protected = appendNew(protected, patch.Conflict{Path: found.key}.String())
		}
	}

	file, exists := evaluator.bench.ReadFile(change.Path)

	if !exists {
		return protected, nil
	}

	return evaluator.dropSettled(ctx, change, text{content: file.Content}, protected)
}

// carryParcels publishes or proposes everything at once. If that is refused, each path is tried by itself, so that one
// does not hold back the others.
func (handler *Handler) carryParcels(ctx context.Context, claim claim, parcels []parcel) error {
	if len(parcels) == 0 {
		return nil
	}

	first := parcels[0].choices[0]
	batch := &carriage{handler: handler, target: claim.target}

	decided := &decision{
		workspace: claim.target.workspace, action: generated.LoopPublish, reason: first.Reason,
		verdicts: map[uuid.UUID]generated.LoopVerdict{},
	}

	if first.Action == generated.CredentialPropose {
		decided.action = generated.LoopPropose
	}

	items, moves, choices := []item{}, []move{}, []choice{}

	for _, parcel := range parcels {
		choices = append(choices, parcel.choices...)

		if parcel.settled == nil {
			items = append(items, parcel.item)

			continue
		}

		verdict := *parcel.settled
		verdict.decided = true

		for _, change := range parcel.changes {
			moves = append(moves, move{change: change, verdict: verdict})
		}
	}

	outcome := verdict{message: decided.reason, decided: true, ruling: tolerate}

	if len(items) == 0 {
		outcome.revision = parcels[0].settled.revision
	}

	if len(items) > 0 {
		err := handler.finishItems(ctx, claim, decided, items, choices, &outcome)

		var refused *fault.Error

		if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
			if len(parcels) == 1 {
				batch.refuse(choices, refused.Code, refused.Message)

				return handler.refuseChoices(ctx, claim, batch.refusals)
			}

			for index := range parcels {
				if err := handler.carryParcels(ctx, claim, parcels[index:index+1]); err != nil {
					return err
				}
			}

			return nil
		}

		if err != nil {
			return err
		}
	}

	for _, item := range items {
		for _, change := range item.changes {
			moves = append(moves, move{change: change, verdict: outcome.narrow(item)})
		}
	}

	decided.complete = func(tx pgx.Tx) error {
		return completeChoices(ctx, tx, choices, outcome)
	}

	return handler.concludeDecision(ctx, decided, claim.target, moves)
}

// narrow names the keys of an item that are still undecided.
func (verdict verdict) narrow(item item) verdict {
	waiting := item.waiting()

	verdict.reason = waiting.reason
	verdict.conflicts = waiting.conflicts

	if len(item.contested) > 0 {
		verdict.conflicts = append(slices.Clone(item.contested), item.protected...)
	}

	return verdict
}

// finishItems composes the draft and names it on the decisions before anything is published, so that another server can
// complete them.
func (handler *Handler) finishItems(
	ctx context.Context,
	claim claim,
	decided *decision,
	items []item,
	choices []choice,
	outcome *verdict,
) error {
	const assign = "UPDATE credential_decisions SET draft_id = $2 WHERE id = ANY ($1) AND state = 'waiting'"

	ids := make([]uuid.UUID, len(choices))

	for index, choice := range choices {
		ids[index] = choice.ID
	}

	draft, err := handler.assignDraft(ctx, claim, items)

	if err != nil {
		return err
	}

	outcome.draft = &draft
	_, err = handler.pool.Exec(ctx, assign, ids, draft)

	if err == nil {
		err = handler.finishDraft(ctx, decided, draft, outcome)
	}

	if err == nil {
		return nil
	}

	if failure := handler.undoDraft(ctx, claim.target, draft); failure != nil {
		return fmt.Errorf("undo draft: %w", failure)
	}

	if _, failure := handler.pool.Exec(context.WithoutCancel(ctx), assign, ids, nil); failure != nil {
		return fmt.Errorf("release decisions about credentials: %w", failure)
	}

	return err
}

func completeChoices(ctx context.Context, tx pgx.Tx, choices []choice, outcome verdict) error {
	const statement = `
		UPDATE credential_decisions SET state = 'done', draft_id = $2, proposal_id = $3, revision = $4
		WHERE id = ANY ($1) AND state = 'waiting'`

	ids := make([]uuid.UUID, len(choices))

	for index, choice := range choices {
		ids[index] = choice.ID
	}

	// The caller may have gone, but the revision or proposal exists.
	_, err := tx.Exec(
		context.WithoutCancel(ctx), statement, ids, outcome.draft, outcome.proposal, outcome.revision,
	)

	if err != nil {
		return fmt.Errorf("complete decisions about credentials: %w", err)
	}

	return nil
}
