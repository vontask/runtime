package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/idempotency"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	importColumns = `
		m.id, m.workspace_id, m.instance_id, m.agent_id, m.path, m.volume, m.exclude, m.owner, m.replace, m.state,
		m.operation_id, m.passes, m.entries, m.bytes, m.copied, m.unsettled, m.list_digest, m.code, m.message,
		m.author_kind, m.author_id, m.author_name, m.created_at, m.updated_at, m.finished_at, m.placement`

	excludeLimit = 100

	importingMessage = "Data is being imported into the instance. Finish or cancel the import first."
)

// intakeRecord carries the generated record and the placement whose machine holds the copy.
type intakeRecord struct {
	generated.DataImport

	placement int64
}

func scanImport(row pgx.CollectableRow) (intakeRecord, error) {
	var found intakeRecord
	author := &found.Author

	err := row.Scan(
		&found.ID, &found.WorkspaceID, &found.InstanceID, &found.AgentID, &found.Path, &found.Volume, &found.Exclude,
		&found.Owner, &found.Replace, &found.State, &found.OperationID, &found.Passes, &found.Entries, &found.Bytes,
		&found.Copied, &found.Unsettled, &found.ListDigest, &found.Code, &found.Message, &author.Kind, &author.ID,
		&author.Name, &found.CreatedAt, &found.UpdatedAt, &found.FinishedAt, &found.placement,
	)

	return found, err
}

// readImport reads one import. With lock, the caller holds the target of its instance already.
func readImport(ctx context.Context, source database.Source, workspace, id uuid.UUID, lock bool) (intakeRecord, error) {
	statement := "SELECT " + importColumns + " FROM data_imports m WHERE m.workspace_id = $1 AND m.id = $2"

	if lock {
		statement += " FOR UPDATE OF m"
	}

	return collectOne(ctx, source, scanImport, "import", statement, workspace, id)
}

// openImport reports whether an import into the instance is unfinished on the machine that has the instance now.
func openImport(ctx context.Context, source database.Source, instance uuid.UUID) (bool, error) {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM data_imports m JOIN instances i ON i.id = m.instance_id
			WHERE m.instance_id = $1 AND m.finished_at IS NULL AND m.placement = i.placement)`

	var open bool

	if err := source.QueryRow(ctx, statement, instance).Scan(&open); err != nil {
		return false, fmt.Errorf("read open import: %w", err)
	}

	return open, nil
}

func checkImport(ctx context.Context, source database.Source, instance uuid.UUID) error {
	open, err := openImport(ctx, source, instance)

	if err != nil {
		return err
	}

	if open {
		return fault.Conflict("instance_importing", importingMessage)
	}

	return nil
}

// blockedData reports whether the instance's data is not ready for a release, because it moves or is being imported.
func blockedData(ctx context.Context, source database.Source, instance uuid.UUID) (bool, error) {
	moving, err := movingMigration(ctx, source, instance)

	if err != nil || moving {
		return moving, err
	}

	return openImport(ctx, source, instance)
}

func (handler *Handler) ListDataImports(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListDataImportsParams,
) {
	ctx := r.Context()
	statement := "SELECT " + importColumns + `
		FROM data_imports m JOIN instances i ON i.id = m.instance_id
		WHERE m.workspace_id = $1 AND ($2::uuid IS NULL OR m.id < $2)
			AND ($3::uuid IS NULL OR m.instance_id = $3) AND ($4::text IS NULL OR m.state = $4)
			AND ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 5) + `
		ORDER BY m.id DESC LIMIT $7`

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	before, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	items, err := collectRows(
		ctx, handler.pool, scanImport, "list imports", statement, workspaceID, before, params.InstanceID, params.State,
		principal, roles, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	listed := make([]generated.DataImport, len(items))

	for index, item := range items {
		listed[index] = item.DataImport
	}

	paged, next, err := httpapi.Paginate(listed, limit, func(item generated.DataImport) uuid.UUID { return item.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.DataImportPage{Items: paged, NextCursor: next})
}

func (handler *Handler) GetDataImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.DataImportPath,
) {
	ctx := r.Context()
	found, err := readImport(ctx, handler.pool, workspaceID, importID, false)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	owner, err := findSubject(ctx, handler.pool, workspaceID, found.InstanceID)

	if err == nil {
		err = requireResource(ctx, handler.pool, access.Request{
			Workspace: workspaceID, Permission: access.InstanceRead, Scope: owner.application,
			Environment: &owner.environment, Instance: found.InstanceID,
		}, "import")
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, found.DataImport)
}

func (handler *Handler) CreateDataImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.CreateDataImportParams,
) {
	ctx := r.Context()

	var body generated.DataImportCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var created intakeRecord

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		created, err = handler.openIntake(ctx, tx, workspaceID, body, params.IdempotencyKey)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, created.DataImport)
}

// checkIntake refuses a request that no agent would accept. Only the agent knows its roots and its path syntax.
func checkIntake(body generated.DataImportCreate) error {
	if body.Path == "" || len(body.Path) > 4096 || strings.ContainsRune(body.Path, 0) {
		return fault.Invalid("The path must name a directory on the instance's machine.")
	}

	if body.Volume != nil && !release.ValidVolume(*body.Volume) {
		return fault.Invalid("The volume's name is invalid.")
	}

	if body.Owner != nil && (*body.Owner == "" || !release.ValidUser(*body.Owner)) {
		return fault.Invalid("The owner must be a numeric user or user:group, such as 1000:1000.")
	}

	if body.Exclude == nil {
		return nil
	}

	if len(*body.Exclude) > excludeLimit {
		return fault.Invalid(fmt.Sprintf("An import takes at most %d exclusion patterns.", excludeLimit))
	}

	for _, pattern := range *body.Exclude {
		if !protocol.ValidPattern(pattern) {
			return fault.Invalid(fmt.Sprintf("The exclusion pattern %q is invalid.", pattern))
		}
	}

	return nil
}

// openIntake records an import and queues its first pass.
func (handler *Handler) openIntake(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.DataImportCreate,
	key *string,
) (intakeRecord, error) {
	const insert = `
		INSERT INTO data_imports (id, workspace_id, instance_id, agent_id, placement, path, volume, exclude, owner,
			replace, state, author_kind, author_id, author_name, created_at, updated_at)
		SELECT $1, $2, id, agent_id, placement, $4, $5, $6, $7, $8, 'copying', $9, $10, $11, $12, $12
		FROM instances WHERE id = $3`

	if _, err := authoriseData(ctx, tx, workspace, body.InstanceID); err != nil {
		return intakeRecord{}, err
	}

	// The directory belongs to the machine and not to the instance, so control of the instance alone is not enough.
	machine := access.Request{Workspace: workspace, Permission: access.AgentManage}

	if err := access.Require(ctx, tx, machine); err != nil {
		return intakeRecord{}, err
	}

	// What the request contains is judged only for somebody who may import into the instance.
	if err := checkIntake(body); err != nil {
		return intakeRecord{}, err
	}

	id, err := uuid.NewV7()

	if err != nil {
		return intakeRecord{}, fmt.Errorf("create import ID: %w", err)
	}

	id, fresh, err := idempotency.Reserve(ctx, tx, idempotency.Claim{
		Workspace: workspace, Action: "instance.import_requested", Key: key, Body: body, Resource: id,
	})

	if err != nil {
		return intakeRecord{}, err
	}

	if !fresh {
		return readImport(ctx, tx, workspace, id, false)
	}

	found, now, err := handler.lockReceiver(ctx, tx, workspace, body.InstanceID)

	if err != nil {
		return intakeRecord{}, err
	}

	if err := CheckMoving(ctx, tx, body.InstanceID); err != nil {
		return intakeRecord{}, err
	}

	if err := handler.checkIdle(ctx, tx, workspace, body, found, now); err != nil {
		return intakeRecord{}, err
	}

	exclude := []string{}

	if body.Exclude != nil {
		exclude = *body.Exclude
	}

	replace := body.Replace != nil && *body.Replace
	author := access.Current(ctx)

	_, err = tx.Exec(
		ctx, insert, id, workspace, body.InstanceID, body.Path, body.Volume, exclude, body.Owner, replace, author.Kind,
		author.Identifier(), author.Name, now,
	)

	if isUniqueViolation(err) {
		return intakeRecord{}, fault.Conflict(
			"import_active", "An import into an earlier placement of the instance is unfinished. Cancel it first.",
		)
	}

	if err != nil {
		return intakeRecord{}, fmt.Errorf("create import: %w", err)
	}

	stored, err := readImport(ctx, tx, workspace, id, false)

	if err != nil {
		return intakeRecord{}, err
	}

	operation, err := queueImport(ctx, tx, stored, protocol.PassCopy, author, now)

	if err != nil {
		return intakeRecord{}, err
	}

	err = recordImport(ctx, tx, "instance.import_requested", stored, found, operation, map[string]any{
		"path": body.Path, "volume": stored.Volume, "exclude": exclude, "owner": stored.Owner, "replace": replace,
	})

	if err != nil {
		return intakeRecord{}, err
	}

	return readImport(ctx, tx, workspace, id, false)
}

// lockReceiver takes the lock of the instance's target and returns an instance that an agent can change.
func (handler *Handler) lockReceiver(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
) (subject, time.Time, error) {
	found, err := findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return subject{}, time.Time{}, err
	}

	if _, err := lockTarget(ctx, tx, found.target, false); err != nil {
		return subject{}, time.Time{}, err
	}

	// The instance may have changed before the lock was taken.
	if found, err = findSubject(ctx, tx, workspace, instance); err != nil {
		return subject{}, time.Time{}, err
	}

	now, err := handler.clock(ctx, tx)

	return found, now, err
}

// checkIdle refuses an instance that may already have data of its own in use. Whether the application has ever started
// decides that, unless a hold shows that somebody keeps it stopped on purpose.
func (handler *Handler) checkIdle(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	body generated.DataImportCreate,
	found subject,
	now time.Time,
) error {
	const begun = `
		SELECT EXISTS (SELECT 1 FROM operations
			WHERE instance_id = $1 AND running AND kind <> 'import' AND started_at IS NOT NULL)`

	const restoring = `
		SELECT EXISTS (SELECT 1 FROM backup_restores WHERE workspace_id = $1 AND instance_id = $2
			AND state IN ('staging', 'manifest', 'queued', 'restoring', 'accepting', 'undoing'))`

	const migrating = `
		SELECT EXISTS (SELECT 1 FROM instance_migrations WHERE $1 IN (instance_id, target_instance_id)
			AND switched_at IS NULL AND finished_at IS NULL)`

	if err := checkPass(ctx, tx, body.InstanceID, found); err != nil {
		return err
	}

	if body.Volume != nil {
		if err := handler.checkDeclared(ctx, tx, workspace, found, *body.Volume); err != nil {
			return err
		}
	}

	var started, busy, moving bool

	if err := tx.QueryRow(ctx, restoring, workspace, body.InstanceID).Scan(&busy); err != nil {
		return fmt.Errorf("read unfinished restores: %w", err)
	}

	if busy {
		return fault.Conflict("instance_busy", "A backup is being restored to the instance. Let it finish first.")
	}

	if err := tx.QueryRow(ctx, migrating, body.InstanceID).Scan(&moving); err != nil {
		return fmt.Errorf("read unfinished migrations: %w", err)
	}

	if moving {
		return fault.Conflict("migration_active", "The instance is being relocated or cloned. Let that finish first.")
	}

	if err := tx.QueryRow(ctx, begun, body.InstanceID).Scan(&started); err != nil {
		return fmt.Errorf("read earlier starts: %w", err)
	}

	if !started {
		return nil
	}

	held, err := heldAt(ctx, tx, workspace, body.InstanceID, now)

	if err != nil {
		return err
	}

	if !held {
		return fault.Conflict(
			"instance_started", "The instance has run before. Place it on administrative hold to import data into it.",
		)
	}

	return nil
}

// checkPass refuses a pass that the agent could not carry out now.
func checkPass(ctx context.Context, tx pgx.Tx, instance uuid.UUID, found subject) error {
	const active = `
		SELECT EXISTS (SELECT 1 FROM instance_observations o JOIN instances i ON i.id = o.instance_id
			WHERE o.instance_id = $1 AND o.agent_id = i.agent_id AND o.state IN ('running', 'starting'))`

	if err := checkCommand(found); err != nil {
		return err
	}

	if !(provider{Capabilities: found.capabilities}).offers(protocol.CapabilityVolumes) ||
		(provider{Capabilities: found.capabilities}).offers(protocol.CapabilityDirectory) {
		return fault.Unprocessable("provider_unsupported", "Only instances in native Docker can receive an import.")
	}

	if !slices.Contains(found.abilities, string(protocol.CapabilityImport)) {
		return fault.Unprocessable(
			"import_disabled",
			"The configuration of the instance's agent lists no directories to import from, or the agent is too old.",
		)
	}

	busy, err := hasOpenWork(ctx, tx, instance)

	if err != nil {
		return err
	}

	if busy {
		return fault.Conflict("instance_busy", "The instance has an unfinished operation. Let it finish first.")
	}

	running := found.running

	if !running {
		if err := tx.QueryRow(ctx, active, instance).Scan(&running); err != nil {
			return fmt.Errorf("read running state: %w", err)
		}
	}

	if running {
		return fault.Conflict("instance_running", "Stop the instance first. Its data may have only one writer.")
	}

	return nil
}

func (handler *Handler) CopyDataImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.DataImportPath,
) {
	handler.continueImport(w, r, workspaceID, importID, protocol.PassCopy, true)
}

func (handler *Handler) FinishDataImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.DataImportPath,
) {
	var body generated.DataImportFinish

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.continueImport(w, r, workspaceID, importID, protocol.PassFinal, body.SourceStopped)
}

// continueImport queues another pass. Asking for the pass that is already under way changes nothing. An unconfirmed pass
// is refused, but only once the caller is known to have access to the import.
func (handler *Handler) continueImport(
	w http.ResponseWriter,
	r *http.Request,
	workspace uuid.UUID,
	id uuid.UUID,
	pass protocol.Pass,
	confirmed bool,
) {
	ctx := r.Context()
	state, action := generated.DataImportStateCopying, "instance.import_continued"
	details := map[string]any{}

	if pass == protocol.PassFinal {
		state, action = generated.DataImportStateFinishing, "instance.import_finish_requested"
		details["sourceStopped"] = true
	}

	var result intakeRecord

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, owner, now, err := handler.holdImport(ctx, tx, workspace, id)

		if err != nil {
			return err
		}

		if !confirmed {
			return fault.Unprocessable(
				"source_unconfirmed",
				"Confirm that nothing uses the source any more. Runtime cannot check that by itself.",
			)
		}

		result = found

		if found.State == state {
			return nil
		}

		if found.State != generated.DataImportStateWaiting {
			return fault.Conflict(
				"import_state", fmt.Sprintf("The import is %s, so it takes no such pass.", found.State),
			)
		}

		current, err := openImport(ctx, tx, found.InstanceID)

		if err != nil {
			return err
		}

		if !current {
			return fault.Conflict(
				"import_stranded", "The instance has left the machine that holds the copy. Cancel the import.",
			)
		}

		if err := checkPass(ctx, tx, found.InstanceID, owner); err != nil {
			return err
		}

		operation, err := queueImport(ctx, tx, found, pass, access.Current(ctx), now)

		if err != nil {
			return err
		}

		if err := recordImport(ctx, tx, action, found, owner, operation, details); err != nil {
			return err
		}

		result, err = readImport(ctx, tx, workspace, id, false)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, result.DataImport)
}

// holdImport authorises a change to an import and locks it, after the target of its instance.
func (handler *Handler) holdImport(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
) (intakeRecord, subject, time.Time, error) {
	found, err := readImport(ctx, tx, workspace, id, false)

	if err != nil {
		return intakeRecord{}, subject{}, time.Time{}, err
	}

	if _, err := authoriseData(ctx, tx, workspace, found.InstanceID); err != nil {
		return intakeRecord{}, subject{}, time.Time{}, err
	}

	owner, now, err := handler.lockReceiver(ctx, tx, workspace, found.InstanceID)

	if err != nil {
		return intakeRecord{}, subject{}, time.Time{}, err
	}

	found, err = readImport(ctx, tx, workspace, id, true)

	return found, owner, now, err
}

func (handler *Handler) CancelDataImport(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	importID generated.DataImportPath,
) {
	ctx := r.Context()

	var result intakeRecord

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		found, owner, now, err := handler.holdImport(ctx, tx, workspaceID, importID)

		if err != nil {
			return err
		}

		result = found

		switch found.State {
		case generated.DataImportStateCancelled:
			return nil
		case generated.DataImportStateCompleted:
			return fault.Conflict("import_state", "The import has finished, so there is nothing to cancel.")
		}

		if err := handler.stopImport(ctx, tx, found, owner, now); err != nil {
			return err
		}

		result, err = readImport(ctx, tx, workspaceID, importID, false)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, result.DataImport)
}

// stopImport ends the current pass and has the copy deleted. The conclusion of an interrupted pass queues the deletion,
// so that it never overtakes the pass.
func (handler *Handler) stopImport(
	ctx context.Context,
	tx pgx.Tx,
	found intakeRecord,
	owner subject,
	now time.Time,
) error {
	const flag = `
		UPDATE data_imports SET state = 'cancelling', code = NULL, message = NULL, updated_at = $2 WHERE id = $1`

	const working = `
		SELECT id FROM operations WHERE id = $1 AND state IN ` + openStates

	current, err := openImport(ctx, tx, found.InstanceID)

	if err != nil {
		return err
	}

	// Nothing can reach the copy any more, and nothing can start on it either.
	if !current || owner.severed || owner.removed {
		if err := closeImport(ctx, tx, found.ID, generated.DataImportStateCancelled, now); err != nil {
			return err
		}

		return recordImport(
			ctx, tx, "instance.import_cancelled", found, owner, uuid.Nil, map[string]any{"reached": false},
		)
	}

	if err := runStatement(ctx, tx, "cancel import", flag, found.ID, now); err != nil {
		return err
	}

	err = recordImport(ctx, tx, "instance.import_cancelled", found, owner, uuid.Nil, map[string]any{"reached": true})

	if err != nil {
		return err
	}

	open, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "find import pass", working, found.OperationID)

	if err != nil {
		return err
	}

	if len(open) == 0 {
		_, err = queueImport(ctx, tx, found, protocol.PassDiscard, access.Current(ctx), now)

		return err
	}

	// A deletion that is already under way must not be interrupted by asking for it again.
	if found.State == generated.DataImportStateCancelling {
		return nil
	}

	return cancelOperations(ctx, tx, open, true, outcome{
		status: protocol.StatusCancelled, code: "cancelled", message: "The import was cancelled.",
	}, now)
}

// queueImport adds the operation for a pass and makes it the import's latest.
func queueImport(
	ctx context.Context,
	tx pgx.Tx,
	found intakeRecord,
	pass protocol.Pass,
	author access.Principal,
	now time.Time,
) (uuid.UUID, error) {
	const insert = `
		INSERT INTO operations (id, workspace_id, instance_id, agent_id, kind, running, author_kind, author_id,
			author_name, created_at, placement, import)
		VALUES ($1, $2, $3, $4, 'import', false, $5, $6, $7, $8, $9, $10)`

	const follow = `
		UPDATE data_imports SET state = $3, operation_id = $2,
			passes = passes + CASE WHEN $3 = 'cancelling' THEN 0 ELSE 1 END, code = NULL, message = NULL, updated_at = $4
		WHERE id = $1`

	states := map[protocol.Pass]generated.DataImportState{
		protocol.PassCopy: generated.DataImportStateCopying, protocol.PassFinal: generated.DataImportStateFinishing,
		protocol.PassDiscard: generated.DataImportStateCancelling,
	}

	request := protocol.Import{
		ID: found.ID.String(), Pass: pass, Path: found.Path, Exclude: found.Exclude, Replace: found.Replace,
	}

	if found.Volume != nil {
		request.Volume = *found.Volume
	}

	if found.Owner != nil {
		request.Owner = *found.Owner
	}

	content, err := json.Marshal(request)

	if err != nil {
		return uuid.Nil, fmt.Errorf("encode import: %w", err)
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create operation ID: %w", err)
	}

	err = runStatement(
		ctx, tx, "queue import", insert, id, found.WorkspaceID, found.InstanceID, found.AgentID, author.Kind,
		author.Identifier(), author.Name, now, found.placement, string(content),
	)

	if err != nil {
		return uuid.Nil, err
	}

	if err := runStatement(ctx, tx, "follow import", follow, found.ID, id, string(states[pass]), now); err != nil {
		return uuid.Nil, err
	}

	return id, notifyWaiter(ctx, tx, found.AgentID)
}

func recordImport(
	ctx context.Context,
	tx pgx.Tx,
	action string,
	found intakeRecord,
	owner subject,
	operation uuid.UUID,
	details map[string]any,
) error {
	details["importId"], details["agentId"] = found.ID, found.AgentID

	return audit.Write(ctx, tx, audit.Record{
		Workspace: found.WorkspaceID, Action: action, Kind: "instance", Resource: found.InstanceID,
		Scope: owner.application, Environment: &owner.environment, Operation: operation, Details: details,
	})
}

// storeImported keeps what a pass reports before the operation ends. Another kind of operation has nothing to keep.
func storeImported(
	ctx context.Context,
	tx pgx.Tx,
	operation uuid.UUID,
	imported *protocol.Imported,
	now time.Time,
) error {
	const statement = `
		UPDATE data_imports SET entries = $2, bytes = $3, copied = $4, unsettled = $5, list_digest = $6, updated_at = $7
		WHERE operation_id = $1 AND finished_at IS NULL`

	if imported == nil {
		return nil
	}

	var digest *string

	if imported.ListDigest != "" {
		if !digestPattern.MatchString(imported.ListDigest) {
			return fault.Invalid("The result has an invalid digest.")
		}

		digest = &imported.ListDigest
	}

	return runStatement(
		ctx, tx, "store import result", statement, operation, max(imported.Entries, 0), max(imported.Bytes, 0),
		max(imported.Copied, 0), max(imported.Unsettled, 0), digest, now,
	)
}

// settleImport decides what the end of a pass means for its import.
func settleImport(
	ctx context.Context,
	tx pgx.Tx,
	operation uuid.UUID,
	ended outcome,
	about ending,
	now time.Time,
) error {
	const find = `
		SELECT ` + importColumns + ` FROM data_imports m
		WHERE m.operation_id = $1 AND m.finished_at IS NULL FOR UPDATE OF m`

	const wait = `
		UPDATE data_imports SET state = $2, code = $3, message = $4, updated_at = $5,
			list_digest = NULL
		WHERE id = $1`

	const read = "SELECT import ->> 'pass' FROM operations WHERE id = $1"

	matches, err := collectRows(ctx, tx, scanImport, "find import", find, operation)

	if err != nil || len(matches) == 0 {
		return err
	}

	var pass protocol.Pass

	if err := tx.QueryRow(ctx, read, operation).Scan(&pass); err != nil {
		return fmt.Errorf("read import pass: %w", err)
	}

	found := matches[0]
	succeeded := ended.status == protocol.StatusSucceeded

	// The copy may have taken its place before the cancellation reached the agent.
	if (pass == protocol.PassFinal && succeeded) || (pass == protocol.PassDiscard && ended.code == "import_completed") {
		if err := closeImport(ctx, tx, found.ID, generated.DataImportStateCompleted, now); err != nil {
			return err
		}

		return recordImport(
			ctx, tx, "instance.import_completed", found,
			subject{application: about.application, environment: about.environment}, operation,
			map[string]any{"listDigest": found.ListDigest, "entries": found.Entries, "bytes": found.Bytes},
		)
	}

	if pass == protocol.PassDiscard && succeeded {
		return closeImport(ctx, tx, found.ID, generated.DataImportStateCancelled, now)
	}

	cancelling := found.State == generated.DataImportStateCancelling

	if cancelling && pass != protocol.PassDiscard && ended.code != "agent_revoked" {
		_, err := queueImport(ctx, tx, found, protocol.PassDiscard, access.System, now)

		return err
	}

	state := generated.DataImportStateWaiting

	if cancelling {
		state = generated.DataImportStateCancelling
	}

	return runStatement(
		ctx, tx, "settle import", wait, found.ID, string(state), optionalText(ended.code), optionalText(ended.message),
		now,
	)
}

func closeImport(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	state generated.DataImportState,
	now time.Time,
) error {
	const statement = `
		UPDATE data_imports SET state = $2, code = NULL, message = NULL, updated_at = $3, finished_at = $3
		WHERE id = $1`

	return runStatement(ctx, tx, "close import", statement, id, string(state), now)
}

// abandonImports closes the imports of a removed instance, whose agent has deleted the copies with everything else.
func abandonImports(ctx context.Context, tx pgx.Tx, instance uuid.UUID, now time.Time) error {
	const statement = `
		UPDATE data_imports SET state = 'cancelled', code = 'instance_removed', message = 'The instance was removed.',
			updated_at = $2, finished_at = $2
		WHERE instance_id = $1 AND finished_at IS NULL`

	return runStatement(ctx, tx, "abandon imports", statement, instance, now)
}
