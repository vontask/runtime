package updates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/update"
)

// run is a stored run with what only the loop needs.
type run struct {
	generated.UpdateRun

	windowed   bool
	cancelling bool
	settling   time.Duration
	forgiven   *time.Time
}

const runSelect = `
	SELECT r.id, r.state, r.selection, r.from_version, r.to_version, r.automatic, r.snapshot, r.batch_size,
		r.failure_limit, r.code, r.message, r.reason, r.author_kind, r.author_id, r.author_name, r.starts_at,
		r.created_at, r.started_at, r.finished_at, r.windowed, r.cancelling, r.settle_seconds, r.forgiven_at,
		coalesce((
			SELECT jsonb_object_agg(state, count) FROM (
				SELECT state, count(*) FROM update_results WHERE run_id = r.id AND agent_id IS NOT NULL GROUP BY state
			) counted
		), '{}'),
		s.state, s.stage, s.from_version, s.code, s.message, s.remedy, s.started_at, s.finished_at
	FROM update_runs r LEFT JOIN update_results s ON s.run_id = r.id AND s.agent_id IS NULL `

func scanRun(row pgx.CollectableRow) (run, error) {
	var found run
	var kind, name string
	var author *uuid.UUID
	var seconds int
	var counted map[string]int
	var state *generated.UpdateResultState
	var server generated.UpdateResult

	err := row.Scan(
		&found.ID, &found.State, &found.Selection, &found.FromVersion, &found.ToVersion, &found.Automatic,
		&found.Snapshot, &found.BatchSize, &found.FailureLimit, &found.Code, &found.Message, &found.Reason,
		&kind, &author, &name, &found.StartsAt, &found.CreatedAt, &found.StartedAt, &found.FinishedAt,
		&found.windowed, &found.cancelling, &seconds, &found.forgiven, &counted,
		&state, &server.Stage, &server.FromVersion, &server.Code, &server.Message, &server.Remedy, &server.StartedAt,
		&server.FinishedAt,
	)

	if err != nil {
		return run{}, err
	}

	found.settling = time.Duration(seconds) * time.Second
	found.Author = describeActor(&kind, author, &name)

	found.Agents = generated.UpdateResultCounts{
		Pending: counted["pending"], Running: counted["running"], Succeeded: counted["succeeded"],
		Restored: counted["restored"], Failed: counted["failed"], Skipped: counted["skipped"],
		Cancelled: counted["cancelled"],
	}

	for _, count := range counted {
		found.Agents.Total += count
	}

	if state != nil {
		server.Component = generated.UpdateComponentServer
		server.State, server.ToVersion, server.RunID = *state, found.ToVersion, &found.ID
		found.Server = &server
	}

	return found, nil
}

// describe adds what follows from the state.
func (run *run) describe() generated.UpdateRun {
	described := run.UpdateRun

	switch {
	case run.FinishedAt != nil:
		described.Stage = generated.UpdateStageEnded
	case run.State == generated.UpdateRunWaiting,
		run.Server != nil && run.Server.State == generated.UpdateResultPending:
		described.Stage = generated.UpdateStageWaiting
	case run.Server != nil && run.Server.State == generated.UpdateResultRunning:
		described.Stage = generated.UpdateStageVerifying

		if run.Server.Stage != nil {
			described.Stage = *run.Server.Stage
		}
	default:
		described.Stage = generated.UpdateStageAgents
	}

	if run.State != generated.UpdateRunWaiting {
		described.StartsAt = nil
	}

	// What happened to the server is said by its own result.
	if run.State == generated.UpdateRunStopped {
		described.Remedy = &generated.UpdateRemedy{
			Automatic: false, Message: "The agents that are left keep their version until somebody decides.",
			Instructions: []generated.UpdateInstruction{
				{Text: "Read the results of the agents that failed."},
				{Text: "Resume the run to continue with the agents that are left, or cancel it."},
			},
		}
	}

	return described
}

// findRun returns the newest run that meets a condition, or nil.
func findRun(ctx context.Context, source database.Source, condition string, arguments ...any) (*run, error) {
	rows, err := source.Query(
		ctx, runSelect+"WHERE "+condition+" ORDER BY r.created_at DESC, r.id DESC LIMIT 1", arguments...,
	)

	if err != nil {
		return nil, fmt.Errorf("read update run: %w", err)
	}

	found, err := pgx.CollectOneRow(rows, scanRun)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read update run: %w", err)
	}

	return &found, nil
}

func loadRun(ctx context.Context, source database.Source, id uuid.UUID) (*run, error) {
	found, err := findRun(ctx, source, "r.id = $1", id)

	if err == nil && found == nil {
		err = fault.Missing("update run")
	}

	return found, err
}

func (handler *Handler) readRun(ctx context.Context, id uuid.UUID) (generated.UpdateRun, error) {
	found, err := loadRun(ctx, handler.pool, id)

	if err != nil {
		return generated.UpdateRun{}, err
	}

	return found.describe(), nil
}

// StartUpdate begins what its caller has previewed.
func (handler *Handler) StartUpdate(w http.ResponseWriter, r *http.Request, params generated.StartUpdateParams) {
	administer(w, r, http.StatusAccepted, func(ctx context.Context) (generated.UpdateRun, error) {
		var body generated.UpdateStart
		var id uuid.UUID

		if err := httpapi.Decode(r, &body); err != nil {
			return generated.UpdateRun{}, err
		}

		request, err := json.Marshal(body)

		if err != nil {
			return generated.UpdateRun{}, fmt.Errorf("encode request: %w", err)
		}

		err = handler.change(ctx, func(tx pgx.Tx) (failure error) {
			id, failure = handler.start(ctx, tx, body, params.IdempotencyKey, request)

			return failure
		})

		if err != nil {
			return generated.UpdateRun{}, err
		}

		handler.stir()

		return handler.readRun(ctx, id)
	})
}

func (handler *Handler) start(
	ctx context.Context, tx pgx.Tx, body generated.UpdateStart, key *string, request []byte,
) (uuid.UUID, error) {
	const repeated = `
		SELECT id, request_digest FROM update_runs
		WHERE author_id IS NOT DISTINCT FROM $1 AND idempotency_key = $2`

	digest := []byte(update.Digest(request))
	author := access.Current(ctx)

	if key != nil {
		var id uuid.UUID
		var stored []byte

		err := tx.QueryRow(ctx, repeated, author.Identifier(), *key).Scan(&id, &stored)

		if err == nil && !bytes.Equal(stored, digest) {
			return uuid.Nil, fault.Conflict(
				"idempotency_mismatch", "This idempotency key was already used for a different request.",
			)
		}

		if err == nil || !errors.Is(err, pgx.ErrNoRows) {
			return id, err
		}
	}

	active, err := findRun(ctx, tx, "r.finished_at IS NULL")

	if err != nil {
		return uuid.Nil, err
	}

	if active != nil {
		return uuid.Nil, fault.Conflict("update_active", "Another run has not ended.").
			Detailed(map[string]any{"runId": active.ID})
	}

	found, err := handler.load(ctx, tx)

	if err != nil {
		return uuid.Nil, err
	}

	made, err := handler.devise(ctx, tx, found, choices{
		version: &body.Version, selection: body.Selection, workspace: body.WorkspaceID, agents: body.AgentIds,
		snapshot: body.Snapshot,
	})

	if err != nil {
		return uuid.Nil, err
	}

	if len(made.Blockers) > 0 {
		return uuid.Nil, blocked(made.Blockers)
	}

	if made.Digest != body.Digest {
		return uuid.Nil, fault.Conflict(
			"update_plan_changed", "The outcome of this update has changed since it was previewed. Preview it again.",
		)
	}

	entry := opening{
		windowed: body.Timing != nil && *body.Timing == generated.UpdateTimingWindow, reason: body.Reason,
	}

	if key != nil {
		entry.key, entry.digest = key, digest
	}

	return handler.enlist(ctx, tx, found, made, entry)
}

func blocked(blockers []generated.UpdateNotice) error {
	return fault.Conflict("update_blocked", blockers[0].Message).Detailed(map[string]any{"blockers": blockers})
}

// opening is how a run begins.
type opening struct {
	automatic bool
	windowed  bool
	reason    *string
	key       *string
	digest    []byte
}

// enlist stores a run with its components. The loop begins it.
func (handler *Handler) enlist(
	ctx context.Context, tx pgx.Tx, found *estate, made *plan, entry opening,
) (uuid.UUID, error) {
	const insert = `
		INSERT INTO update_runs (id, state, selection, from_version, to_version, automatic, snapshot, windowed,
			starts_at, batch_size, failure_limit, settle_seconds, reason, author_kind, author_id, author_name,
			idempotency_key, request_digest)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`

	const component = `
		INSERT INTO update_results (id, run_id, workspace_id, agent_id, name, position, state, request_id, from_version,
			to_version)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending', $7, $8, $9)`

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("generate ID: %w", err)
	}

	state := generated.UpdateRunRunning

	var starts *time.Time

	if open, next := found.calendar.look(found.now); entry.windowed && !open {
		state, starts = generated.UpdateRunWaiting, &next
	}

	settings, author := found.settings, access.Current(ctx)

	_, err = tx.Exec(
		ctx, insert, id, state, made.Selection, made.FromVersion, made.ToVersion, entry.automatic, made.Snapshot,
		entry.windowed, starts, settings.BatchSize, settings.FailureLimit, settings.SettleSeconds, entry.reason,
		author.Kind, author.Identifier(), author.Name, entry.key, entry.digest,
	)

	if err != nil {
		return uuid.Nil, fmt.Errorf("store update run: %w", err)
	}

	batch := &pgx.Batch{}

	if made.ServerChanges {
		batch.Queue(
			component, uuid.New(), id, nil, nil, "Runtime server", 0, uuid.New(), made.FromVersion, made.ToVersion,
		)
	}

	for index, machine := range made.targets {
		batch.Queue(
			component, uuid.New(), id, machine.workspace, machine.id, machine.name, index+1, uuid.New(), machine.build,
			made.ToVersion,
		)
	}

	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return uuid.Nil, fmt.Errorf("store the components of an update run: %w", err)
	}

	details := map[string]any{
		"from": made.FromVersion, "to": made.ToVersion, "selection": made.Selection, "automatic": entry.automatic,
		"snapshot": made.Snapshot, "agents": len(made.targets),
	}

	if entry.reason != nil {
		details["reason"] = *entry.reason
	}

	if err := record(ctx, tx, "update.started", id, details); err != nil {
		return uuid.Nil, err
	}

	return id, announce(ctx, tx, "runtime.update_changed", id)
}

// GetUpdateRun returns one run.
func (handler *Handler) GetUpdateRun(w http.ResponseWriter, r *http.Request, id generated.UpdateRunPath) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateRun, error) {
		return handler.readRun(ctx, id)
	})
}

type runPosition struct {
	At time.Time `json:"at"`

	ID uuid.UUID `json:"id"`
}

// ListUpdateRuns returns the history, newest first.
func (handler *Handler) ListUpdateRuns(w http.ResponseWriter, r *http.Request, params generated.ListUpdateRunsParams) {
	const statement = runSelect + `
		WHERE ($1::text IS NULL OR r.state = $1)
			AND ($2::timestamptz IS NULL OR (r.created_at, r.id) < ($2, $3::uuid))
		ORDER BY r.created_at DESC, r.id DESC LIMIT $4`

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateRunPage, error) {
		limit := httpapi.Limit(params.Limit)
		after, err := httpapi.Position[runPosition](params.Cursor)

		if err != nil {
			return generated.UpdateRunPage{}, err
		}

		var at *time.Time
		var last *uuid.UUID

		if after != nil {
			at, last = &after.At, &after.ID
		}

		rows, err := handler.pool.Query(ctx, statement, params.State, at, last, limit+1)

		if err != nil {
			return generated.UpdateRunPage{}, fmt.Errorf("list update runs: %w", err)
		}

		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.UpdateRun, error) {
			found, err := scanRun(row)

			if err != nil {
				return generated.UpdateRun{}, err
			}

			return found.describe(), nil
		})

		if err != nil {
			return generated.UpdateRunPage{}, fmt.Errorf("list update runs: %w", err)
		}

		items, next, err := httpapi.Paginate(items, limit, func(item generated.UpdateRun) runPosition {
			return runPosition{At: item.CreatedAt, ID: item.ID}
		})

		return generated.UpdateRunPage{Items: items, NextCursor: next}, err
	})
}

// result is a stored result with what only the loop needs.
type result struct {
	generated.UpdateResult

	id      uuid.UUID
	request uuid.UUID
	rank    int
	heard   *time.Time
	settled bool
}

// resultRank puts what needs attention first.
const resultRank = `
	CASE r.state WHEN 'failed' THEN 0 WHEN 'restored' THEN 1 WHEN 'running' THEN 2 WHEN 'pending' THEN 3
		WHEN 'skipped' THEN 4 WHEN 'cancelled' THEN 5 ELSE 6 END`

const resultSelect = `
	SELECT r.id, r.request_id, r.run_id, r.workspace_id, r.agent_id, r.name, r.state, r.stage, r.from_version,
		r.to_version, r.code, r.message, r.remedy, r.started_at, r.finished_at, r.heard_at, r.settled,` + resultRank + `
	FROM update_results r `

func scanResult(row pgx.CollectableRow) (result, error) {
	var found result

	err := row.Scan(
		&found.id, &found.request, &found.RunID, &found.WorkspaceID, &found.AgentID, &found.Name, &found.State,
		&found.Stage, &found.FromVersion, &found.ToVersion, &found.Code, &found.Message, &found.Remedy,
		&found.StartedAt, &found.FinishedAt, &found.heard, &found.settled, &found.rank,
	)

	found.Component = generated.UpdateComponentAgent

	if found.AgentID == nil {
		found.Component = generated.UpdateComponentServer
		found.Name = nil
	}

	return found, err
}

type resultPosition struct {
	Rank int `json:"rank"`

	Name string `json:"name"`

	ID uuid.UUID `json:"id"`
}

// ListUpdateResults returns the agents of a run, failures first.
func (handler *Handler) ListUpdateResults(
	w http.ResponseWriter, r *http.Request, id generated.UpdateRunPath, params generated.ListUpdateResultsParams,
) {
	const statement = resultSelect + `
		WHERE r.run_id = $1 AND r.agent_id IS NOT NULL AND ($2::text IS NULL OR r.state = $2)
			AND ($3::integer IS NULL OR (` + resultRank + `, r.name, r.id) > ($3, $4::text, $5::uuid))
		ORDER BY ` + resultRank + `, r.name, r.id LIMIT $6`

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateResultPage, error) {
		limit := httpapi.Limit(params.Limit)
		after, err := httpapi.Position[resultPosition](params.Cursor)

		if err != nil {
			return generated.UpdateResultPage{}, err
		}

		if _, err := loadRun(ctx, handler.pool, id); err != nil {
			return generated.UpdateResultPage{}, err
		}

		var rank *int
		var name *string
		var last *uuid.UUID

		if after != nil {
			rank, name, last = &after.Rank, &after.Name, &after.ID
		}

		rows, err := handler.pool.Query(ctx, statement, id, params.State, rank, name, last, limit+1)

		if err != nil {
			return generated.UpdateResultPage{}, fmt.Errorf("list update results: %w", err)
		}

		found, err := pgx.CollectRows(rows, scanResult)

		if err != nil {
			return generated.UpdateResultPage{}, fmt.Errorf("list update results: %w", err)
		}

		found, next, err := httpapi.Paginate(found, limit, func(item result) resultPosition {
			return resultPosition{Rank: item.rank, Name: *item.Name, ID: item.id}
		})

		items := make([]generated.UpdateResult, len(found))

		for index, item := range found {
			items[index] = item.UpdateResult
		}

		return generated.UpdateResultPage{Items: items, NextCursor: next}, err
	})
}

// ListUpdateSteps returns the journals of a run in the order in which they arrived.
func (handler *Handler) ListUpdateSteps(
	w http.ResponseWriter, r *http.Request, id generated.UpdateRunPath, params generated.ListUpdateStepsParams,
) {
	const statement = `
		SELECT s.id, r.agent_id, s.stage, s.outcome, s.code, s.message, s.at
		FROM update_steps s JOIN update_results r ON r.id = s.result_id
		WHERE r.run_id = $1 AND s.id > $2 ORDER BY s.id LIMIT $3`

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateStepPage, error) {
		limit := httpapi.Limit(params.Limit)
		after, err := httpapi.Position[int64](params.Cursor)

		if err != nil {
			return generated.UpdateStepPage{}, err
		}

		if _, err := loadRun(ctx, handler.pool, id); err != nil {
			return generated.UpdateStepPage{}, err
		}

		if after == nil {
			after = new(int64)
		}

		rows, err := handler.pool.Query(ctx, statement, id, *after, limit+1)

		if err != nil {
			return generated.UpdateStepPage{}, fmt.Errorf("list update steps: %w", err)
		}

		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (generated.UpdateStep, error) {
			var step generated.UpdateStep
			var id int64

			err := row.Scan(&id, &step.AgentID, &step.Stage, &step.Outcome, &step.Code, &step.Message, &step.At)

			step.ID = strconv.FormatInt(id, 10)
			step.Component = generated.UpdateComponentAgent

			if step.AgentID == nil {
				step.Component = generated.UpdateComponentServer
			}

			return step, err
		})

		if err != nil {
			return generated.UpdateStepPage{}, fmt.Errorf("list update steps: %w", err)
		}

		items, next, err := httpapi.Paginate(items, limit, func(item generated.UpdateStep) int64 {
			position, _ := strconv.ParseInt(item.ID, 10, 64)

			return position
		})

		return generated.UpdateStepPage{Items: items, NextCursor: next}, err
	})
}

// decide changes a run that has not ended and returns it.
func (handler *Handler) decide(
	ctx context.Context, id uuid.UUID, action string, work func(tx pgx.Tx, found *run) error,
) (generated.UpdateRun, error) {
	err := handler.change(ctx, func(tx pgx.Tx) error {
		found, err := loadRun(ctx, tx, id)

		if err != nil {
			return err
		}

		if found.FinishedAt != nil || found.cancelling {
			return fault.Conflict("update_ended", "The run has ended.")
		}

		if err := work(tx, found); err != nil {
			return err
		}

		if err := record(ctx, tx, action, id, map[string]any{"to": found.ToVersion}); err != nil {
			return err
		}

		return announce(ctx, tx, "runtime.update_changed", id)
	})

	if err != nil {
		return generated.UpdateRun{}, err
	}

	handler.stir()

	return handler.readRun(ctx, id)
}

// PauseUpdate lets nothing new begin.
func (handler *Handler) PauseUpdate(w http.ResponseWriter, r *http.Request, id generated.UpdateRunPath) {
	const statement = "UPDATE update_runs SET state = 'paused' WHERE id = $1"

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateRun, error) {
		return handler.decide(ctx, id, "update.paused", func(tx pgx.Tx, _ *run) error {
			_, err := tx.Exec(ctx, statement, id)

			return err
		})
	})
}

// ResumeUpdate continues a run that was paused or stopped.
func (handler *Handler) ResumeUpdate(w http.ResponseWriter, r *http.Request, id generated.UpdateRunPath) {
	const statement = `
		UPDATE update_runs SET state = 'running', code = NULL, message = NULL, forgiven_at = clock_timestamp()
		WHERE id = $1`

	const again = `
		UPDATE update_results SET state = 'pending', request_id = gen_random_uuid(), stage = NULL, code = NULL,
			message = NULL, remedy = NULL, started_at = NULL, heard_at = NULL, finished_at = NULL, settled = false
		WHERE run_id = $1 AND agent_id IS NOT NULL AND state IN ('failed', 'restored')`

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateRun, error) {
		var body generated.UpdateResume

		if err := httpapi.Decode(r, &body); err != nil {
			return generated.UpdateRun{}, err
		}

		return handler.decide(ctx, id, "update.resumed", func(tx pgx.Tx, found *run) error {
			if found.Server != nil && found.Server.State == generated.UpdateResultPending {
				blockers, err := handler.review(ctx, tx, found)

				if err != nil {
					return err
				}

				if len(blockers) > 0 {
					return blocked(blockers)
				}
			}

			if body.RetryFailed != nil && *body.RetryFailed {
				if _, err := tx.Exec(ctx, again, id); err != nil {
					return fmt.Errorf("repeat failed agents: %w", err)
				}
			}

			_, err := tx.Exec(ctx, statement, id)

			return err
		})
	})
}

// review returns what prevents the server of a stored run from being replaced now.
func (handler *Handler) review(ctx context.Context, tx pgx.Tx, found *run) ([]generated.UpdateNotice, error) {
	state, err := handler.load(ctx, tx)

	if err != nil {
		return nil, err
	}

	made, err := handler.devise(ctx, tx, state, choices{
		version: &found.ToVersion, selection: new(generated.UpdateSelectServer), snapshot: &found.Snapshot,
	})

	if err != nil {
		return nil, err
	}

	return made.Blockers, nil
}

// CancelUpdate ends a run. What has begun is finished first.
func (handler *Handler) CancelUpdate(w http.ResponseWriter, r *http.Request, id generated.UpdateRunPath) {
	const statement = "UPDATE update_runs SET state = 'running', cancelling = true WHERE id = $1"

	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateRun, error) {
		return handler.decide(ctx, id, "update.cancelled", func(tx pgx.Tx, found *run) error {
			busy := found.Agents.Running > 0 ||
				(found.Server != nil && found.Server.State == generated.UpdateResultRunning)

			if busy {
				_, err := tx.Exec(ctx, statement, id)

				return err
			}

			return conclude(ctx, tx, id, generated.UpdateRunCancelled, "", "")
		})
	})
}

// conclude ends a run and whatever has not begun.
func conclude(
	ctx context.Context, tx pgx.Tx, id uuid.UUID, state generated.UpdateRunState, code string, message string,
) error {
	const end = `
		UPDATE update_runs SET state = $2, code = nullif($3, ''), message = nullif($4, ''), starts_at = NULL,
			finished_at = clock_timestamp()
		WHERE id = $1`

	const abandon = `
		UPDATE update_results SET state = 'cancelled', finished_at = clock_timestamp()
		WHERE run_id = $1 AND state = 'pending'`

	if _, err := tx.Exec(ctx, end, id, state, code, message); err != nil {
		return fmt.Errorf("end update run: %w", err)
	}

	if _, err := tx.Exec(ctx, abandon, id); err != nil {
		return fmt.Errorf("end update run: %w", err)
	}

	return nil
}
