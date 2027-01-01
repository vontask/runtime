package bulk

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// stepInterval is how often an operation looks at the results of its instances.
const stepInterval = time.Second

const (
	codeFailures = "failure_limit"

	codeAuthor = "author_refused"
)

// job is an unfinished operation as the worker sees it.
type job struct {
	id uuid.UUID

	workspace uuid.UUID

	action generated.BulkAction

	// hooks is what run-hooks runs.
	hooks *generated.HookSelection

	state generated.BulkState

	batch int

	parallel int

	failures int

	reason *string

	expires *time.Time

	author access.Principal
}

// tally counts the results of an operation. Failures are those since somebody last resumed it.
type tally struct {
	pending int

	running int

	failed int
}

// verdict is the result of one instance.
type verdict struct {
	instance uuid.UUID

	state generated.BulkResultState

	operation *uuid.UUID

	code *string

	message *string
}

func (handler *Handler) signal() {
	select {
	case handler.wake <- struct{}{}:
	default:
	}
}

// Run works on every unfinished operation until the context ends. All of its state is in the database, so another
// server continues what this one leaves behind.
func (handler *Handler) Run(ctx context.Context) {
	ticker := time.NewTicker(stepInterval)

	defer ticker.Stop()

	for {
		if err := handler.Advance(ctx); err != nil && ctx.Err() == nil {
			handler.logger.WarnContext(ctx, "Bulk operations could not continue.", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-handler.wake:
		}
	}
}

// Advance takes every unfinished operation one step further.
func (handler *Handler) Advance(ctx context.Context) error {
	const statement = `
		SELECT id FROM bulk_operations b WHERE finished_at IS NULL AND (state <> 'paused' OR EXISTS (
			SELECT 1 FROM bulk_results t WHERE t.bulk_id = b.id AND t.state = 'running'
		)) ORDER BY id`

	rows, err := handler.pool.Query(ctx, statement)

	if err != nil {
		return fmt.Errorf("find bulk operations: %w", err)
	}

	unfinished, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("find bulk operations: %w", err)
	}

	failures := make([]error, len(unfinished))

	for index, id := range unfinished {
		failures[index] = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			return handler.step(ctx, tx, id)
		})
	}

	return errors.Join(failures...)
}

// step holds the operation's row until the results of its commands are stored, so only one server works on it. If the
// server stops before that, the next step repeats the commands, whose keys make them return the same operations.
func (handler *Handler) step(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	job, err := claim(ctx, tx, id)

	if err != nil || job == nil {
		return err
	}

	followed, err := follow(ctx, tx, id)

	if err != nil {
		return err
	}

	counts, err := measure(ctx, tx, id)

	if err != nil {
		return err
	}

	started := 0

	if job.state == generated.BulkRunning && counts.pending > 0 {
		code := ""

		if counts.failed > job.failures {
			code = codeFailures
		} else if code, err = identifyAuthor(ctx, tx, job); err != nil {
			return err
		}

		if code != "" {
			return pause(ctx, tx, job, code)
		}

		started, err = handler.begin(ctx, tx, job, counts)

		if err != nil {
			return err
		}

		// Some may have been refused at once.
		counts, err = measure(ctx, tx, id)

		if err != nil {
			return err
		}
	}

	if counts.pending+counts.running == 0 {
		return finish(ctx, tx, job)
	}

	if followed+started == 0 {
		return nil
	}

	return announce(ctx, tx, job)
}

// claim locks an operation. It returns nil when another server is working on it or it has finished.
func claim(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*job, error) {
	const statement = `
		SELECT id, workspace_id, action, state, batch_size, parallel, failure_limit + forgiven, author_kind, author_id,
			author_name, reason, expires_at, hook_selection
		FROM bulk_operations WHERE id = $1 AND finished_at IS NULL FOR UPDATE SKIP LOCKED`

	var found job

	author := &found.author

	err := tx.QueryRow(ctx, statement, id).Scan(
		&found.id, &found.workspace, &found.action, &found.state, &found.batch, &found.parallel, &found.failures,
		&author.Kind, &author.ID, &author.Name, &found.reason, &found.expires, &found.hooks,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("claim bulk operation: %w", err)
	}

	return &found, nil
}

// follow takes over the results of commands that have ended, and returns how many there were.
func follow(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	const statement = `
		UPDATE bulk_results t SET state = o.state,
			code = CASE WHEN o.state <> 'succeeded' THEN coalesce(o.code, o.state) END,
			message = CASE WHEN o.state <> 'succeeded' THEN coalesce(o.message, 'The operation did not succeed.') END
		FROM operations o
		WHERE t.bulk_id = $1 AND t.state = 'running' AND o.id = t.operation_id
			AND o.state IN ('succeeded', 'failed', 'cancelled')`

	// An operation can disappear with the agent or instance it belonged to.
	const forget = `
		UPDATE bulk_results t SET state = 'skipped', code = 'operation_missing',
			message = 'The operation no longer exists, so its result is unknown.'
		WHERE t.bulk_id = $1 AND t.state = 'running'
			AND NOT EXISTS (SELECT 1 FROM operations o WHERE o.id = t.operation_id)`

	changed := 0

	for _, update := range []string{statement, forget} {
		tag, err := tx.Exec(ctx, update, id)

		if err != nil {
			return 0, fmt.Errorf("follow operations: %w", err)
		}

		changed += int(tag.RowsAffected())
	}

	return changed, nil
}

func measure(ctx context.Context, tx pgx.Tx, id uuid.UUID) (tally, error) {
	const statement = `
		SELECT count(*) FILTER (WHERE state = 'pending'), count(*) FILTER (WHERE state = 'running'),
			count(*) FILTER (WHERE state = 'failed')
		FROM bulk_results WHERE bulk_id = $1`

	var found tally

	if err := tx.QueryRow(ctx, statement, id).Scan(&found.pending, &found.running, &found.failed); err != nil {
		return found, fmt.Errorf("measure bulk operation: %w", err)
	}

	return found, nil
}

// identifyAuthor completes the principal of a token, and returns a code when it no longer works. What the author may do
// is checked for each instance.
func identifyAuthor(ctx context.Context, tx pgx.Tx, job *job) (string, error) {
	const statement = `
		SELECT t.owner_id, u.name FROM tokens t JOIN users u ON u.id = t.owner_id
		WHERE t.id = $1 AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > now())`

	if job.author.Kind != access.KindToken {
		return "", nil
	}

	job.author.Workspace = job.workspace

	err := tx.QueryRow(ctx, statement, job.author.ID).Scan(&job.author.Owner, &job.author.OwnerName)

	if errors.Is(err, pgx.ErrNoRows) {
		return codeAuthor, nil
	}

	if err != nil {
		return "", fmt.Errorf("read token: %w", err)
	}

	return "", nil
}

// begin commands the next instances of the current batch, as the author, and returns how many. The batch ends when
// each of its instances has a result.
func (handler *Handler) begin(ctx context.Context, tx pgx.Tx, job *job, counts tally) (int, error) {
	const next = `
		SELECT instance_id FROM bulk_results
		WHERE bulk_id = $1 AND state = 'pending' AND position / $2 = (
			SELECT min(position) / $2 FROM bulk_results WHERE bulk_id = $1 AND state IN ('pending', 'running')
		)
		ORDER BY position LIMIT $3`

	const store = `
		UPDATE bulk_results SET state = $3, operation_id = $4, code = $5, message = $6
		WHERE bulk_id = $1 AND instance_id = $2`

	if counts.running >= job.parallel {
		return 0, nil
	}

	rows, err := tx.Query(ctx, next, job.id, job.batch, job.parallel-counts.running)

	if err != nil {
		return 0, fmt.Errorf("choose instances: %w", err)
	}

	instances, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return 0, fmt.Errorf("choose instances: %w", err)
	}

	for _, found := range handler.command(ctx, job, instances) {
		if found.state == generated.ResultPending {
			continue
		}

		_, err := tx.Exec(ctx, store, job.id, found.instance, found.state, found.operation, found.code, found.message)

		if err != nil {
			return 0, fmt.Errorf("store result: %w", err)
		}
	}

	return len(instances), nil
}

// command queues the commands a few at a time, each in a transaction of its own. An instance stays pending when the
// server stops meanwhile.
func (handler *Handler) command(ctx context.Context, job *job, instances []uuid.UUID) []verdict {
	// Every command needs a connection.
	const width = 4

	var group sync.WaitGroup

	verdicts := make([]verdict, len(instances))
	slots := make(chan struct{}, width)
	key := "bulk/" + job.id.String()
	principal := access.Attach(ctx, job.author)

	for index, instance := range instances {
		slots <- struct{}{}

		group.Go(func() {
			defer func() { <-slots }()

			var outcome generated.InstanceOutcome
			var err error

			switch job.action {
			case generated.BulkHold:
				reason := ""
				if job.reason != nil {
					reason = *job.reason
				}
				outcome, err = handler.commander.HoldMember(
					principal, job.workspace, instance, reason, job.expires, &key,
				)
			case generated.BulkRelease:
				outcome, err = handler.commander.ReleaseMember(
					principal, job.workspace, instance, job.reason, &key,
				)
			default:
				outcome, err = handler.commander.CommandMember(
					principal, job.workspace, instance, generated.InstanceCommandAction(job.action), job.hooks,
					&key,
				)
			}

			if err != nil {
				verdicts[index] = verdict{instance: instance, state: generated.ResultPending}

				return
			}

			verdicts[index] = judge(instance, outcome)
		})
	}

	group.Wait()

	return verdicts
}

// judge tells what the author may not do from what cannot be done to the instance now.
func judge(instance uuid.UUID, outcome generated.InstanceOutcome) verdict {
	if outcome.Error == nil {
		if outcome.Operation == nil {
			return verdict{instance: instance, state: generated.ResultSucceeded}
		}

		return verdict{instance: instance, state: generated.ResultRunning, operation: &outcome.Operation.ID}
	}

	found := verdict{
		instance: instance, state: generated.ResultSkipped, code: &outcome.Error.Code, message: &outcome.Error.Message,
	}

	switch *found.code {
	case "forbidden", "not_found", "approval_required":
		found.state = generated.ResultRefused
	case "internal":
		found.state = generated.ResultFailed
	}

	return found
}

func pause(ctx context.Context, tx pgx.Tx, job *job, code string) error {
	const statement = "UPDATE bulk_operations SET state = 'paused', code = $2 WHERE id = $1"

	if _, err := tx.Exec(ctx, statement, job.id, code); err != nil {
		return fmt.Errorf("pause bulk operation: %w", err)
	}

	details := map[string]any{"action": job.action, "code": code}

	return record(ctx, tx, job.workspace, job.id, "bulk_operation.paused", details)
}

func finish(ctx context.Context, tx pgx.Tx, job *job) error {
	const statement = `
		UPDATE bulk_operations SET finished_at = now(), code = NULL,
			state = CASE WHEN state = 'cancelled' THEN state ELSE 'finished' END
		WHERE id = $1`

	if _, err := tx.Exec(ctx, statement, job.id); err != nil {
		return fmt.Errorf("finish bulk operation: %w", err)
	}

	return announce(ctx, tx, job)
}

// announce lets an open page read the progress again.
func announce(ctx context.Context, tx pgx.Tx, job *job) error {
	return events.Append(ctx, tx, events.Event{
		Workspace: job.workspace, Type: "bulk_operation.progressed", Resource: job.id,
	})
}
