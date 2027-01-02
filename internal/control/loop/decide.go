package loop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/protections"
)

const (
	// claimPatience is how long a person's decision waits for a reconciliation to finish.
	claimPatience = 5 * time.Second

	claimRetry = 100 * time.Millisecond
)

// decision is one request to decide about changes, with the answer for each.
type decision struct {
	workspace uuid.UUID

	action generated.LoopDecisionAction

	reason string

	verdicts map[uuid.UUID]generated.LoopVerdict

	// complete records what else the decision settled, in the transaction that concludes it. It may be nil.
	complete func(tx pgx.Tx) error
}

func (decision *decision) refuse(id uuid.UUID, code string, message string) {
	decision.verdicts[id] = generated.LoopVerdict{ChangeID: id, Code: &code, Message: &message}
}

// fail answers for changes that an error concerns, or returns the error when it is not about them.
func (decision *decision) fail(changes []change, err error) error {
	var refused *fault.Error

	if !errors.As(err, &refused) || refused.Status >= http.StatusInternalServerError {
		return err
	}

	for _, change := range changes {
		if _, answered := decision.verdicts[change.ID]; !answered {
			decision.refuse(change.ID, refused.Code, refused.Message)
		}
	}

	return nil
}

func (handler *Handler) DecideLoopChanges(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.LoopDecision

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkReason(body.Reason); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigWrite); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	verdicts, err := handler.decideChanges(ctx, workspace, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.LoopDecisionResult{Items: verdicts})
}

func checkReason(reason string) error {
	if strings.TrimSpace(reason) == "" {
		return fault.Invalid("Give a reason.")
	}

	if strings.ContainsFunc(reason, func(letter rune) bool {
		return unicode.IsControl(letter) && letter != '\n' && letter != '\t' && letter != '\r'
	}) {
		return fault.Invalid("Text cannot contain control characters.")
	}

	return nil
}

func (handler *Handler) decideChanges(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.LoopDecision,
) ([]generated.LoopVerdict, error) {
	statement := selectChanges(false) + `
		WHERE c.workspace_id = $1 AND c.id = ANY ($2)
			AND ` + access.ScopedClause(ctx, "c.application_id", "c.environment_id", 3) + `
		ORDER BY c.application_id, c.environment_id, c.path, c.instance_id`

	subject := access.Subject(ctx)

	changes, err := readChanges(
		ctx, handler.pool, statement, workspace, body.ChangeIds, subject, access.Allowed(ctx, access.ConfigRead),
	)

	if err != nil {
		return nil, err
	}

	decided := &decision{
		workspace: workspace, action: body.Action, reason: body.Reason,
		verdicts: map[uuid.UUID]generated.LoopVerdict{},
	}

	groups := map[target][]change{}
	permitted := map[target]bool{}
	order := []target{}

	for _, change := range changes {
		target := change.target()

		if !slices.Contains(order, target) {
			order = append(order, target)

			if permitted[target], err = handler.admitDecision(ctx, target, body.Action); err != nil {
				return nil, err
			}
		}

		if !permitted[target] {
			decided.refuse(change.ID, "forbidden", "You may not decide this for the application and environment.")

			continue
		}

		if body.Action == generated.LoopPublish || body.Action == generated.LoopPropose {
			hidden, err := hidesPath(ctx, handler.pool, change)

			if err != nil {
				return nil, err
			}

			if hidden {
				decided.refuse(change.ID, protections.CodeProtected, "The file is protected, and you may not read it.")

				continue
			}
		}

		groups[target] = append(groups[target], change)
	}

	for _, target := range order {
		if len(groups[target]) == 0 {
			continue
		}

		if body.Action == generated.LoopPublish || body.Action == generated.LoopPropose {
			err = handler.carryDecision(ctx, decided, target, groups[target])
		} else {
			err = handler.ruleChanges(ctx, decided, target, groups[target])
		}

		if err != nil {
			return nil, err
		}
	}

	handler.wakeUp()

	verdicts := []generated.LoopVerdict{}
	answered := map[uuid.UUID]bool{}

	for _, id := range body.ChangeIds {
		if answered[id] {
			continue
		}

		answered[id] = true

		if _, known := decided.verdicts[id]; !known {
			decided.refuse(id, "not_found", "There is no such change, or you may not see it.")
		}

		verdicts = append(verdicts, decided.verdicts[id])
	}

	return verdicts, nil
}

func (handler *Handler) admitDecision(
	ctx context.Context,
	target target,
	action generated.LoopDecisionAction,
) (bool, error) {
	held, err := access.Held(ctx, handler.pool, access.Request{
		Workspace: target.workspace, Scope: target.application, Environment: &target.environment,
	})

	if err != nil {
		return false, err
	}

	return slices.Contains(held, access.ConfigWrite) &&
		(action != generated.LoopPublish || slices.Contains(held, access.ConfigPublish)), nil
}

// checkDecision returns why a change cannot be decided this way, or an empty code. Own is true for one in Loop's own
// proposal.
func checkDecision(change change, action generated.LoopDecisionAction, own bool) (string, string) {
	carried := action == generated.LoopPublish || action == generated.LoopPropose
	physical := action == generated.LoopRestore || action == generated.LoopKeep

	switch {
	case !change.Current || change.State == generated.LoopPublished || change.State == generated.LoopRestored ||
		change.State == generated.LoopSuperseded:
		return "change_closed", "This change is already settled, or the file has newer content."
	case change.State == generated.LoopProposed && (carried || !own):
		return "in_proposal", "This change is part of an open change request. Decide about the change request."
	case change.Form == generated.LoopFormWithheld && !physical:
		return "content_withheld", "The content of this change never left the machine. Restore or keep it."
	case change.Purged != nil && !physical:
		return "content_expired", "The content of this change is no longer stored."
	case change.Draft != nil && change.State != generated.LoopProposed && change.open():
		return "loop_busy", "Runtime is publishing this change at the moment. Try again."
	}

	return "", ""
}

// ruleChanges records decisions that need no draft: keeping, restoring, or looking again.
func (handler *Handler) ruleChanges(
	ctx context.Context,
	decided *decision,
	target target,
	changes []change,
) error {
	accepted := []move{}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockTarget(ctx, tx, target); err != nil {
			return err
		}

		current, own, err := readDecidable(ctx, tx, changes, false)

		if err != nil {
			return err
		}

		for _, change := range current {
			if code, message := checkDecision(change, decided.action, own[change.ID]); code != "" {
				decided.refuse(change.ID, code, message)

				continue
			}

			if err := auditDecision(ctx, tx, decided, change); err != nil {
				return err
			}

			accepted = append(accepted, move{change: change, verdict: decided.rule()})
		}

		if len(accepted) == 0 {
			return nil
		}

		if err := handler.moveAll(ctx, tx, accepted); err != nil {
			return err
		}

		return touchTarget(ctx, tx, target, 0)
	})

	if err != nil {
		return err
	}

	for _, move := range accepted {
		decided.verdicts[move.change.ID] = generated.LoopVerdict{
			ChangeID: move.change.ID, Accepted: true, State: &move.verdict.state,
		}
	}

	return nil
}

func (decision *decision) rule() verdict {
	ruled := verdict{decided: true, message: decision.reason}

	switch decision.action {
	case generated.LoopKeep:
		ruled.state = generated.LoopKept
		ruled.ruling = tolerate
	case generated.LoopRestore:
		ruled.state = generated.LoopRejected
		ruled.reason = "restore_requested"
		ruled.ruling = restore
	default:
		ruled.state = generated.LoopPending
	}

	return ruled
}

// readDecidable reads the changes again, and which of them are in a draft of Loop's own.
func readDecidable(
	ctx context.Context,
	source database.Source,
	changes []change,
	content bool,
) ([]change, map[uuid.UUID]bool, error) {
	const statement = `
		SELECT c.id FROM loop_changes c JOIN drafts d ON d.id = c.draft_id
		WHERE c.id = ANY ($1) AND d.loop_application_id IS NOT NULL`

	ids := listIDs(changes)
	current, err := readChanges(ctx, source, selectChanges(content)+" WHERE c.id = ANY ($1) ORDER BY c.path, c.id", ids)

	if err != nil {
		return nil, nil, err
	}

	rows, err := source.Query(ctx, statement, ids)

	if err != nil {
		return nil, nil, fmt.Errorf("read proposals of live changes: %w", err)
	}

	found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, nil, fmt.Errorf("read proposals of live changes: %w", err)
	}

	own := make(map[uuid.UUID]bool, len(found))

	for _, id := range found {
		own[id] = true
	}

	return current, own, nil
}

func auditDecision(ctx context.Context, tx pgx.Tx, decided *decision, change change) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace:   change.Workspace,
		Action:      "loop.decided",
		Kind:        "loop_change",
		Resource:    change.ID,
		Scope:       change.Application,
		Environment: &change.Environment,
		Release:     change.Release,
		Details: map[string]any{
			"action": decided.action, "reason": decided.reason, "path": change.Path, "instanceId": change.Instance,
		},
	})
}

// carryDecision turns changes into a draft of the caller, and publishes or proposes it. All that belong to one target
// become one revision or proposal.
func (handler *Handler) carryDecision(
	ctx context.Context,
	decided *decision,
	target target,
	changes []change,
) error {
	claim, err := handler.awaitClaim(ctx, target)

	if err != nil {
		return decided.fail(changes, err)
	}

	limited, cancel := context.WithTimeout(ctx, claimPeriod-claimMargin)

	defer cancel()

	err = handler.carryChanges(limited, decided, *claim, changes)

	return errors.Join(err, handler.abandonClaim(ctx, *claim))
}

func (handler *Handler) awaitClaim(ctx context.Context, target target) (*claim, error) {
	deadline := time.Now().Add(claimPatience)

	for {
		claimed, err := handler.claimTarget(ctx, &target)

		if err != nil || claimed != nil {
			return claimed, err
		}

		if time.Now().After(deadline) {
			return nil, fault.Conflict(
				"loop_busy", "Runtime is working on this application and environment at the moment. Try again.",
			)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(claimRetry):
		}
	}
}

// abandonClaim leaves the target due, because other changes of it may agree with what was published just now.
func (handler *Handler) abandonClaim(ctx context.Context, claim claim) error {
	const statement = `
		UPDATE loop_targets SET claim_id = NULL, claimed_until = NULL, touched = touched + 1,
			due_at = CASE WHEN attempts = 0 THEN now() ELSE due_at END
		WHERE application_id = $1 AND environment_id = $2 AND claim_id = $3`

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimMargin)

	defer cancel()

	target := claim.target

	if _, err := handler.pool.Exec(ctx, statement, target.application, target.environment, claim.id); err != nil {
		return fmt.Errorf("release Loop target: %w", err)
	}

	return nil
}

func (handler *Handler) carryChanges(
	ctx context.Context,
	decided *decision,
	claim claim,
	changes []change,
) error {
	items, settled, wishes, err := handler.prepareDecision(ctx, decided, claim.target, changes)

	if err != nil {
		return decided.fail(changes, err)
	}

	stored, err := handler.requestChosen(ctx, decided, wishes)

	if err != nil {
		return err
	}

	if stored {
		for _, wish := range wishes {
			delete(decided.verdicts, wish.Reference)
		}

		items, settled, _, err = handler.prepareDecision(ctx, decided, claim.target, changes)

		if err != nil {
			return decided.fail(changes, err)
		}
	}

	if len(items) == 0 {
		return handler.concludeDecision(ctx, decided, claim.target, settled)
	}

	chosen := listChanges(items)
	draft, err := handler.assignDraft(ctx, claim, items)

	if err != nil {
		return decided.fail(chosen, err)
	}

	outcome := verdict{message: decided.reason, draft: &draft, decided: true, ruling: tolerate}

	if err := handler.finishDraft(ctx, decided, draft, &outcome); err != nil {
		return errors.Join(decided.fail(chosen, err), handler.undoDraft(ctx, claim.target, draft))
	}

	for _, item := range items {
		result := outcome

		// The credentials of the file are still undecided once the rest of it was published.
		if len(item.protected) > 0 {
			result.reason = partlyWithheld
			result.conflicts = item.protected
		}

		for _, change := range item.changes {
			settled = append(settled, move{change: change, verdict: result})
		}
	}

	return handler.concludeDecision(ctx, decided, claim.target, settled)
}

// assignDraft composes the caller's draft and names it on the changes, so that a server that stops now leaves nothing
// that another one cannot complete.
func (handler *Handler) assignDraft(ctx context.Context, claim claim, items []item) (uuid.UUID, error) {
	var draft uuid.UUID

	chosen := listChanges(items)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := claim.hold(ctx, tx); err != nil {
			return err
		}

		present, err := confirmChanges(ctx, tx, chosen)

		if err != nil {
			return err
		}

		if len(present) < len(chosen) {
			return fault.Conflict("change_closed", "A file changed again in the meantime. Look at the newer change.")
		}

		draft, err = handler.composeDraft(ctx, tx, uuid.Nil, claim.target, items)

		if err != nil {
			return err
		}

		moves := []move{}

		for _, item := range items {
			for _, change := range item.changes {
				moves = append(moves, move{change: change, verdict: item.waiting().narrow(item)})
			}
		}

		return recordRemainders(ctx, tx, draft, moves)
	})

	return draft, err
}

// prepareDecision compares the changes with current configuration. A person's choice settles what Loop leaves open, but
// not what is invalid.
func (handler *Handler) prepareDecision(
	ctx context.Context,
	decided *decision,
	target target,
	changes []change,
) ([]item, []move, []assets.Wish, error) {
	items, settled := []item{}, []move{}

	var wishes []assets.Wish

	err := handler.readStage(ctx, func(tx pgx.Tx) error {
		groups, err := chooseGroups(ctx, tx, decided, target, changes)

		if err != nil || len(groups) == 0 {
			return err
		}

		evaluator, err := openEvaluator(ctx, tx, target, true)

		if err != nil {
			return err
		}

		if err := evaluator.readUploads(ctx, handler, changes); err != nil {
			return err
		}

		rules, err := handler.readRules(ctx, tx, target, changes)

		if err != nil {
			return err
		}

		for _, path := range sortedKeys(groups) {
			found, err := evaluator.inspectChange(ctx, groups[path], rules[groups[path][0].ID].route())

			if err != nil {
				return err
			}

			if !found.settled {
				items = append(items, found.item)

				continue
			}

			for _, change := range groups[path] {
				if found.verdict.state != generated.LoopPublished {
					decided.refuse(change.ID, found.verdict.reason, found.verdict.message)

					continue
				}

				found.verdict.decided = true
				settled = append(settled, move{change: change, verdict: found.verdict})
			}
		}

		refused := plan{}
		wishes = evaluator.wishes

		items, err = evaluator.assessTogether(ctx, &refused, items)

		for _, move := range refused.moves {
			decided.refuse(move.change.ID, move.verdict.reason, move.verdict.message)
		}

		return err
	})

	return items, settled, wishes, err
}

// chooseGroups returns the changes that may be carried out by path, and answers for the others.
func chooseGroups(
	ctx context.Context,
	source database.Source,
	decided *decision,
	target target,
	changes []change,
) (map[string][]change, error) {
	if err := refuseSuspended(ctx, source, target); err != nil {
		return nil, err
	}

	current, own, err := readDecidable(ctx, source, changes, true)

	if err != nil {
		return nil, err
	}

	groups := map[string][]change{}

	for _, change := range current {
		if code, message := checkDecision(change, decided.action, own[change.ID]); code != "" {
			decided.refuse(change.ID, code, message)

			continue
		}

		groups[change.Path] = append(groups[change.Path], change)
	}

	for path, group := range groups {
		diverging := slices.ContainsFunc(group, func(change change) bool { return change.Payload != group[0].Payload })

		if !diverging {
			continue
		}

		for _, change := range group {
			decided.refuse(change.ID, "instances_diverge", "Choose one content for each path.")
		}

		delete(groups, path)
	}

	return groups, nil
}

func refuseSuspended(ctx context.Context, source database.Source, target target) error {
	const statement = `
		SELECT coalesce((SELECT suspended_at IS NOT NULL FROM loop_targets
			WHERE application_id = $1 AND environment_id = $2), false)`

	var suspended bool

	if err := source.QueryRow(ctx, statement, target.application, target.environment).Scan(&suspended); err != nil {
		return fmt.Errorf("read suspension: %w", err)
	}

	if suspended {
		return fault.Conflict("loop_suspended", "Live changes are suspended here. End the suspension first.")
	}

	return nil
}

// finishDraft publishes or proposes the caller's draft and completes the outcome.
func (handler *Handler) finishDraft(
	ctx context.Context,
	decided *decision,
	draft uuid.UUID,
	outcome *verdict,
) error {
	if decided.action == generated.LoopPropose {
		proposal, err := handler.proposals.ProposeDraft(ctx, decided.workspace, draft, decided.reason)

		if err != nil {
			return err
		}

		outcome.state = generated.LoopProposed
		outcome.proposal = &proposal

		return nil
	}

	revision, err := handler.drafts.Publish(ctx, configuration.Request{
		Workspace: decided.workspace, Draft: draft, Origin: configuration.OriginLoop, Message: &decided.reason,
	})

	if err != nil {
		return err
	}

	outcome.state = generated.LoopPublished
	outcome.revision = &revision.Number
	outcome.carried = true

	return nil
}

// undoDraft discards a draft that could not be used, so that the caller does not find it among their own.
func (handler *Handler) undoDraft(ctx context.Context, target target, draft uuid.UUID) error {
	const statement = "UPDATE loop_changes SET draft_id = NULL WHERE draft_id = $1"

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimMargin)

	defer cancel()

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockTarget(ctx, tx, target); err != nil {
			return err
		}

		if err := handler.drafts.AbandonDraft(ctx, tx, target.workspace, draft); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, statement, draft); err != nil {
			return fmt.Errorf("release live changes: %w", err)
		}

		return nil
	})
}

func (handler *Handler) concludeDecision(
	ctx context.Context,
	decided *decision,
	target target,
	moves []move,
) error {
	if len(moves) == 0 {
		return nil
	}

	// The revision or proposal exists, so a caller who has gone must not keep it from being recorded.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), claimMargin)

	defer cancel()

	changes := make([]change, len(moves))

	for index, move := range moves {
		changes[index] = move.change
	}

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockTarget(ctx, tx, target); err != nil {
			return err
		}

		present, _, err := readDecidable(ctx, tx, changes, false)

		if err != nil {
			return err
		}

		latest := make(map[uuid.UUID]change, len(present))

		for _, change := range present {
			latest[change.ID] = change
		}

		for index := range moves {
			move := &moves[index]

			// Newer content may have arrived. This one was published all the same.
			move.change = latest[move.change.ID]
			move.verdict.closed = !move.change.Current
			move.verdict.remains = move.verdict.state == generated.LoopPublished && len(move.verdict.conflicts) > 0 &&
				move.change.Current

			if err := auditDecision(ctx, tx, decided, move.change); err != nil {
				return err
			}

			decided.verdicts[move.change.ID] = generated.LoopVerdict{
				ChangeID: move.change.ID, Accepted: true, State: &move.verdict.state, DraftID: move.verdict.draft,
				ProposalID: move.verdict.proposal, Revision: move.verdict.revision,
			}
		}

		if decided.complete != nil {
			if err := decided.complete(tx); err != nil {
				return err
			}
		}

		if err := handler.moveAll(ctx, tx, moves); err != nil {
			return err
		}

		remaining := []move{}

		for _, move := range moves {
			outcome := move.verdict

			if outcome.remains {
				remaining = append(remaining, move.change.continueWith(outcome, outcome.reason, outcome.conflicts))
			}
		}

		return handler.moveAll(access.Attach(ctx, principal), tx, remaining)
	})
}

func (handler *Handler) ReleaseLoop(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	ctx := r.Context()

	var body generated.LoopRelease

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := checkReason(body.Reason); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := access.Anywhere(ctx, handler.pool, workspace, access.ConfigPublish); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	result := generated.LoopReleaseResult{Items: []generated.LoopReleaseVerdict{}}

	for _, reference := range body.Targets {
		answer := generated.LoopReleaseVerdict{
			ApplicationID: reference.ApplicationID, EnvironmentID: reference.EnvironmentID, Accepted: true,
		}

		err := handler.releaseTarget(ctx, target{
			workspace: workspace, application: reference.ApplicationID, environment: reference.EnvironmentID,
		}, body)

		var refused *fault.Error

		if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
			answer.Accepted = false
			answer.Code = &refused.Code
			answer.Message = &refused.Message
		} else if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		result.Items = append(result.Items, answer)
	}

	handler.wakeUp()
	httpapi.Respond(w, r, http.StatusOK, result)
}

func (handler *Handler) releaseTarget(ctx context.Context, target target, body generated.LoopRelease) error {
	const find = `
		SELECT suspended_at IS NOT NULL FROM loop_targets
		WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3 FOR UPDATE`

	const accept = `
		UPDATE loop_instances o SET healthy = o.managed - o.missing, losing_since = NULL, exempt = o.unmarked
		FROM instances i WHERE i.id = o.instance_id AND i.application_id = $1 AND i.environment_id = $2`

	return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		held, err := access.Held(ctx, tx, access.Request{
			Workspace: target.workspace, Scope: target.application, Environment: &target.environment,
		})

		if err != nil {
			return err
		}

		// Whoever may not read configuration here learns nothing about what exists.
		if !slices.Contains(held, access.ConfigRead) {
			return fault.Missing("application")
		}

		if !slices.Contains(held, access.ConfigPublish) {
			return fault.Forbidden("You may not end a suspension for the application and environment.")
		}

		var suspended bool

		err = tx.QueryRow(ctx, find, target.workspace, target.application, target.environment).Scan(&suspended)

		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read suspension: %w", err)
		}

		if !suspended {
			return fault.Conflict("not_suspended", "Live changes are not suspended here.")
		}

		reason := "once"

		if !body.Once {
			reason = "accepted"

			if _, err := tx.Exec(ctx, accept, target.application, target.environment); err != nil {
				return fmt.Errorf("accept present files: %w", err)
			}
		}

		return handler.resumeTarget(ctx, tx, target, reason, body.Reason)
	})
}
