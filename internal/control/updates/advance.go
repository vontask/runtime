package updates

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/update"
)

const (
	// checkInterval is the time between two automatic looks for releases, and retryInterval the time after a failure.
	checkInterval = 6 * time.Hour

	retryInterval = 30 * time.Minute

	// adoption is how long an updater has to begin with what it was asked for.
	adoption = 5 * time.Minute

	// abandonment is how long nothing may be heard of a replacement that has begun.
	abandonment = 30 * time.Minute
)

// Run carries out runs, starts automatic ones, and looks for releases until ctx ends.
func (handler *Handler) Run(ctx context.Context) {
	ctx = access.Attach(ctx, access.System)

	var loops sync.WaitGroup

	loops.Go(func() { handler.watch(ctx) })

	ticker := time.NewTicker(handler.options.Interval)

	defer loops.Wait()

	defer ticker.Stop()

	for {
		if err := handler.advance(ctx); err != nil && ctx.Err() == nil {
			handler.options.Logger.Error("The updates could not be continued.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-handler.wake:
		}
	}
}

// watch looks for releases and removes old database copies. A slow source never delays a run.
func (handler *Handler) watch(ctx context.Context) {
	const claim = `
		UPDATE update_checks SET attempted_at = now()
		WHERE attempted_at IS NULL OR attempted_at < now() - make_interval(secs => $1)
			OR (failure_code IS NOT NULL AND attempted_at < now() - make_interval(secs => $2))`

	ticker := time.NewTicker(time.Minute)

	defer ticker.Stop()

	for {
		if handler.options.Source != nil && !handler.development() {
			tag, err := handler.pool.Exec(ctx, claim, checkInterval.Seconds(), retryInterval.Seconds())

			if err == nil && tag.RowsAffected() > 0 {
				err = handler.survey(ctx, false)

				handler.stir()
			}

			if err != nil && ctx.Err() == nil {
				handler.options.Logger.Warn("The check for updates failed.", "error", err)
			}
		}

		if err := handler.tidy(ctx); err != nil && ctx.Err() == nil {
			handler.options.Logger.Warn("An old copy of the database could not be removed.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// tidy removes the copies that successful replacements left once they are old enough.
func (handler *Handler) tidy(ctx context.Context) error {
	const find = `
		SELECT r.id, r.copy FROM update_results r, update_settings s
		WHERE r.copy IS NOT NULL AND r.finished_at < now() - make_interval(days => s.snapshot_days)`

	const forget = "UPDATE update_results SET copy = NULL WHERE id = $1"

	if handler.options.Discard == nil {
		return nil
	}

	rows, err := handler.pool.Query(ctx, find)

	if err != nil {
		return fmt.Errorf("find old database copies: %w", err)
	}

	copies := make(map[uuid.UUID]string)

	var id uuid.UUID
	var name string

	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
		copies[id] = name

		return nil
	})

	if err != nil {
		return fmt.Errorf("find old database copies: %w", err)
	}

	for id, name := range copies {
		if err := handler.options.Discard(ctx, name); err != nil {
			return err
		}

		if _, err := handler.pool.Exec(ctx, forget, id); err != nil {
			return fmt.Errorf("forget a database copy: %w", err)
		}
	}

	return nil
}

// advance takes the next step of the active run, or starts an automatic one.
func (handler *Handler) advance(ctx context.Context) error {
	return handler.change(ctx, func(tx pgx.Tx) error {
		active, err := findRun(ctx, tx, "r.finished_at IS NULL")

		if err != nil {
			return err
		}

		if active == nil {
			return handler.automate(ctx, tx)
		}

		found, err := handler.load(ctx, tx)

		if err != nil {
			return err
		}

		pursuit := &pursuit{handler: handler, tx: tx, run: active, estate: found}

		if err := pursuit.step(ctx); err != nil || !pursuit.changed {
			return err
		}

		return announce(ctx, tx, "runtime.update_changed", active.ID)
	})
}

func (handler *Handler) automate(ctx context.Context, tx pgx.Tx) error {
	var enabled bool

	err := tx.QueryRow(ctx, "SELECT automatic <> 'off' FROM update_settings").Scan(&enabled)

	if err != nil || !enabled || handler.development() {
		return err
	}

	found, err := handler.load(ctx, tx)

	if err != nil {
		return err
	}

	if open, _ := found.calendar.look(found.now); !open {
		return nil
	}

	chosen, err := handler.elect(ctx, tx, found)

	if err != nil || chosen == nil {
		return err
	}

	handler.options.Logger.Info("An automatic update begins.", "version", chosen.ToVersion)

	_, err = handler.enlist(ctx, tx, found, chosen, opening{automatic: true, windowed: true})

	handler.stir()

	return err
}

// pursuit is one step of a run.
type pursuit struct {
	handler *Handler
	tx      pgx.Tx
	run     *run
	estate  *estate

	// changed means that whoever shows the run has to read it again.
	changed bool
}

// exec changes one result or the run.
func (pursuit *pursuit) exec(ctx context.Context, statement string, arguments ...any) error {
	tag, err := pursuit.tx.Exec(ctx, statement, arguments...)

	if err != nil {
		return fmt.Errorf("continue update run: %w", err)
	}

	pursuit.changed = pursuit.changed || tag.RowsAffected() > 0

	return nil
}

// finish ends the run and records how.
func (pursuit *pursuit) finish(ctx context.Context, state generated.UpdateRunState, code, message string) error {
	if err := conclude(ctx, pursuit.tx, pursuit.run.ID, state, code, message); err != nil {
		return err
	}

	pursuit.changed = true

	details := map[string]any{"from": pursuit.run.FromVersion, "to": pursuit.run.ToVersion, "state": state}

	if code != "" {
		details["code"] = code
	}

	return record(ctx, pursuit.tx, "update.finished", pursuit.run.ID, details)
}

func (pursuit *pursuit) step(ctx context.Context) error {
	const open = `
		UPDATE update_runs SET state = 'running', starts_at = NULL, started_at = coalesce(started_at, clock_timestamp())
		WHERE id = $1 AND (state <> 'running' OR starts_at IS NOT NULL OR started_at IS NULL)`

	const wait = `
		UPDATE update_runs SET state = 'waiting', starts_at = $2
		WHERE id = $1 AND (state <> 'waiting' OR starts_at IS DISTINCT FROM $2)`

	server, err := pursuit.server(ctx)

	if err != nil || pursuit.run.FinishedAt != nil {
		return err
	}

	agents, err := pursuit.agents(ctx)

	if err != nil {
		return err
	}

	busy := server == generated.UpdateResultRunning
	pending := server == generated.UpdateResultPending
	failures, recent := 0, 0

	for _, agent := range agents {
		switch agent.State {
		case generated.UpdateResultRunning:
			busy = true
		case generated.UpdateResultPending:
			pending = true
		case generated.UpdateResultSucceeded:
			busy = busy || !agent.settled
		case generated.UpdateResultFailed, generated.UpdateResultRestored:
			failures++

			if pursuit.run.forgiven == nil || agent.FinishedAt.After(*pursuit.run.forgiven) {
				recent++
			}
		}
	}

	if pursuit.run.cancelling {
		if slices.ContainsFunc(agents, func(agent result) bool { return agent.State == generated.UpdateResultRunning }) ||
			server == generated.UpdateResultRunning {
			return nil
		}

		return pursuit.finish(ctx, generated.UpdateRunCancelled, "", "")
	}

	if recent >= pursuit.run.FailureLimit && pending && pursuit.run.State == generated.UpdateRunRunning {
		return pursuit.stop(ctx)
	}

	if !busy && !pending {
		if failures > 0 {
			return pursuit.finish(
				ctx, generated.UpdateRunFailed, "agents_failed", "Some agents could not be updated. Their results say why.",
			)
		}

		return pursuit.finish(ctx, generated.UpdateRunSucceeded, "", "")
	}

	halted := pursuit.run.State == generated.UpdateRunPaused || pursuit.run.State == generated.UpdateRunStopped

	if busy || halted {
		return nil
	}

	if pursuit.run.windowed {
		if ready, next := pursuit.estate.calendar.look(pursuit.estate.now); !ready {
			return pursuit.exec(ctx, wait, pursuit.run.ID, next)
		}
	}

	if err := pursuit.exec(ctx, open, pursuit.run.ID); err != nil {
		return err
	}

	if server == generated.UpdateResultPending {
		return pursuit.launch(ctx)
	}

	return pursuit.dispatch(ctx, agents)
}

// stop waits for a person, because the next agents would probably fail as well.
func (pursuit *pursuit) stop(ctx context.Context) error {
	const statement = "UPDATE update_runs SET state = 'stopped', code = $2, message = $3 WHERE id = $1"

	return pursuit.exec(
		ctx, statement, pursuit.run.ID, "failure_limit", "As many agents have failed as the run allows.",
	)
}

const (
	beginResult = `
		UPDATE update_results SET state = 'running', stage = 'verifying', started_at = clock_timestamp()
		WHERE id = $1 AND state = 'pending'`

	endResult = `
		UPDATE update_results SET state = $2, code = nullif($3, ''), message = nullif($4, ''),
			finished_at = clock_timestamp(), settled = settled OR $2 <> 'succeeded'
		WHERE id = $1`
)

// launch checks the server once more and lets its replacement begin. The next step asks the updater, because a request
// must not exist before the run that explains it.
func (pursuit *pursuit) launch(ctx context.Context) error {
	blockers, err := pursuit.handler.review(ctx, pursuit.tx, pursuit.run)

	if err != nil {
		return err
	}

	if len(blockers) > 0 {
		return pursuit.finish(ctx, generated.UpdateRunFailed, blockers[0].Code, blockers[0].Message)
	}

	const statement = `
		UPDATE update_results SET state = 'running', stage = 'verifying', started_at = clock_timestamp()
		WHERE run_id = $1 AND agent_id IS NULL AND state = 'pending'`

	pursuit.handler.stir()

	return pursuit.exec(ctx, statement, pursuit.run.ID)
}

// server follows the replacement of this server and returns its state, which is empty when the run has none.
func (pursuit *pursuit) server(ctx context.Context) (generated.UpdateResultState, error) {
	rows, err := pursuit.tx.Query(ctx, resultSelect+"WHERE r.run_id = $1 AND r.agent_id IS NULL", pursuit.run.ID)

	if err != nil {
		return "", fmt.Errorf("read update result: %w", err)
	}

	item, err := pgx.CollectOneRow(rows, scanResult)

	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("read update result: %w", err)
	}

	if item.State != generated.UpdateResultRunning {
		return item.State, nil
	}

	if err := pursuit.follow(ctx, &item); err != nil {
		return "", err
	}

	if item.State == generated.UpdateResultFailed || item.State == generated.UpdateResultRestored {
		err = pursuit.finish(ctx, generated.UpdateRunFailed, text(item.Code), text(item.Message))
		pursuit.run.FinishedAt = &pursuit.estate.now
	}

	return item.State, err
}

func text(value *string) string {
	if value == nil {
		return ""
	}

	return *value
}

// follow reads the journal of the updater, and asks it if it has not begun.
func (pursuit *pursuit) follow(ctx context.Context, item *result) error {
	handler, now := pursuit.handler, pursuit.estate.now
	status, present := handler.status()

	if present && status.Replacement != nil && status.Replacement.ID == item.request.String() {
		changed, err := absorb(ctx, pursuit.tx, item, status.Replacement, true)

		if err != nil {
			return err
		}

		pursuit.changed = pursuit.changed || changed

		// A dead updater cannot finish what it has begun, and this process proves that the old version still works.
		if item.State == generated.UpdateResultRunning && now.Sub(status.ReportedAt) > abandonment {
			return pursuit.abandon(ctx, item, "updater_silent", "The updater stopped before it had finished.")
		}

		return nil
	}

	// A person may have installed the version by hand.
	if handler.options.Version == item.ToVersion {
		item.State = generated.UpdateResultSucceeded

		return pursuit.exec(ctx, endResult, item.id, item.State, "", "")
	}

	if now.Sub(*item.StartedAt) > adoption {
		if handler.options.Mailbox != nil {
			if err := handler.options.Mailbox.Withdraw(); err != nil {
				return err
			}
		}

		return pursuit.abandon(ctx, item, "updater_silent", "The updater did not begin.")
	}

	if handler.options.Mailbox == nil {
		return nil
	}

	asked, err := handler.options.Mailbox.Request()

	if err == nil && asked.ID == item.request.String() {
		return nil
	}

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		handler.options.Logger.Warn("An earlier request to the updater could not be read.", "error", err)
	}

	return handler.options.Mailbox.Send(update.Request{
		ID: item.request.String(), Version: item.ToVersion, Snapshot: update.Snapshot(pursuit.run.Snapshot),
	})
}

func (pursuit *pursuit) abandon(ctx context.Context, item *result, code, message string) error {
	item.State, item.Code, item.Message = generated.UpdateResultFailed, &code, &message

	return pursuit.exec(ctx, endResult, item.id, item.State, code, message)
}

// agents returns the agents of the run after noticing those that have gone silent or did not stay healthy.
func (pursuit *pursuit) agents(ctx context.Context) ([]result, error) {
	const settle = "UPDATE update_results SET settled = true WHERE id = $1"

	rows, err := pursuit.tx.Query(
		ctx, resultSelect+"WHERE r.run_id = $1 AND r.agent_id IS NOT NULL ORDER BY r.position", pursuit.run.ID,
	)

	if err != nil {
		return nil, fmt.Errorf("read update results: %w", err)
	}

	agents, err := pgx.CollectRows(rows, scanResult)

	if err != nil {
		return nil, fmt.Errorf("read update results: %w", err)
	}

	now := pursuit.estate.now

	for index := range agents {
		item := &agents[index]
		machine := pursuit.estate.machine(*item.AgentID)
		code, message := "", ""

		switch {
		case item.State == generated.UpdateResultSucceeded && !item.settled:
			if now.Sub(*item.FinishedAt) < pursuit.run.settling {
				continue
			}

			if machine == nil || (machine.fresh(now) && machine.compatible()) {
				item.settled = true

				if err := pursuit.exec(ctx, settle, item.id); err != nil {
					return nil, err
				}

				continue
			}

			code, message = "unhealthy", "The agent stopped reporting soon after its update."
		case item.State != generated.UpdateResultRunning:
			continue
		case machine == nil:
			code, message = "agent_revoked", "The agent was revoked during its update."
		case item.heard == nil && now.Sub(*item.StartedAt) > adoption:
			code, message = "updater_silent", "The updater of the agent did not begin."
		case item.heard != nil && now.Sub(*item.heard) > abandonment:
			code, message = "agent_silent", "Nothing was heard of the agent after its update had begun."
		default:
			continue
		}

		if err := pursuit.abandon(ctx, item, code, message); err != nil {
			return nil, err
		}

		item.FinishedAt = &now

		if err := witness(ctx, pursuit.tx, *item); err != nil {
			return nil, err
		}
	}

	return agents, nil
}

func (estate *estate) machine(id uuid.UUID) *machine {
	for index := range estate.machines {
		if estate.machines[index].id == id {
			return &estate.machines[index]
		}
	}

	return nil
}

// dispatch lets the next batch begin. Agents whose turn has come in vain are left out.
func (pursuit *pursuit) dispatch(ctx context.Context, agents []result) error {
	// A newer server could not vouch for an older agent, and an older one might refuse a newer agent.
	if pursuit.handler.options.Version != pursuit.run.ToVersion {
		return pursuit.finish(
			ctx, generated.UpdateRunFailed, "version_changed", "The Runtime server no longer runs the version of this run.",
		)
	}

	room := pursuit.run.BatchSize
	now := pursuit.estate.now

	for _, item := range agents {
		if item.State != generated.UpdateResultPending {
			continue
		}

		if room == 0 {
			break
		}

		machine := pursuit.estate.machine(*item.AgentID)
		notice := &generated.UpdateNotice{Code: "agent_revoked", Message: "The agent was revoked before its turn came."}

		if machine != nil {
			notice = machine.obstacle(now)
		}

		if machine != nil && machine.standing(item.ToVersion) != generated.UpdateStandingBehind {
			notice = &generated.UpdateNotice{Code: "already_current", Message: "The agent no longer has an older version."}
		}

		if notice != nil {
			err := pursuit.exec(
				ctx, endResult, item.id, generated.UpdateResultSkipped, notice.Code, notice.Message,
			)

			if err != nil {
				return err
			}

			continue
		}

		room--

		if err := pursuit.exec(ctx, beginResult, item.id); err != nil {
			return err
		}

		if err := notify(ctx, pursuit.tx, item); err != nil {
			return err
		}
	}

	pursuit.handler.stir()

	return nil
}
