// Package bulk owns requests that act on many instances. It fixes their targets, works on them in the background a few at
// a time, and keeps a result for each instance.
package bulk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
)

// Defaults keep a request that says nothing about its pace from stopping a whole fleet at once.
const (
	defaultBatch = 25

	defaultParallel = 5

	defaultFailures = 3
)

// Commander commands one instance, as the context's principal. It authorises, governs, and audits the command, and
// returns an error only when it could not decide.
type Commander interface {
	CommandMember(
		ctx context.Context,
		workspace uuid.UUID,
		instance uuid.UUID,
		action generated.InstanceCommandAction,
		hooks *generated.HookSelection,
		key *string,
	) (generated.InstanceOutcome, error)

	HoldMember(
		ctx context.Context,
		workspace uuid.UUID,
		instance uuid.UUID,
		reason string,
		expiresAt *time.Time,
		key *string,
	) (generated.InstanceOutcome, error)

	ReleaseMember(
		ctx context.Context,
		workspace uuid.UUID,
		instance uuid.UUID,
		reason *string,
		key *string,
	) (generated.InstanceOutcome, error)
}

// Handler serves bulk operations and works on them.
type Handler struct {
	pool *pgxpool.Pool

	commander Commander

	logger *slog.Logger

	// wake starts work on a new or resumed operation without waiting for the next tick.
	wake chan struct{}
}

func NewHandler(pool *pgxpool.Pool, commander Commander, logger *slog.Logger) *Handler {
	return &Handler{pool: pool, commander: commander, logger: logger, wake: make(chan struct{}, 1)}
}

// position is where a page of instances ended.
type position struct {
	Name string `json:"n"`

	ID uuid.UUID `json:"i"`
}

func (handler *Handler) PreviewBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.BulkPreviewCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := access.Reachable(ctx, handler.pool, workspace, access.InstanceControl); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	found, err := resolve(ctx, handler.pool, workspace, body.Selection)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	preview, err := describeTargets(found, body)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, preview)
}

func describeTargets(found targets, body generated.BulkPreviewCreate) (generated.BulkPreview, error) {
	preview := generated.BulkPreview{
		Applications: []generated.BulkShare{}, Digest: digest(found.items), Incomplete: found.incomplete,
		Total: len(found.items),
	}

	after, err := httpapi.Position[position](body.Cursor)

	if err != nil {
		return preview, err
	}

	limit := httpapi.Limit(body.Limit)
	search := ""

	if body.Search != nil {
		search = strings.ToLower(*body.Search)
	}

	places := map[uuid.UUID]int{}
	listed := []generated.BulkTarget{}
	reached := after == nil

	for _, item := range found.items {
		index, known := places[item.application]

		if !known {
			index = len(preview.Applications)
			places[item.application] = index
			share := generated.BulkShare{ApplicationID: item.application, Name: item.title}
			preview.Applications = append(preview.Applications, share)
		}

		preview.Applications[index].Count++

		if !item.controlled {
			preview.Refused++
		}

		if reached && len(listed) <= limit && strings.Contains(strings.ToLower(item.name), search) {
			listed = append(listed, generated.BulkTarget{
				ApplicationID: item.application, EnvironmentID: item.environment, InstanceID: item.instance, Name: item.name,
				Refused: !item.controlled,
			})
		}

		reached = reached || item.instance == after.ID
	}

	slices.SortStableFunc(preview.Applications, func(first generated.BulkShare, second generated.BulkShare) int {
		return second.Count - first.Count
	})

	preview.Items, preview.NextCursor, err = httpapi.Paginate(listed, limit, func(item generated.BulkTarget) position {
		return position{Name: item.Name, ID: item.InstanceID}
	})

	return preview, err
}

func (handler *Handler) CreateBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.CreateBulkOperationParams,
) {
	ctx := r.Context()

	var body generated.BulkOperationCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// A caller who may command nothing gets one refusal and not one for each instance.
	if err := access.Reachable(ctx, handler.pool, workspace, access.InstanceControl); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondCreated(w, r, workspace, func(tx pgx.Tx) (uuid.UUID, error) {
		return createOperation(ctx, tx, workspace, body, params.IdempotencyKey)
	})
}

func (handler *Handler) RetryBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.BulkPath,
	params generated.RetryBulkOperationParams,
) {
	ctx := r.Context()

	handler.respondCreated(w, r, workspace, func(tx pgx.Tx) (uuid.UUID, error) {
		return repeatOperation(ctx, tx, workspace, id, params.IdempotencyKey)
	})
}

func (handler *Handler) respondCreated(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	create func(tx pgx.Tx) (uuid.UUID, error),
) {
	ctx := r.Context()

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		id, err = create(tx)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.signal()
	handler.respondOperation(w, r, http.StatusCreated, workspace, id)
}

// draft is a bulk operation that is about to be created.
type draft struct {
	id uuid.UUID

	workspace uuid.UUID

	action generated.BulkAction

	hooks *generated.HookSelection

	batch int

	parallel int

	failures int

	reason *string

	expires *time.Time

	origin *uuid.UUID

	found targets
}

func createOperation(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.BulkOperationCreate,
	key *string,
) (uuid.UUID, error) {
	command := generated.InstanceCommandAction(body.Action)

	if _, err := fleet.CheckSelection(command, body.Hooks); err != nil {
		return uuid.Nil, err
	}

	id, created, err := reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace, Action: "bulk_operation.create", Key: key, Body: body,
	})

	if err != nil || !created {
		return id, err
	}

	found, err := resolve(ctx, tx, workspace, body.Selection)

	if err != nil {
		return uuid.Nil, err
	}

	if digest(found.items) != body.Digest {
		return uuid.Nil, fault.Conflict(
			"targets_changed", "The chosen instances have changed. Read the targets again and confirm them.",
		)
	}

	if len(found.items) == 0 {
		return uuid.Nil, fault.Conflict("bulk_empty", "There is no instance that you can read.")
	}

	if body.Action != generated.BulkHold && body.Action != generated.BulkRelease &&
		(body.Reason != nil || body.ExpiresAt != nil) {
		return uuid.Nil, fault.Invalid("A reason and expiry apply only to hold and release actions.")
	}

	var reason *string
	if body.Reason != nil {
		trimmed := strings.TrimSpace(*body.Reason)
		if trimmed == "" || len(*body.Reason) > 500 {
			return uuid.Nil, fault.Invalid("A reason has 1 to 500 characters.")
		}
		reason = &trimmed
	}

	if body.Action == generated.BulkHold {
		if reason == nil {
			return uuid.Nil, fault.Invalid("A hold action needs a reason.")
		}
		if body.ExpiresAt != nil && !body.ExpiresAt.After(time.Now().UTC()) {
			return uuid.Nil, fault.Invalid("The expiry must be in the future.")
		}
	}

	if body.ExpiresAt != nil && body.Action != generated.BulkHold {
		return uuid.Nil, fault.Invalid("An expiry applies only to a hold action.")
	}

	refused := slices.ContainsFunc(found.items, func(item target) bool { return !item.controlled })

	if body.RequireAll != nil && *body.RequireAll && refused {
		return uuid.Nil, fault.New(
			http.StatusForbidden, "targets_refused", "You may not control every chosen instance, so nothing was done.",
		)
	}

	return id, storeOperation(ctx, tx, draft{
		id: id, workspace: workspace, action: body.Action, hooks: body.Hooks, found: found,
		reason: reason, expires: body.ExpiresAt,
		batch:    orDefault(body.BatchSize, defaultBatch),
		parallel: orDefault(body.Parallel, defaultParallel),
		failures: orDefault(body.FailureLimit, defaultFailures),
	})
}

func reserve(ctx context.Context, tx pgx.Tx, claim idempotency.Claim) (uuid.UUID, bool, error) {
	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, false, fmt.Errorf("create bulk operation ID: %w", err)
	}

	claim.Resource = id

	return idempotency.Reserve(ctx, tx, claim)
}

func orDefault(value *int, fallback int) int {
	if value == nil {
		return fallback
	}

	return *value
}

// repeatOperation creates an operation with the failed instances of an ended one that the caller can still read.
func repeatOperation(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	origin uuid.UUID,
	key *string,
) (uuid.UUID, error) {
	failed := `
		SELECT i.id, i.name, i.application_id, i.environment_id, ARRAY(SELECT jsonb_array_elements_text(t.reasons)),
			` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 3) + `
		FROM bulk_results t JOIN instances i ON i.id = t.instance_id
		WHERE i.workspace_id = $1 AND t.bulk_id = $2 AND t.state = 'failed' AND i.removed_at IS NULL ORDER BY i.name, i.id`

	id, created, err := reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace, Action: "bulk_operation.retry", Key: key, Body: map[string]any{"origin": origin},
	})

	if err != nil || !created {
		return id, err
	}

	previous, err := lockOperation(ctx, tx, workspace, origin)

	if err != nil {
		return uuid.Nil, err
	}

	if previous.FinishedAt == nil {
		return uuid.Nil, fault.Conflict("bulk_active", "Wait until the bulk operation has ended, or cancel it first.")
	}

	found := targets{summary: previous.Selection, incomplete: previous.Incomplete}

	rows, err := tx.Query(
		ctx, failed, workspace, origin, access.Subject(ctx), access.Allowed(ctx, access.InstanceRead),
	)

	if err != nil {
		return uuid.Nil, fmt.Errorf("read failed instances: %w", err)
	}

	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (item target, err error) {
		var seen bool

		err = row.Scan(&item.instance, &item.name, &item.application, &item.environment, &item.reasons, &seen)

		if seen {
			found.items = append(found.items, item)
		} else {
			found.incomplete = true
		}

		return item, err
	})

	if err != nil {
		return uuid.Nil, fmt.Errorf("read failed instances: %w", err)
	}

	if len(found.items) == 0 {
		return uuid.Nil, fault.Conflict("bulk_empty", "No instance failed that you can still read.")
	}

	return id, storeOperation(ctx, tx, draft{
		id: id, workspace: workspace, action: previous.Action, hooks: previous.Hooks, origin: &origin, found: found,
		reason: previous.Reason, expires: previous.ExpiresAt,
		batch: previous.BatchSize, parallel: previous.Parallel, failures: previous.FailureLimit,
	})
}

func storeOperation(ctx context.Context, tx pgx.Tx, draft draft) error {
	const insert = `
		INSERT INTO bulk_operations (id, workspace_id, action, batch_size, parallel, failure_limit, selection, incomplete,
			origin_id, author_kind, author_id, author_name, reason, expires_at, hook_selection)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`

	const enlist = `
		INSERT INTO bulk_results (bulk_id, instance_id, position, reasons)
		SELECT $1, t.instance, t.position, t.reasons
		FROM jsonb_to_recordset($2) AS t (instance uuid, position integer, reasons jsonb)`

	type entry struct {
		Instance uuid.UUID `json:"instance"`

		Position int `json:"position"`

		Reasons []string `json:"reasons"`
	}

	entries := make([]entry, len(draft.found.items))

	for index, item := range spread(draft.found.items) {
		entries[index] = entry{Instance: item.instance, Position: index, Reasons: item.reasons}
	}

	content, err := json.Marshal(entries)

	if err != nil {
		return fmt.Errorf("encode targets: %w", err)
	}

	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx, insert, draft.id, draft.workspace, draft.action, draft.batch, draft.parallel, draft.failures,
		draft.found.summary, draft.found.incomplete, draft.origin, author.Kind, author.ID, author.Name,
		draft.reason, draft.expires, draft.hooks,
	)

	if err != nil {
		return fmt.Errorf("create bulk operation: %w", err)
	}

	if _, err := tx.Exec(ctx, enlist, draft.id, content); err != nil {
		return fmt.Errorf("store targets: %w", err)
	}

	details := map[string]any{
		"action": draft.action, "targets": len(entries), "names": draft.found.summary.Names,
		"incomplete": draft.found.incomplete,
	}

	if draft.origin != nil {
		details["originId"] = *draft.origin
	}

	return record(ctx, tx, draft.workspace, draft.id, "bulk_operation.created", details)
}

func record(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	action string,
	details map[string]any,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace, Action: action, Kind: "bulk_operation", Resource: id, Details: details,
	})
}

const operationColumns = `b.id, b.action, b.state, b.code, b.batch_size, b.parallel, b.failure_limit, b.selection,
	b.incomplete, b.origin_id, b.author_kind, b.author_id, b.author_name, b.created_at, b.finished_at, b.reason,
	b.expires_at, b.hook_selection`

func scanOperation(row pgx.CollectableRow) (item generated.BulkOperation, err error) {
	author := &item.Author

	err = row.Scan(
		&item.ID, &item.Action, &item.State, &item.Code, &item.BatchSize, &item.Parallel, &item.FailureLimit,
		&item.Selection, &item.Incomplete, &item.OriginID, &author.Kind, &author.ID, &author.Name, &item.CreatedAt,
		&item.FinishedAt, &item.Reason, &item.ExpiresAt, &item.Hooks,
	)

	return item, err
}

// supervises reports whether the caller may see and control the bulk operations of others.
func supervises(ctx context.Context, source database.Source, workspace uuid.UUID) (bool, error) {
	err := access.Require(ctx, source, access.Request{Workspace: workspace, Permission: access.InstanceControl})

	var refused *fault.Error

	if errors.As(err, &refused) {
		return false, nil
	}

	return err == nil, err
}

// readOperations returns operations that the caller may see, by a condition whose parameters start at $4.
func readOperations(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	condition string,
	arguments ...any,
) ([]generated.BulkOperation, error) {
	statement := "SELECT " + operationColumns + ` FROM bulk_operations b
		WHERE b.workspace_id = $1 AND ($2 OR b.author_id = $3) AND ` + condition

	everything, err := supervises(ctx, source, workspace)

	if err != nil {
		return nil, err
	}

	rows, err := source.Query(
		ctx, statement, append([]any{workspace, everything, access.Subject(ctx)}, arguments...)...,
	)

	if err != nil {
		return nil, fmt.Errorf("read bulk operations: %w", err)
	}

	operations, err := pgx.CollectRows(rows, scanOperation)

	if err != nil {
		return nil, fmt.Errorf("read bulk operations: %w", err)
	}

	return operations, nil
}

// lockOperation reads an operation that the caller may control, and waits for the step that is being worked on.
func lockOperation(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.BulkOperation, error) {
	found, err := readOperations(ctx, tx, workspace, "b.id = $4 FOR UPDATE", id)

	if err != nil {
		return generated.BulkOperation{}, err
	}

	if len(found) == 0 {
		return generated.BulkOperation{}, fault.Missing("bulk operation")
	}

	return found[0], nil
}

// countResults adds how many instances of each operation have which result.
func countResults(ctx context.Context, source database.Source, operations []generated.BulkOperation) error {
	const statement = "SELECT bulk_id, state, count(*) FROM bulk_results WHERE bulk_id = ANY ($1) GROUP BY bulk_id, state"

	identifiers := make([]uuid.UUID, len(operations))
	counts := make(map[uuid.UUID]*generated.BulkCounts, len(operations))

	for index := range operations {
		identifiers[index] = operations[index].ID
		counts[identifiers[index]] = &operations[index].Counts
	}

	rows, err := source.Query(ctx, statement, identifiers)

	if err != nil {
		return fmt.Errorf("count results: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var id uuid.UUID
		var state generated.BulkResultState
		var count int

		if err := rows.Scan(&id, &state, &count); err != nil {
			return fmt.Errorf("count results: %w", err)
		}

		tally := counts[id]
		tally.Total += count

		switch state {
		case generated.ResultPending:
			tally.Pending = count
		case generated.ResultRunning:
			tally.Running = count
		case generated.ResultSucceeded:
			tally.Succeeded = count
		case generated.ResultFailed:
			tally.Failed = count
		case generated.ResultRefused:
			tally.Refused = count
		case generated.ResultSkipped:
			tally.Skipped = count
		case generated.ResultCancelled:
			tally.Cancelled = count
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("count results: %w", err)
	}

	return nil
}

func (handler *Handler) respondOperation(
	w http.ResponseWriter,
	r *http.Request,
	status int,
	workspace uuid.UUID,
	id uuid.UUID,
) {
	ctx := r.Context()
	found, err := readOperations(ctx, handler.pool, workspace, "b.id = $4", id)

	if err == nil && len(found) == 0 {
		err = fault.Missing("bulk operation")
	}

	if err == nil {
		err = countResults(ctx, handler.pool, found)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, status, found[0])
}

func (handler *Handler) GetBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.BulkPath,
) {
	handler.respondOperation(w, r, http.StatusOK, workspace, id)
}

func (handler *Handler) ListBulkOperations(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.ListBulkOperationsParams,
) {
	ctx := r.Context()

	if err := access.Reachable(ctx, handler.pool, workspace, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)

	found, err := readOperations(
		ctx, handler.pool, workspace, "($4::uuid IS NULL OR b.id < $4) ORDER BY b.id DESC LIMIT $5", before, limit+1,
	)

	var page generated.BulkOperationPage

	if err == nil {
		page.Items, page.NextCursor, err = httpapi.Paginate(found, limit, func(item generated.BulkOperation) uuid.UUID {
			return item.ID
		})
	}

	if err == nil {
		err = countResults(ctx, handler.pool, page.Items)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func (handler *Handler) ListBulkResults(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.BulkPath,
	params generated.ListBulkResultsParams,
) {
	ctx := r.Context()
	statement := `
		SELECT i.id, i.name, i.application_id, i.environment_id, t.reasons, t.state, t.operation_id, t.code, t.message
		FROM bulk_results t JOIN instances i ON i.id = t.instance_id
		WHERE i.workspace_id = $1 AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 2) + `
			AND t.bulk_id = $4 AND ($5::text IS NULL OR t.state = $5) AND strpos(lower(i.name), lower($6)) > 0
			AND ($7::text IS NULL OR (i.name, i.id) > ($7, $8::uuid))
		ORDER BY i.name, i.id LIMIT $9`

	found, err := readOperations(ctx, handler.pool, workspace, "b.id = $4", id)

	if err == nil && len(found) == 0 {
		err = fault.Missing("bulk operation")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[position](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	search := ""

	if params.Search != nil {
		search = *params.Search
	}

	var name *string
	var last *uuid.UUID

	if after != nil {
		name = &after.Name
		last = &after.ID
	}

	rows, err := handler.pool.Query(
		ctx, statement, workspace, access.Subject(ctx), access.Allowed(ctx, access.InstanceRead), id, params.State, search,
		name, last, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list results: %w", err))

		return
	}

	results, err := pgx.CollectRows(rows, scanResult)

	if err != nil {
		httpapi.Fail(w, r, fmt.Errorf("list results: %w", err))

		return
	}

	items, next, err := httpapi.Paginate(results, limit, func(item generated.BulkResult) position {
		return position{Name: item.Name, ID: item.InstanceID}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.BulkResultPage{Items: items, NextCursor: next})
}

func scanResult(row pgx.CollectableRow) (item generated.BulkResult, err error) {
	var code, message *string

	err = row.Scan(
		&item.InstanceID, &item.Name, &item.ApplicationID, &item.EnvironmentID, &item.Reasons, &item.State,
		&item.OperationID, &code, &message,
	)

	if code != nil {
		item.Error = &generated.InstanceRefusal{Code: *code, Message: *message}
	}

	return item, err
}

func (handler *Handler) PauseBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.BulkPath,
) {
	const statement = "UPDATE bulk_operations SET state = 'paused' WHERE id = $1"

	handler.control(w, r, workspace, id, generated.BulkRunning, "bulk_operation.paused", statement)
}

func (handler *Handler) ResumeBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.BulkPath,
) {
	const statement = `
		UPDATE bulk_operations SET state = 'running', code = NULL,
			forgiven = (SELECT count(*) FROM bulk_results WHERE bulk_id = $1 AND state = 'failed')
		WHERE id = $1`

	handler.control(w, r, workspace, id, generated.BulkPaused, "bulk_operation.resumed", statement)
}

func (handler *Handler) CancelBulkOperation(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.BulkPath,
) {
	const statement = `
		WITH ended AS (
			UPDATE bulk_results SET state = 'cancelled' WHERE bulk_id = $1 AND state = 'pending'
		)
		UPDATE bulk_operations SET state = 'cancelled', code = NULL, finished_at = CASE
			WHEN NOT EXISTS (SELECT 1 FROM bulk_results WHERE bulk_id = $1 AND state = 'running') THEN now()
		END
		WHERE id = $1`

	handler.control(w, r, workspace, id, "", "bulk_operation.cancelled", statement)
}

// control changes an unfinished operation. Expected is the state that it must have, or empty for any. Asking for what
// is already so changes nothing.
func (handler *Handler) control(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	expected generated.BulkState,
	action string,
	statement string,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		current, err := lockOperation(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if current.FinishedAt != nil || current.State == generated.BulkCancelled {
			return fault.Conflict("bulk_ended", "The bulk operation has ended.")
		}

		if expected != "" && current.State != expected {
			return nil
		}

		if _, err := tx.Exec(ctx, statement, id); err != nil {
			return fmt.Errorf("control bulk operation: %w", err)
		}

		return record(ctx, tx, workspace, id, action, map[string]any{"action": current.Action})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.signal()
	handler.respondOperation(w, r, http.StatusOK, workspace, id)
}
