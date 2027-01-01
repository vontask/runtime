package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/update"
)

const (
	// reportLimit bounds what one agent may send.
	reportLimit = 1 << 20

	// stepLimit and textLimit bound what is kept of it.
	stepLimit = 200

	textLimit = 500
)

var stages = []update.Stage{
	update.StageVerifying, update.StageStaging, update.StageDraining, update.StageStopping, update.StageSnapshot,
	update.StageMigrating, update.StageChecking, update.StageCommitted, update.StageRestoring,
}

var outcomes = []update.Outcome{update.OutcomeStarted, update.OutcomeSucceeded, update.OutcomeFailed}

type agentPosition struct {
	Workspace string `json:"workspace"`

	Name string `json:"name"`

	ID uuid.UUID `json:"id"`
}

func (position agentPosition) compare(other agentPosition) int {
	if order := strings.Compare(position.Workspace, other.Workspace); order != 0 {
		return order
	}

	if order := strings.Compare(position.Name, other.Name); order != 0 {
		return order
	}

	return strings.Compare(position.ID.String(), other.ID.String())
}

// ListUpdateAgents returns the version of every agent in the installation.
func (handler *Handler) ListUpdateAgents(
	w http.ResponseWriter, r *http.Request, params generated.ListUpdateAgentsParams,
) {
	administer(w, r, http.StatusOK, func(ctx context.Context) (generated.UpdateAgentPage, error) {
		limit := httpapi.Limit(params.Limit)
		after, err := httpapi.Position[agentPosition](params.Cursor)

		if err != nil {
			return generated.UpdateAgentPage{}, err
		}

		now, err := readClock(ctx, handler.pool)

		if err != nil {
			return generated.UpdateAgentPage{}, err
		}

		machines, err := loadMachines(ctx, handler.pool)

		if err != nil {
			return generated.UpdateAgentPage{}, err
		}

		place := func(item machine) agentPosition {
			return agentPosition{Workspace: item.tenant, Name: item.name, ID: item.id}
		}

		// The order of the database depends on its collation, which the cursor cannot repeat.
		slices.SortFunc(machines, func(first, second machine) int { return place(first).compare(place(second)) })

		var chosen []machine

		for _, machine := range machines {
			hidden := (params.WorkspaceID != nil && machine.workspace != *params.WorkspaceID) ||
				(params.Standing != nil && machine.standing(handler.options.Version) != *params.Standing) ||
				(after != nil && place(machine).compare(*after) <= 0)

			if !hidden && len(chosen) <= limit {
				chosen = append(chosen, machine)
			}
		}

		chosen, next, err := httpapi.Paginate(chosen, limit, place)

		if err != nil {
			return generated.UpdateAgentPage{}, err
		}

		last, err := loadLast(ctx, handler.pool, chosen)

		if err != nil {
			return generated.UpdateAgentPage{}, err
		}

		items := make([]generated.UpdateAgent, len(chosen))

		for index, machine := range chosen {
			items[index] = generated.UpdateAgent{
				AgentID: machine.id, Name: machine.name, WorkspaceID: machine.workspace, WorkspaceName: machine.tenant,
				Version: machine.build, Platform: machine.platform, Protocol: machine.protocol, State: machine.state(now),
				Standing: machine.standing(handler.options.Version), Updater: machine.describeUpdater(now),
				LastResult: last[machine.id],
			}
		}

		return generated.UpdateAgentPage{Items: items, NextCursor: next}, nil
	})
}

// loadLast returns the newest result of each agent that has one.
func loadLast(
	ctx context.Context, source database.Source, machines []machine,
) (map[uuid.UUID]*generated.UpdateResult, error) {
	const statement = resultSelect + `
		JOIN (
			SELECT DISTINCT ON (agent_id) id FROM update_results
			WHERE agent_id = ANY ($1) AND started_at IS NOT NULL ORDER BY agent_id, started_at DESC
		) newest ON newest.id = r.id`

	ids := make([]uuid.UUID, len(machines))

	for index, machine := range machines {
		ids[index] = machine.id
	}

	rows, err := source.Query(ctx, statement, ids)

	if err != nil {
		return nil, fmt.Errorf("read the last updates of agents: %w", err)
	}

	found, err := pgx.CollectRows(rows, scanResult)

	if err != nil {
		return nil, fmt.Errorf("read the last updates of agents: %w", err)
	}

	last := make(map[uuid.UUID]*generated.UpdateResult, len(found))

	for index := range found {
		last[*found[index].AgentID] = &found[index].UpdateResult
	}

	return last, nil
}

// ServeAgent stores what an agent says about its software and tells it which version to ask its updater for. Agents of
// every protocol version use it, so it never refuses an unknown member.
func (handler *Handler) ServeAgent(w http.ResponseWriter, r *http.Request, agent uuid.UUID, _ uuid.UUID) error {
	const note = "UPDATE agents SET build = $2 WHERE id = $1 AND build IS DISTINCT FROM $2"

	const keep = `
		INSERT INTO agent_updaters (agent_id, kind, version, busy, silent, heard_at) VALUES ($1, $2, $3, $4, $5, now())
		ON CONFLICT (agent_id) DO UPDATE SET kind = excluded.kind, version = excluded.version, busy = excluded.busy,
			silent = excluded.silent, heard_at = excluded.heard_at`

	const forget = "DELETE FROM agent_updaters WHERE agent_id = $1"

	const active = "SELECT EXISTS (SELECT FROM update_results WHERE agent_id = $1 AND state = 'running')"

	var report protocol.UpdateReport

	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, reportLimit)).Decode(&report); err != nil {
		if _, large := errors.AsType[*http.MaxBytesError](err); large {
			return fault.New(http.StatusRequestEntityTooLarge, "body_too_large", "The request body is too large.")
		}

		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return fault.Invalid("The request body is incomplete.")
		}

		return fault.Invalid("The request body is not valid JSON for this endpoint.")
	}

	ctx := r.Context()

	if version := clean(report.Version); version != "" {
		if _, err := handler.pool.Exec(ctx, note, agent, version); err != nil {
			return fmt.Errorf("store the version of an agent: %w", err)
		}
	}

	status := report.Status

	known := status != nil && status.Component == update.ComponentAgent &&
		(status.Kind == update.KindDocker || status.Kind == update.KindProcess)

	var err error

	if known {
		busy := status.Replacement != nil && !status.Replacement.Ended()

		_, err = handler.pool.Exec(ctx, keep, agent, status.Kind, clean(status.Updater), busy, report.Silent)
	} else {
		_, err = handler.pool.Exec(ctx, forget, agent)
	}

	if err != nil {
		return fmt.Errorf("store the updater of an agent: %w", err)
	}

	var busy bool

	if err := handler.pool.QueryRow(ctx, active, agent).Scan(&busy); err != nil {
		return fmt.Errorf("find the update of an agent: %w", err)
	}

	if !busy {
		w.WriteHeader(http.StatusNoContent)

		return nil
	}

	var order *protocol.UpdateOrder

	err = handler.change(ctx, func(tx pgx.Tx) (failure error) {
		order, failure = handler.hear(ctx, tx, agent, report)

		return failure
	})

	if err != nil {
		return err
	}

	if order == nil {
		w.WriteHeader(http.StatusNoContent)

		return nil
	}

	httpapi.Respond(w, r, http.StatusOK, order)

	return nil
}

// hear applies a report to the running replacement of an agent and returns what the agent still has to ask for.
func (handler *Handler) hear(
	ctx context.Context, tx pgx.Tx, agent uuid.UUID, report protocol.UpdateReport,
) (*protocol.UpdateOrder, error) {
	rows, err := tx.Query(ctx, resultSelect+"WHERE r.agent_id = $1 AND r.state = 'running' FOR UPDATE", agent)

	if err != nil {
		return nil, fmt.Errorf("read the update of an agent: %w", err)
	}

	item, err := pgx.CollectOneRow(rows, scanResult)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read the update of an agent: %w", err)
	}

	var replacement *update.Replacement

	if report.Status != nil {
		replacement = report.Status.Replacement
	}

	changed := false
	adopted := replacement != nil && replacement.ID == item.request.String()

	switch {
	case adopted:
		changed, err = absorb(ctx, tx, &item, replacement, false)
	case report.Version == item.ToVersion:
		// A person has installed the version by hand.
		changed, item.State = true, generated.UpdateResultSucceeded
		_, err = tx.Exec(ctx, endResult, item.id, item.State, "", "")
	default:
		return &protocol.UpdateOrder{ID: item.request.String(), Version: item.ToVersion}, nil
	}

	if err != nil || !changed {
		return nil, err
	}

	if item.State == generated.UpdateResultRunning {
		err = notify(ctx, tx, item)
	} else {
		err = witness(ctx, tx, item)

		handler.stir()
	}

	if err != nil {
		return nil, err
	}

	return nil, announce(ctx, tx, "runtime.update_changed", *item.RunID)
}

// absorb stores what a journal says about a running replacement and reports whether anything visible has changed.
func absorb(
	ctx context.Context, tx pgx.Tx, item *result, replacement *update.Replacement, trusted bool,
) (bool, error) {
	const note = `
		INSERT INTO update_steps (result_id, request_id, sequence, stage, outcome, code, message, at)
		VALUES ($1, $2, $3, $4, $5, nullif($6, ''), $7, $8) ON CONFLICT (request_id, sequence) DO NOTHING`

	const store = `
		UPDATE update_results SET state = $2, stage = $3, code = nullif($4, ''), message = nullif($5, ''), remedy = $6,
			copy = nullif($7, ''), heard_at = clock_timestamp(),
			finished_at = CASE WHEN $2 <> 'running' THEN clock_timestamp() END, settled = $2 NOT IN ('running', 'succeeded')
		WHERE id = $1`

	states := map[update.State]generated.UpdateResultState{
		update.StateRunning: generated.UpdateResultRunning, update.StateSucceeded: generated.UpdateResultSucceeded,
		update.StateRestored: generated.UpdateResultRestored, update.StateFailed: generated.UpdateResultFailed,
	}

	state, valid := states[replacement.State]

	if !valid || !slices.Contains(stages, replacement.Stage) {
		return false, fault.Invalid("The status of the updater is not valid.")
	}

	batch := &pgx.Batch{}

	for _, step := range replacement.Steps[:min(len(replacement.Steps), stepLimit)] {
		if !slices.Contains(stages, step.Stage) || !slices.Contains(outcomes, step.Outcome) {
			continue
		}

		batch.Queue(
			note, item.id, item.request, step.Sequence, step.Stage, step.Outcome, clean(step.Code), clean(step.Message),
			step.At,
		)
	}

	remedy, copied := describeRemedy(replacement.Remedy, trusted), ""

	if trusted {
		copied = replacement.Copy
	}

	code, message := clean(replacement.Code), clean(replacement.Message)

	batch.Queue(store, item.id, state, replacement.Stage, code, message, remedy, copied)

	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return false, fmt.Errorf("store the journal of an updater: %w", err)
	}

	stage := generated.UpdateStage(replacement.Stage)
	changed := item.State != state || item.Stage == nil || *item.Stage != stage

	item.State, item.Stage, item.Code, item.Message = state, &stage, &code, &message

	return changed, nil
}

// describeRemedy leaves out the commands of an agent. An administrator would run them, and a machine that somebody has
// taken over must not be able to suggest any.
func describeRemedy(remedy *update.Remedy, trusted bool) *generated.UpdateRemedy {
	if remedy == nil {
		return nil
	}

	described := &generated.UpdateRemedy{
		Automatic: remedy.Automatic, Message: clean(remedy.Message), Instructions: []generated.UpdateInstruction{},
	}

	for _, instruction := range remedy.Instructions[:min(len(remedy.Instructions), 20)] {
		item := generated.UpdateInstruction{Text: clean(instruction.Text)}

		if trusted && instruction.Command != "" {
			item.Command = &instruction.Command
		}

		described.Instructions = append(described.Instructions, item)
	}

	return described
}

// clean shortens text from another machine and removes what the database cannot store.
func clean(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", "")
	letters := []rune(text)

	return string(letters[:min(len(letters), textLimit)])
}

// notify tells the workspace of an agent that its update has moved on.
func notify(ctx context.Context, tx pgx.Tx, item result) error {
	return events.Append(ctx, tx, events.Event{
		Workspace: *item.WorkspaceID, Type: "agent.update_changed", Resource: *item.AgentID,
	})
}

// witness records in the log of its workspace how the update of an agent ended.
func witness(ctx context.Context, tx pgx.Tx, item result) error {
	entry := audit.Record{
		Workspace: *item.WorkspaceID, Action: "agent.update_finished", Kind: "agent", Resource: *item.AgentID,
		Details: map[string]any{"from": item.FromVersion, "to": item.ToVersion, "state": item.State},
	}

	if item.State == generated.UpdateResultFailed || item.State == generated.UpdateResultRestored {
		entry.Outcome, entry.Code = audit.Failed, "update_failed"
	}

	if err := audit.Write(ctx, tx, entry); err != nil {
		return err
	}

	return notify(ctx, tx, item)
}
