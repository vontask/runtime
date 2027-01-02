package loop

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// lossWindow is how long losses of an instance add up before what is left counts as healthy.
const lossWindow = time.Hour

// health is what is known about the files of an instance.
type health struct {
	release uuid.UUID

	healthy *int

	losing *time.Time

	exempt bool

	missing int

	managed int
}

// recordHealth stores the totals of a report and suspends the target when too many files are gone. A damaged state
// never becomes the one that later losses are measured from.
func (handler *Handler) recordHealth(ctx context.Context, tx pgx.Tx, report report) error {
	const find = `
		SELECT release_id, healthy, losing_since, exempt, missing, managed FROM loop_instances WHERE instance_id = $1`

	const store = `
		INSERT INTO loop_instances (instance_id, workspace_id, placement, release_id, policy_version, managed, missing,
			unmarked, diagnostics, observed_at, received_at, healthy, losing_since, exempt)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (instance_id) DO UPDATE SET placement = excluded.placement, release_id = excluded.release_id,
			policy_version = excluded.policy_version, managed = excluded.managed, missing = excluded.missing,
			unmarked = excluded.unmarked, diagnostics = excluded.diagnostics, observed_at = excluded.observed_at,
			received_at = excluded.received_at, healthy = excluded.healthy, losing_since = excluded.losing_since,
			exempt = excluded.exempt`

	var known health

	row := tx.QueryRow(ctx, find, report.instance)
	err := row.Scan(
		&known.release, &known.healthy, &known.losing, &known.exempt, &known.missing, &known.managed,
	)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read health of instance: %w", err)
	}

	present := report.Managed - report.Missing

	// Another release manages other files, so the former number says nothing about it.
	if known.healthy == nil || known.release != report.release {
		known.healthy = &report.Managed
		known.losing = nil
	}

	known.exempt = known.exempt && report.Unmarked
	lost := max(0, *known.healthy-present)
	rule := overallRule(report.policy)

	guarded := rule.mode != generated.LoopDisabled
	unmarked := guarded && report.Unmarked && !known.exempt
	damaged := guarded && lost >= rule.loss.Files && lost*100 >= rule.loss.Percent**known.healthy

	switch {
	case damaged || unmarked:
		if known.losing == nil {
			known.losing = &report.now
		}
	case lost == 0:
		known.healthy = &present
		known.losing = nil
	case known.losing == nil:
		known.losing = &report.now
	case report.now.Sub(*known.losing) >= lossWindow:
		known.healthy = &present
		known.losing = nil
	}

	diagnostics := []protocol.Diagnostic{}

	for _, found := range report.Diagnostics {
		if len(found.Code) <= 100 && len(found.Message) <= textLimit && len(found.Path) <= textLimit &&
			!containsSecret(found.Message+"\n"+found.Path, report.secrets) {
			diagnostics = append(diagnostics, found)
		}
	}

	_, err = tx.Exec(
		ctx, store, report.instance, report.target.workspace, report.placement, report.release, report.policyVersion,
		report.Managed, report.Missing, report.Unmarked, encode(diagnostics), clampTime(report.At, report.now),
		report.now, known.healthy, known.losing, known.exempt,
	)

	if err != nil {
		return fmt.Errorf("store health of instance: %w", err)
	}

	if !damaged && !unmarked {
		limit := protocol.LossLimit{Files: rule.loss.Files, Percent: rule.loss.Percent}

		// The agent waits for an answer once the loss looks large to it, and has to be watchful again afterwards.
		if limit.Reached(report.Missing, report.Managed) == limit.Reached(known.missing, known.managed) {
			return nil
		}

		return handler.informTarget(ctx, tx, report.target)
	}

	found := generated.LoopSuspension{
		Code: generated.LoopLost, Missing: lost, Managed: *known.healthy, InstanceID: report.instance,
		Message: fmt.Sprintf("%d of %d managed files are gone.", lost, *known.healthy),
	}

	if unmarked {
		found.Code = generated.LoopUnmarked
		found.Message = "The live directory is not the one that Runtime prepared."
	}

	return handler.suspendTarget(ctx, tx, report.target, report.agent, found)
}

// suspendTarget stops publication for a locked target and restoration on its agents. It does nothing when that is
// already so.
func (handler *Handler) suspendTarget(
	ctx context.Context,
	tx pgx.Tx,
	target target,
	agent uuid.UUID,
	found generated.LoopSuspension,
) error {
	const statement = `
		UPDATE loop_targets SET suspended_at = clock_timestamp(), suspension_code = $3, suspension_missing = $4,
			suspension_managed = $5, suspension_instance_id = $6, suspension_message = $7
		WHERE application_id = $1 AND environment_id = $2 AND suspended_at IS NULL`

	changed, err := tx.Exec(
		ctx, statement, target.application, target.environment, found.Code, found.Missing, found.Managed,
		found.InstanceID, found.Message,
	)

	if err != nil {
		return fmt.Errorf("suspend Loop: %w", err)
	}

	if changed.RowsAffected() == 0 {
		return nil
	}

	ctx = access.Attach(ctx, principal)

	if err := recordTarget(ctx, tx, target, "suspended", string(found.Code), found.Message, agent); err != nil {
		return err
	}

	if err := touchTarget(ctx, tx, target, 0); err != nil {
		return err
	}

	return handler.informTarget(ctx, tx, target)
}

// resumeTarget ends the suspension of a locked target.
func (handler *Handler) resumeTarget(
	ctx context.Context,
	tx pgx.Tx,
	target target,
	reason string,
	message string,
) error {
	const statement = `
		UPDATE loop_targets SET suspended_at = NULL, suspension_code = NULL, suspension_missing = NULL,
			suspension_managed = NULL, suspension_instance_id = NULL, suspension_message = NULL
		WHERE application_id = $1 AND environment_id = $2`

	if _, err := tx.Exec(ctx, statement, target.application, target.environment); err != nil {
		return fmt.Errorf("resume Loop: %w", err)
	}

	if err := recordTarget(ctx, tx, target, "released", reason, message, uuid.Nil); err != nil {
		return err
	}

	if err := touchTarget(ctx, tx, target, 0); err != nil {
		return err
	}

	return handler.informTarget(ctx, tx, target)
}

// recordTarget records what concerns the whole target, which people read as suspended or released.
func recordTarget(
	ctx context.Context,
	tx pgx.Tx,
	target target,
	state string,
	reason string,
	message string,
	reporter uuid.UUID,
) error {
	entry := verdict{state: generated.LoopState(state), reason: reason, message: message}

	if err := recordEvent(ctx, tx, target, nil, entry); err != nil {
		return err
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace:   target.workspace,
		Action:      "loop." + state,
		Kind:        "loop",
		Resource:    target.application,
		Scope:       target.application,
		Environment: &target.environment,
		Reporter:    reporter,
		Details:     map[string]any{"reason": reason, "message": message},
	})
}

func (handler *Handler) informTarget(ctx context.Context, tx pgx.Tx, target target) error {
	const statement = `
		SELECT id FROM instances
		WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3 AND removed_at IS NULL`

	rows, err := tx.Query(ctx, statement, target.workspace, target.application, target.environment)

	if err != nil {
		return fmt.Errorf("read instances: %w", err)
	}

	instances, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read instances: %w", err)
	}

	return handler.informAgents(ctx, tx, target.workspace, instances)
}

// history is what Loop recently did with one path of a target.
type history struct {
	// results holds the sources that the path was published or proposed as, oldest first.
	results []string

	// frequent counts the ones that no person made in a file session.
	frequent int

	// published is when the latest of them was.
	published time.Time

	// reported is when anything about the path was last reported.
	reported time.Time

	// suppressed is true until the path has been quiet, even if its latest content is new.
	suppressed bool
}

// readHistory looks back as far as the window of the churn limit, and at least as far as its quiet time.
func readHistory(
	ctx context.Context,
	source database.Source,
	target target,
	path string,
	churn generated.LoopChurn,
	excluded []uuid.UUID,
) (history, error) {
	const activity = `
		SELECT max(c.received_at) FROM loop_changes c
		WHERE c.application_id = $1 AND c.environment_id = $2 AND c.path = $3`

	// Instances that made the same change count once.
	const results = `
		SELECT coalesce(c.result, ''), bool_or(c.origin_kind = 'session'), max(e.created_at) AS at,
			max(e.created_at) > now() - $4 * interval '1 minute'
		FROM loop_changes c JOIN loop_events e ON e.change_id = c.id
		WHERE c.application_id = $1 AND c.environment_id = $2 AND c.path = $3 AND e.state IN ('proposed', 'published')
			AND e.created_at > now() - greatest($4, $5) * interval '1 minute' AND NOT c.id = ANY ($6)
			AND (c.state <> 'published' OR c.published_at IS NOT NULL)
		GROUP BY coalesce(c.draft_id, c.id), 1 ORDER BY at`

	var found history
	var reported *time.Time

	row := source.QueryRow(ctx, activity, target.application, target.environment, path)

	if err := row.Scan(&reported); err != nil {
		return found, fmt.Errorf("read activity of path: %w", err)
	}

	if reported != nil {
		found.reported = *reported
	}

	rows, err := source.Query(
		ctx, results, target.application, target.environment, path, churn.WindowMinutes, churn.QuietMinutes, excluded,
	)

	if err != nil {
		return found, fmt.Errorf("read history of path: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var result string
		var personal, recent bool

		if err := rows.Scan(&result, &personal, &found.published, &recent); err != nil {
			return found, fmt.Errorf("read history of path: %w", err)
		}

		// A person's edit starts over, because whatever came before it was no fight between two programs.
		if personal {
			found.results = nil

			continue
		}

		if recent {
			found.frequent++
			found.results = append(found.results, result)
		}
	}

	if err := rows.Err(); err != nil {
		return found, fmt.Errorf("read history of path: %w", err)
	}

	return found, nil
}

// restrainPath decides whether Loop must wait before it uses a change that no person made in a file session. A path that
// changes often is used once in each quiet time. One that keeps returning to earlier content is suppressed until nothing
// was reported for that long. It returns when to look again.
func restrainPath(past history, churn generated.LoopChurn, result string, now time.Time) (verdict, time.Time, bool) {
	pause := time.Duration(churn.QuietMinutes) * time.Minute

	fought := past.suppressed || returns(append(slices.Clone(past.results), result)) > 1

	if quiet := past.reported.Add(pause); fought && now.Before(quiet) {
		return verdict{
			state: generated.LoopSuppressed, reason: "oscillation",
			message: fmt.Sprintf(
				"This path keeps returning to content that Runtime used before. Two programs may be writing to it. Runtime "+
					"continues once it has not changed for %d minutes.", churn.QuietMinutes,
			),
		}, quiet, true
	}

	if next := past.published.Add(pause); past.frequent >= churn.Changes && now.Before(next) {
		return verdict{
			state: generated.LoopPending, reason: "slowed",
			message: fmt.Sprintf(
				"This path changed %d times within %d minutes. Runtime uses its latest content once every %d minutes.",
				past.frequent, churn.WindowMinutes, churn.QuietMinutes,
			),
		}, next, true
	}

	return verdict{}, time.Time{}, false
}

// returns counts how often a sequence of contents came back to one that it had left.
func returns(results []string) int {
	seen := map[string]bool{}
	count := 0

	for index, result := range results {
		if index > 0 && result == results[index-1] {
			continue
		}

		if seen[result] && result != "" {
			count++
		}

		seen[result] = true
	}

	return count
}
