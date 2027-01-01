package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	// crashLimit is how many crashes are kept for each instance.
	crashLimit = 50

	identifierLimit = 64
)

// collision is the stored form of a reported crash. Its names match the columns of instance_crashes.
type collision struct {
	Instance uuid.UUID `json:"instance_id"`

	ID string `json:"id"`

	Release *uuid.UUID `json:"release_id"`

	Started *time.Time `json:"started_at"`

	At time.Time `json:"at"`

	Code int `json:"exit_code"`

	Exhausted bool `json:"memory_exhausted"`

	Restarted bool `json:"restarted"`

	Output string `json:"output"`
}

// remnant is the stored form of what an agent reported about a removed instance.
type remnant struct {
	Instance uuid.UUID `json:"instance_id"`

	Volumes []protocol.Storage `json:"volumes"`

	Files bool `json:"files"`
}

// storeCrashes ignores a crash that cannot be believed. Refusing the report would make the agent send it forever.
func storeCrashes(ctx context.Context, tx pgx.Tx, caller agentIdentity, reported []protocol.Crash) error {
	const store = `
		INSERT INTO instance_crashes (instance_id, id, release_id, started_at, at, exit_code, memory_exhausted,
			restarted, output)
		SELECT item.instance_id, item.id, item.release_id, item.started_at, item.at, item.exit_code,
			item.memory_exhausted, item.restarted, item.output
		FROM jsonb_to_recordset($2::jsonb) AS item (instance_id uuid, id text, release_id uuid, started_at timestamptz,
			at timestamptz, exit_code integer, memory_exhausted boolean, restarted boolean, output text)
		JOIN instances i ON i.id = item.instance_id AND i.agent_id = $1 AND i.removed_at IS NULL
		ON CONFLICT DO NOTHING`

	const trim = `
		DELETE FROM instance_crashes c WHERE c.instance_id = ANY ($1) AND (c.instance_id, c.id) NOT IN (
			SELECT kept.instance_id, kept.id FROM unnest($1::uuid[]) AS item (id)
			CROSS JOIN LATERAL (SELECT k.instance_id, k.id FROM instance_crashes k WHERE k.instance_id = item.id
				ORDER BY k.at DESC, k.id LIMIT $2) kept)`

	var accepted []collision
	var instances []uuid.UUID

	for _, crash := range reported[:min(len(reported), protocol.CrashLimit)] {
		id, err := uuid.Parse(crash.InstanceID)

		if err != nil || crash.ID == "" || len(crash.ID) > identifierLimit || crash.At.IsZero() ||
			crash.ExitCode < math.MinInt32 || crash.ExitCode > math.MaxInt32 {
			continue
		}

		seen := collision{
			Instance: id, ID: cleanText(crash.ID, identifierLimit), Started: crash.StartedAt, At: crash.At,
			Code: crash.ExitCode, Exhausted: crash.MemoryExhausted, Restarted: crash.Restarted,
			Output: cleanText(crash.Output, protocol.OutputLimit),
		}

		if confirmed, err := uuid.Parse(crash.ReleaseID); err == nil {
			seen.Release = &confirmed
		}

		accepted = append(accepted, seen)
		instances = append(instances, id)
	}

	if len(accepted) == 0 {
		return nil
	}

	content, err := json.Marshal(accepted)

	if err != nil {
		return fmt.Errorf("encode crashes: %w", err)
	}

	if err := runStatement(ctx, tx, "store crashes", store, caller.id, string(content)); err != nil {
		return err
	}

	return runStatement(ctx, tx, "trim crashes", trim, instances, crashLimit)
}

// storeRemains replaces what the agent keeps of removed instances. Only the agent that held one last can say that.
func storeRemains(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Retained,
	now time.Time,
) error {
	const forget = "DELETE FROM retained_data WHERE agent_id = $1 AND instance_id <> ALL ($2)"

	const store = `
		INSERT INTO retained_data (instance_id, workspace_id, agent_id, volumes, files, reported_at)
		SELECT DISTINCT ON (i.id) i.id, i.workspace_id, i.agent_id, item.volumes, item.files, $3
		FROM jsonb_to_recordset($2::jsonb) AS item (instance_id uuid, volumes jsonb, files boolean)
		JOIN instances i ON i.id = item.instance_id AND i.agent_id = $1 AND i.removed_at IS NOT NULL
		ORDER BY i.id
		ON CONFLICT (instance_id) DO UPDATE SET agent_id = excluded.agent_id, volumes = excluded.volumes,
			files = excluded.files, reported_at = excluded.reported_at`

	kept := make([]remnant, 0, len(reported))
	instances := make([]uuid.UUID, 0, len(reported))

	for _, left := range reported {
		id, err := uuid.Parse(left.InstanceID)

		if err != nil {
			continue
		}

		volumes := []protocol.Storage{}

		for _, volume := range left.Volumes {
			if release.ValidVolume(volume.Name) && (volume.Bytes == nil || *volume.Bytes >= 0) {
				volumes = append(volumes, volume)
			}
		}

		kept = append(kept, remnant{Instance: id, Volumes: volumes, Files: left.Files})
		instances = append(instances, id)
	}

	if err := runStatement(ctx, tx, "forget retained data", forget, caller.id, instances); err != nil {
		return err
	}

	if len(kept) == 0 {
		return nil
	}

	content, err := json.Marshal(kept)

	if err != nil {
		return fmt.Errorf("encode retained data: %w", err)
	}

	return runStatement(ctx, tx, "store retained data", store, caller.id, string(content), now)
}

func (handler *Handler) ListCrashes(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID generated.InstancePath,
) {
	const statement = `
		SELECT id, release_id, started_at, at, exit_code, memory_exhausted, restarted,
			CASE WHEN $2 THEN nullif(output, '') END
		FROM instance_crashes WHERE instance_id = $1 ORDER BY at DESC, id`

	ctx := r.Context()

	about, err := findSubject(ctx, handler.pool, workspaceID, instanceID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request := access.Request{
		Workspace:   workspaceID,
		Permission:  access.InstanceRead,
		Scope:       about.application,
		Environment: &about.environment,
		Instance:    instanceID,
	}

	if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	held, err := access.Held(ctx, handler.pool, request)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// What an application wrote is console output, whoever kept it.
	readable := slices.Contains(held, access.ConsoleRead)

	scan := func(row pgx.CollectableRow) (crash generated.Crash, err error) {
		err = row.Scan(
			&crash.ID, &crash.ReleaseID, &crash.StartedAt, &crash.At, &crash.ExitCode, &crash.MemoryExhausted,
			&crash.Restarted, &crash.Output,
		)

		return crash, err
	}

	items, err := collectRows(ctx, handler.pool, scan, "list crashes", statement, instanceID, readable)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.CrashList{Items: items})
}

// remainder is where a page of retained data ends.
type remainder struct {
	Removed time.Time `json:"r"`

	Instance uuid.UUID `json:"i"`
}

func (handler *Handler) ListRetainedData(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListRetainedDataParams,
) {
	ctx := r.Context()
	statement := `
		SELECT d.instance_id, i.name, i.application_id, i.environment_id, d.agent_id, i.removed_at, d.reported_at,
			d.volumes, d.files
		FROM retained_data d JOIN instances i ON i.id = d.instance_id
		WHERE d.workspace_id = $1 AND ($2::uuid IS NULL OR d.agent_id = $2)
			AND ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 3) + `
			AND ($5::timestamptz IS NULL OR (i.removed_at, d.instance_id) > ($5, $6::uuid))
		ORDER BY i.removed_at, d.instance_id
		LIMIT $7`

	after, err := httpapi.Position[remainder](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// Without a position both stay null, which starts at the first page.
	var removed *time.Time
	var instance *uuid.UUID

	if after != nil {
		removed = &after.Removed
		instance = &after.Instance
	}

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	scan := func(row pgx.CollectableRow) (left generated.RetainedData, err error) {
		err = row.Scan(
			&left.InstanceID,
			&left.InstanceName,
			&left.ApplicationID,
			&left.EnvironmentID,
			&left.AgentID,
			&left.RemovedAt,
			&left.ReportedAt,
			&left.Volumes,
			&left.Files,
		)

		return left, err
	}

	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	limit := httpapi.Limit(params.Limit)

	found, err := collectRows(
		ctx, handler.pool, scan, "list retained data", statement,
		workspaceID, params.AgentID, principal, roles, removed, instance, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(found, limit, func(left generated.RetainedData) remainder {
		return remainder{Removed: left.RemovedAt, Instance: left.InstanceID}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	page := generated.RetainedDataPage{Items: items, NextCursor: next}

	// The data that relocations left behind is not paged and comes with the first page.
	if params.Cursor == nil {
		movedStatement := `
			SELECT ` + movedColumns + `
			FROM moved_data d JOIN instances i ON i.id = d.instance_id
			WHERE d.workspace_id = $1 AND d.erased_at IS NULL AND ($2::uuid IS NULL OR d.agent_id = $2)
				AND ` + access.ScopedClause(ctx, "i.application_id", "i.environment_id", 3) + `
			ORDER BY d.created_at, d.id`

		moved, err := collectRows(
			ctx, handler.pool, scanMoved, "list moved data", movedStatement, workspaceID, params.AgentID, principal, roles,
		)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		page.Moved = &moved
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func (handler *Handler) DeleteRetainedData(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID generated.InstancePath,
	params generated.DeleteRetainedDataParams,
) {
	if params.AgentID != nil || params.Placement != nil {
		handler.deleteMovedData(w, r, workspaceID, instanceID, params)

		return
	}

	ctx := r.Context()

	var operation generated.Operation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		operation, err = handler.queueErasure(ctx, tx, workspaceID, instanceID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusAccepted, operation)
}

// queueErasure asks the agent to delete what the removed instance left. An erasure that is still open is returned
// again, so that repeating the request is safe.
func (handler *Handler) queueErasure(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instance uuid.UUID,
) (generated.Operation, error) {
	const settled = "SELECT removed_at IS NOT NULL FROM instances WHERE id = $1"

	const read = "SELECT volumes FROM retained_data WHERE instance_id = $1"

	const pending = "SELECT id FROM operations WHERE instance_id = $1 AND kind = 'erase' AND state IN " + openStates

	found, err := findSubject(ctx, tx, workspace, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	for _, permission := range []access.Permission{access.InstanceControl, access.FileWrite} {
		request := access.Request{
			Workspace: workspace, Permission: permission, Scope: found.application, Environment: &found.environment,
		}

		if err := requireResource(ctx, tx, request, "instance"); err != nil {
			return generated.Operation{}, err
		}
	}

	if _, err := lockTarget(ctx, tx, found.target, false); err != nil {
		return generated.Operation{}, err
	}

	removed, err := collectOne(ctx, tx, pgx.RowTo[bool], "instance", settled, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	if !removed {
		return generated.Operation{}, fault.Conflict(
			"instance_present", "Remove the instance first. Its data can only be deleted afterwards.",
		)
	}

	open, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "find erasure", pending, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	if len(open) > 0 {
		return readOperation(ctx, tx, workspace, open[0])
	}

	if err := checkTakeovers(ctx, tx, instance); err != nil {
		return generated.Operation{}, err
	}

	volumes, err := collectOne(ctx, tx, pgx.RowTo[[]protocol.Storage], "retained data", read, instance)

	if err != nil {
		return generated.Operation{}, err
	}

	if found.agent == nil || found.severed {
		return generated.Operation{}, fault.Conflict(
			"agent_revoked", "The agent that holds the data was revoked, so nothing can delete it from here.",
		)
	}

	id, err := uuid.NewV7()

	if err != nil {
		return generated.Operation{}, fmt.Errorf("create operation ID: %w", err)
	}

	now, err := handler.clock(ctx, tx)

	if err != nil {
		return generated.Operation{}, err
	}

	author := access.Current(ctx)

	err = runStatement(
		ctx, tx, "queue erasure", insertOperation, id, workspace, instance, *found.agent, nil, nil,
		string(protocol.KindErase), false, author.Kind, author.Identifier(), author.Name, now,
	)

	if err != nil {
		return generated.Operation{}, err
	}

	if err := notifyWaiter(ctx, tx, *found.agent); err != nil {
		return generated.Operation{}, err
	}

	names := make([]string, len(volumes))

	for index, volume := range volumes {
		names[index] = volume.Name
	}

	err = audit.Write(ctx, tx, audit.Record{
		Workspace:   workspace,
		Action:      "instance.data_erased",
		Kind:        "instance",
		Resource:    instance,
		Scope:       found.application,
		Environment: &found.environment,
		Details:     map[string]any{"operationId": id, "agentId": *found.agent, "volumes": names},
	})

	if err != nil {
		return generated.Operation{}, err
	}

	return readOperation(ctx, tx, workspace, id)
}
