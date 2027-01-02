package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	"github.com/vontask/runtime/internal/protocol"
)

const (
	holdMessage = "The instance is on hold. Release the hold before doing this."

	holdColumns = `h.id, h.scope_id, h.instance_id, h.reason, h.expires_at, h.author_kind, h.author_id,
		h.author_name, h.created_at, h.released_at, h.released_by_kind, h.released_by_id, h.released_by_name,
		h.release_reason`

	holdStateColumn = `CASE
		WHEN h.released_at IS NOT NULL AND h.release_reason = 'expired' THEN 'expired'
		WHEN h.released_at IS NOT NULL THEN 'released'
		WHEN h.expires_at IS NOT NULL AND h.expires_at <= $%d THEN 'expired'
		ELSE 'active'
	END`

	// A removed instance belongs to no group, but its data stays under the holds of its application.
	heldStatement = `
		WITH RECURSIVE related(id) AS (
			SELECT application_id FROM instances WHERE id = $2
			UNION
			SELECT m.group_id FROM group_matches m WHERE m.instance_id = $2
			UNION
			SELECT e.parent_id FROM related r JOIN group_edges e ON e.child_id = r.id
		)
		SELECT EXISTS (
			SELECT 1 FROM administrative_holds h
			WHERE h.workspace_id = $1 AND h.released_at IS NULL
				AND (h.expires_at IS NULL OR h.expires_at > $3)
				AND (h.instance_id = $2 OR h.scope_id IN (SELECT id FROM related))
		)`

	// The last parameter is when the instance was stopped for the move.
	heldSinceStatement = `
		WITH RECURSIVE related(id) AS (
			SELECT application_id FROM instances WHERE id = $2
			UNION
			SELECT m.group_id FROM group_matches m WHERE m.instance_id = $2
			UNION
			SELECT e.parent_id FROM related r JOIN group_edges e ON e.child_id = r.id
		)
		SELECT EXISTS (
			SELECT 1 FROM administrative_holds h
			WHERE h.workspace_id = $1
				AND (h.created_at >= (SELECT o.created_at FROM operations o WHERE o.id = $4)
					OR (h.released_at IS NULL AND (h.expires_at IS NULL OR h.expires_at > $3)))
				AND (h.instance_id = $2 OR h.scope_id IN (SELECT id FROM related))
		)`

	targetHeldStatement = `
		WITH RECURSIVE related(id) AS (
			SELECT $2::uuid
			UNION
			SELECT e.parent_id FROM related r JOIN group_edges e ON e.child_id = r.id
		)
		SELECT EXISTS (
			SELECT 1 FROM administrative_holds h
			WHERE h.workspace_id = $1 AND h.released_at IS NULL
				AND (h.expires_at IS NULL OR h.expires_at > $4)
				AND (
					h.scope_id IN (SELECT id FROM related)
					OR (h.instance_id IS NOT NULL AND EXISTS (
						SELECT 1 FROM instances i WHERE i.id = h.instance_id AND i.workspace_id = $1
							AND i.removed_at IS NULL AND i.application_id = $2 AND i.environment_id = $3))
				)
		)`

	scopeTargetsStatement = `
		WITH RECURSIVE contained(id) AS (
			SELECT $2::uuid
			UNION
			SELECT e.child_id FROM contained c JOIN group_edges e ON e.parent_id = c.id
		)
		SELECT DISTINCT t.id FROM targets t
		WHERE t.workspace_id = $1 AND (
			t.application_id IN (SELECT c.id FROM contained c JOIN scopes s ON s.id = c.id WHERE s.kind = 'application')
			OR EXISTS (
				SELECT 1 FROM instances i JOIN group_matches m ON m.instance_id = i.id
				WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
					AND i.workspace_id = $1 AND m.group_id IN (SELECT id FROM contained))
		)
		ORDER BY t.id`

	scopeInstancesStatement = `
		WITH RECURSIVE contained(id) AS (
			SELECT $2::uuid
			UNION
			SELECT e.child_id FROM contained c JOIN group_edges e ON e.parent_id = c.id
		)
		SELECT i.id FROM instances i
		WHERE i.workspace_id = $1 AND i.removed_at IS NULL AND NOT i.desired_removed
			AND EXISTS (
				SELECT 1 FROM group_matches m
				WHERE m.workspace_id = $1 AND m.instance_id = i.id AND m.group_id IN (SELECT id FROM contained))
		ORDER BY i.id`

	instanceHoldsColumn = `coalesce((
		SELECT jsonb_agg(jsonb_build_object(
			'id', h.id, 'scopeId', h.scope_id, 'instanceId', h.instance_id, 'reason', h.reason,
			'state', 'active', 'createdAt', h.created_at, 'expiresAt', h.expires_at,
			'author', jsonb_build_object('kind', h.author_kind, 'id', h.author_id, 'name', h.author_name)
		) ORDER BY h.expires_at NULLS FIRST, h.id)
		FROM administrative_holds h
		WHERE h.workspace_id = i.workspace_id AND h.released_at IS NULL
			AND (h.expires_at IS NULL OR h.expires_at > $%d)
			AND (h.instance_id = i.id OR h.scope_id IN (
				WITH RECURSIVE related(id) AS (
					SELECT m.group_id FROM group_matches m WHERE m.instance_id = i.id
					UNION
					SELECT e.parent_id FROM related r JOIN group_edges e ON e.child_id = r.id
				) SELECT id FROM related))
	), '[]'::jsonb)`
)

// Held reports whether an administrative hold currently applies to an instance.
func Held(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
	at time.Time,
) (bool, error) {
	var held bool

	err := source.QueryRow(ctx, heldStatement, workspace, instance, at).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("read holds: %w", err)
	}

	return held, nil
}

// CheckHeld refuses an action on an instance while an administrative hold applies.
func CheckHeld(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	instance uuid.UUID,
	at time.Time,
) error {
	held, err := Held(ctx, source, workspace, instance, at)
	if err != nil {
		return err
	}

	if held {
		return fault.Conflict("instance_held", holdMessage)
	}

	return nil
}

func heldAt(ctx context.Context, source database.Source, workspace, instance uuid.UUID, at time.Time) (bool, error) {
	return Held(ctx, source, workspace, instance, at)
}

// heldSince reports whether a hold applies now or was placed after the given stop was queued. Such a hold ended the
// wish to run, even when it has been released in the meantime.
func heldSince(
	ctx context.Context,
	source database.Source,
	workspace, instance uuid.UUID,
	stop *uuid.UUID,
	at time.Time,
) (bool, error) {
	var held bool

	if err := source.QueryRow(ctx, heldSinceStatement, workspace, instance, at, stop).Scan(&held); err != nil {
		return false, fmt.Errorf("read holds: %w", err)
	}

	return held, nil
}

func targetHeld(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	at time.Time,
) (bool, error) {
	var held bool

	err := source.QueryRow(ctx, targetHeldStatement, workspace, application, environment, at).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("read target holds: %w", err)
	}

	return held, nil
}

func lockHolds(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	if _, err := tx.Exec(ctx,
		"SELECT pg_advisory_xact_lock(hashtextextended('holds/' || $1::text, 0))", workspace,
	); err != nil {
		return fmt.Errorf("lock holds: %w", err)
	}

	return nil
}

func holdState(rowState string) generated.HoldState {
	return generated.HoldState(rowState)
}

func scanHoldWithState(row pgx.CollectableRow, statePosition int) (generated.Hold, error) {
	var found generated.Hold
	var scopeID, instanceID *uuid.UUID
	var authorID, releasedByID *uuid.UUID
	var authorKind string
	var releasedKind, releasedName *string
	var releasedAt *time.Time
	var state string

	// The state expression is placed after the shared columns in a companion selection.
	err := row.Scan(
		&found.ID, &scopeID, &instanceID, &found.Reason, &found.ExpiresAt, &authorKind, &authorID,
		&found.Author.Name, &found.CreatedAt, &releasedAt, &releasedKind, &releasedByID, &releasedName,
		&found.ReleaseReason, &state,
	)

	if scopeID != nil {
		value := *scopeID
		found.ScopeID = &value
	}

	if instanceID != nil {
		value := *instanceID
		found.InstanceID = &value
	}

	found.Author.Kind = generated.ActorKind(authorKind)
	found.Author.ID = authorID
	found.ReleasedAt = releasedAt

	if releasedKind != nil {
		actor := generated.Actor{Kind: generated.ActorKind(*releasedKind)}
		if releasedByID != nil {
			value := *releasedByID
			actor.ID = &value
		}
		if releasedName != nil {
			actor.Name = *releasedName
		}
		found.ReleasedBy = &actor
	}

	found.State = holdState(state)
	if found.ReleasedAt != nil && found.ReleasedBy == nil {
		found.ReleasedBy = &generated.Actor{Kind: generated.ActorKindSystem, Name: "Runtime"}
	}

	return found, err
}

func readHoldRow(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
	now time.Time,
	lock bool,
) (generated.Hold, error) {
	statement := "SELECT " + holdColumns + ", " + fmt.Sprintf(holdStateColumn, 3) +
		" FROM administrative_holds h WHERE h.workspace_id = $1 AND h.id = $2"

	if lock {
		statement += " FOR UPDATE OF h"
	}

	found, err := collectOne(ctx, source, func(row pgx.CollectableRow) (generated.Hold, error) {
		return scanHoldWithState(row, 3)
	}, "hold", statement, workspace, id, now)

	return found, err
}

func (handler *Handler) ListHolds(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListHoldsParams,
) {
	ctx := r.Context()

	if err := access.Reachable(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)
	stateExpression := fmt.Sprintf(holdStateColumn, 8)

	statement := `WITH described AS (
		SELECT ` + holdColumns + `, ` + stateExpression + ` AS hold_state,
			i.application_id, i.environment_id
		FROM administrative_holds h LEFT JOIN instances i ON i.id = h.instance_id
		WHERE h.workspace_id = $1
	)
	SELECT id, scope_id, instance_id, reason, expires_at, author_kind, author_id, author_name, created_at,
		released_at, released_by_kind, released_by_id, released_by_name, release_reason, hold_state
	FROM described h
	WHERE ($4::uuid IS NULL OR h.id < $4)
		AND ($5::uuid IS NULL OR h.scope_id = $5)
		AND ($6::uuid IS NULL OR h.instance_id = $6)
		AND ($7::boolean IS NULL OR (h.hold_state = 'active') = $7)
		AND (
			(h.scope_id IS NOT NULL AND ` + access.ScopedClause(ctx, "h.scope_id", "NULL::uuid", 2) + `)
			OR (h.instance_id IS NOT NULL AND ` + access.ScopedInstanceClause(ctx, "h.instance_id", "h.application_id", "h.environment_id", 2) + `)
		)
	ORDER BY h.id DESC LIMIT $9`

	var scopeFilter, instanceFilter *uuid.UUID
	if params.ScopeID != nil {
		value := uuid.UUID(*params.ScopeID)
		scopeFilter = &value
	}
	if params.InstanceID != nil {
		value := uuid.UUID(*params.InstanceID)
		instanceFilter = &value
	}

	holds, err := collectRows(
		ctx, handler.pool, func(row pgx.CollectableRow) (generated.Hold, error) {
			return scanHoldWithState(row, 8)
		},
		"list holds", statement,
		workspaceID, principal, roles, after, scopeFilter, instanceFilter, params.Active, now, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(holds, limit, func(hold generated.Hold) uuid.UUID { return hold.ID })
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.HoldPage{Items: items, NextCursor: next})
}

func (handler *Handler) CreateHold(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()

	var body generated.HoldCreate
	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	created, err := handler.createHoldFromRequest(ctx, workspaceID, body)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, created)
}

func (handler *Handler) createHoldFromRequest(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.HoldCreate,
) (generated.Hold, error) {
	if (body.ScopeID == nil) == (body.InstanceID == nil) {
		return generated.Hold{}, fault.Invalid("Name exactly one of scopeId and instanceId.")
	}

	reason := strings.TrimSpace(body.Reason)
	if reason == "" || len(body.Reason) > 500 {
		return generated.Hold{}, fault.Invalid("A hold needs a reason of 1 to 500 characters.")
	}

	var created generated.Hold

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var err error
		created, err = handler.applyHold(ctx, tx, workspace, body.ScopeID, body.InstanceID, reason, body.ExpiresAt)

		return err
	})

	if err != nil {
		return generated.Hold{}, err
	}

	return created, nil
}

func (handler *Handler) applyHold(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scopeID *uuid.UUID,
	instanceID *uuid.UUID,
	reason string,
	expiresAt *time.Time,
) (generated.Hold, error) {
	now, err := handler.clock(ctx, tx)
	if err != nil {
		return generated.Hold{}, err
	}

	if expiresAt != nil && !expiresAt.After(now) {
		return generated.Hold{}, fault.Invalid("The expiry must be in the future.")
	}

	if err := lockHolds(ctx, tx, workspace); err != nil {
		return generated.Hold{}, err
	}

	var targets []uuid.UUID
	var affected []uuid.UUID
	var request access.Request

	if scopeID != nil {
		request = access.Request{
			Workspace: workspace, Permission: access.InstanceControl, Scope: *scopeID,
		}

		if err := requireResource(ctx, tx, request, "scope"); err != nil {
			return generated.Hold{}, err
		}

		targets, err = collectRows(
			ctx, tx, pgx.RowTo[uuid.UUID], "read hold targets", scopeTargetsStatement, workspace, *scopeID,
		)
		if err != nil {
			return generated.Hold{}, err
		}
	} else {
		var application, environment uuid.UUID
		var target uuid.UUID

		err = tx.QueryRow(ctx, `
			SELECT t.id, i.application_id, i.environment_id FROM instances i
			JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
			WHERE i.workspace_id = $1 AND i.id = $2 AND i.removed_at IS NULL`,
			workspace, *instanceID,
		).Scan(&target, &application, &environment)

		if errors.Is(err, pgx.ErrNoRows) {
			return generated.Hold{}, fault.Missing("instance")
		}

		if err != nil {
			return generated.Hold{}, fmt.Errorf("read instance target: %w", err)
		}

		request = access.Request{
			Workspace: workspace, Permission: access.InstanceControl, Scope: application,
			Environment: &environment, Instance: *instanceID,
		}

		if err := requireResource(ctx, tx, request, "instance"); err != nil {
			return generated.Hold{}, err
		}

		targets = []uuid.UUID{target}
	}

	if err := lockTargets(ctx, tx, targets); err != nil {
		return generated.Hold{}, err
	}

	if scopeID != nil {
		affected, err = collectRows(
			ctx, tx, pgx.RowTo[uuid.UUID], "read held instances", scopeInstancesStatement, workspace, *scopeID,
		)
		if err != nil {
			return generated.Hold{}, err
		}
	} else {
		affected = []uuid.UUID{*instanceID}
	}

	if err := expireStaleHolds(ctx, tx, workspace, scopeID, instanceID, now); err != nil {
		return generated.Hold{}, err
	}

	var active bool
	if scopeID != nil {
		err = tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM administrative_holds
				WHERE workspace_id = $1 AND scope_id = $2 AND released_at IS NULL)`,
			workspace, *scopeID,
		).Scan(&active)
	} else {
		err = tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM administrative_holds
				WHERE workspace_id = $1 AND instance_id = $2 AND released_at IS NULL)`,
			workspace, *instanceID,
		).Scan(&active)
	}
	if err != nil {
		return generated.Hold{}, fmt.Errorf("read active hold: %w", err)
	}

	if active {
		return generated.Hold{}, fault.Conflict("hold_active", "A hold is already active for this deployment target.")
	}

	id, err := uuid.NewV7()
	if err != nil {
		return generated.Hold{}, fmt.Errorf("create hold ID: %w", err)
	}

	author := access.Current(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO administrative_holds (id, workspace_id, scope_id, instance_id, reason, expires_at,
			author_kind, author_id, author_name, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		id, workspace, scopeID, instanceID, reason, expiresAt, author.Kind, author.Identifier(), author.Name, now,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return generated.Hold{}, fault.Conflict("hold_active", "A hold is already active for this deployment target.")
		}

		return generated.Hold{}, fmt.Errorf("create hold: %w", err)
	}

	if err := stopHeldInstances(ctx, tx, workspace, affected, now); err != nil {
		return generated.Hold{}, err
	}

	details := map[string]any{"reason": reason, "affected": len(affected)}
	if expiresAt != nil {
		details["expiresAt"] = expiresAt.UTC()
	}
	if scopeID != nil {
		details["scopeId"] = *scopeID
	}
	if instanceID != nil {
		details["instanceId"] = *instanceID
	}

	record := audit.Record{
		Workspace: workspace, Action: "hold.applied", Kind: "hold", Resource: id, Details: details,
	}
	if scopeID != nil {
		record.Scope = *scopeID
	} else {
		var application uuid.UUID
		err = tx.QueryRow(ctx, "SELECT application_id FROM instances WHERE id = $1", *instanceID).Scan(&application)
		if err != nil {
			return generated.Hold{}, fmt.Errorf("read hold instance: %w", err)
		}
		var environment uuid.UUID
		err = tx.QueryRow(ctx, "SELECT environment_id FROM instances WHERE id = $1", *instanceID).Scan(&environment)
		if err != nil {
			return generated.Hold{}, fmt.Errorf("read hold instance: %w", err)
		}
		record.Scope = application
		record.Environment = &environment
	}

	if err := audit.Write(ctx, tx, record); err != nil {
		return generated.Hold{}, err
	}

	return readHoldRow(ctx, tx, workspace, id, now, false)
}

func lockTargets(ctx context.Context, tx pgx.Tx, targets []uuid.UUID) error {
	if len(targets) == 0 {
		return nil
	}

	ordered := slices.Clone(targets)
	slices.SortFunc(ordered, func(first, second uuid.UUID) int {
		return bytes.Compare(first[:], second[:])
	})

	_, err := tx.Exec(ctx, "SELECT id FROM targets WHERE id = ANY ($1) ORDER BY id FOR NO KEY UPDATE", ordered)
	if err != nil {
		return fmt.Errorf("lock hold targets: %w", err)
	}

	return nil
}

func expireStaleHolds(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scopeID *uuid.UUID,
	instanceID *uuid.UUID,
	now time.Time,
) error {
	const statement = `
		UPDATE administrative_holds SET released_at = expires_at, released_by_kind = 'system',
			released_by_id = NULL, released_by_name = 'Runtime', release_reason = 'expired'
		WHERE workspace_id = $1 AND released_at IS NULL AND expires_at IS NOT NULL AND expires_at <= $2
			AND (($3::uuid IS NOT NULL AND scope_id = $3) OR ($4::uuid IS NOT NULL AND instance_id = $4))`

	if _, err := tx.Exec(ctx, statement, workspace, now, scopeID, instanceID); err != nil {
		return fmt.Errorf("expire holds: %w", err)
	}

	return nil
}

func stopHeldInstances(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	instances []uuid.UUID,
	now time.Time,
) error {
	if len(instances) == 0 {
		return nil
	}

	queued, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "read queued hold operations", `
		SELECT id FROM operations
		WHERE workspace_id = $1 AND instance_id = ANY ($2) AND state = 'queued'
			AND kind = ANY ($3) ORDER BY id`, workspace, instances,
		[]string{string(protocol.KindStart), string(protocol.KindRestart), string(protocol.KindReinstall),
			string(protocol.KindDeploy), string(protocol.KindRestore), string(protocol.KindTakeover),
			string(protocol.KindRunHooks)},
	)
	if err != nil {
		return err
	}

	stopped := outcome{
		status: protocol.StatusCancelled, code: "instance_held", message: holdMessage,
	}
	if err := cancelOperations(ctx, tx, queued, false, stopped, now); err != nil {
		return err
	}

	rows, err := tx.Query(ctx, `
		INSERT INTO operations (id, workspace_id, instance_id, agent_id, kind, running, author_kind, author_name,
			created_at, placement)
		SELECT gen_random_uuid(), i.workspace_id, i.id, i.agent_id, 'stop', false, 'system', 'Runtime', $3, i.placement
		FROM instances i
		LEFT JOIN instance_observations o ON o.instance_id = i.id AND o.agent_id = i.agent_id
		WHERE i.workspace_id = $1 AND i.id = ANY ($2) AND i.agent_id IS NOT NULL
			AND i.desired_release_id IS NOT NULL AND i.removed_at IS NULL AND NOT i.desired_removed
			AND (i.desired_running OR EXISTS (
				SELECT 1 FROM operations w WHERE w.instance_id = i.id AND w.state = 'leased')
				OR coalesce(o.state, 'unknown') IN ('starting', 'running', 'unknown'))
			AND NOT EXISTS (
				SELECT 1 FROM operations w WHERE w.instance_id = i.id AND w.state = 'queued' AND w.kind = 'stop')
		RETURNING agent_id`, workspace, instances, now)

	if err != nil {
		return fmt.Errorf("queue hold stops: %w", err)
	}

	agents := map[uuid.UUID]bool{}
	for rows.Next() {
		var agent uuid.UUID
		if err := rows.Scan(&agent); err != nil {
			rows.Close()

			return fmt.Errorf("read hold stop agents: %w", err)
		}
		agents[agent] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()

		return fmt.Errorf("read hold stop agents: %w", err)
	}
	rows.Close()

	if _, err := tx.Exec(ctx,
		"UPDATE instances SET desired_running = false WHERE workspace_id = $1 AND id = ANY ($2)",
		workspace, instances,
	); err != nil {
		return fmt.Errorf("stop held instances: %w", err)
	}

	for agent := range agents {
		if err := notifyWaiter(ctx, tx, agent); err != nil {
			return err
		}
	}

	return nil
}

func (handler *Handler) ReleaseHold(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	holdID uuid.UUID,
) {
	ctx := r.Context()

	var body generated.HoldRelease
	if r.ContentLength != 0 {
		if err := httpapi.Decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
			httpapi.Fail(w, r, err)

			return
		}
	}

	released, err := handler.releaseHoldByID(ctx, workspaceID, holdID, body.Reason)
	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, released)
}

func (handler *Handler) releaseHoldByID(
	ctx context.Context,
	workspace uuid.UUID,
	id uuid.UUID,
	reason *string,
) (generated.Hold, error) {
	var released generated.Hold

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		var err error
		released, err = handler.releaseHold(ctx, tx, workspace, id, reason)

		return err
	})
	if err != nil {
		return generated.Hold{}, err
	}

	return released, nil
}

func (handler *Handler) releaseHold(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	id uuid.UUID,
	reason *string,
) (generated.Hold, error) {
	now, err := handler.clock(ctx, tx)
	if err != nil {
		return generated.Hold{}, err
	}

	if err := lockHolds(ctx, tx, workspace); err != nil {
		return generated.Hold{}, err
	}

	found, err := readHoldRow(ctx, tx, workspace, id, now, true)
	if err != nil {
		return generated.Hold{}, err
	}

	if found.ScopeID != nil {
		request := access.Request{
			Workspace: workspace, Permission: access.InstanceControl, Scope: *found.ScopeID,
		}
		if err := requireResource(ctx, tx, request, "hold"); err != nil {
			return generated.Hold{}, err
		}
	} else {
		var application, environment uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT application_id, environment_id FROM instances WHERE workspace_id = $1 AND id = $2`,
			workspace, *found.InstanceID,
		).Scan(&application, &environment)
		if errors.Is(err, pgx.ErrNoRows) {
			return generated.Hold{}, fault.Missing("hold")
		}
		if err != nil {
			return generated.Hold{}, fmt.Errorf("read hold instance: %w", err)
		}

		request := access.Request{
			Workspace: workspace, Permission: access.InstanceControl, Scope: application,
			Environment: &environment, Instance: *found.InstanceID,
		}
		if err := requireResource(ctx, tx, request, "hold"); err != nil {
			return generated.Hold{}, err
		}
	}

	if found.State != generated.HoldActive {
		return generated.Hold{}, fault.Conflict("hold_inactive", "The hold is already released or expired.")
	}

	author := access.Current(ctx)
	var releaseReason *string
	if reason != nil {
		trimmed := strings.TrimSpace(*reason)
		if trimmed == "" || len(*reason) > 500 {
			return generated.Hold{}, fault.Invalid("A release reason has 1 to 500 characters.")
		}
		releaseReason = &trimmed
	}

	_, err = tx.Exec(ctx, `
		UPDATE administrative_holds SET released_at = $3, released_by_kind = $4, released_by_id = $5,
			released_by_name = $6, release_reason = $7
		WHERE workspace_id = $1 AND id = $2`,
		workspace, id, now, author.Kind, author.Identifier(), author.Name, releaseReason,
	)
	if err != nil {
		return generated.Hold{}, fmt.Errorf("release hold: %w", err)
	}

	details := map[string]any{}
	if releaseReason != nil {
		details["reason"] = *releaseReason
	}
	record := audit.Record{
		Workspace: workspace, Action: "hold.released", Kind: "hold", Resource: id, Details: details,
	}
	if found.ScopeID != nil {
		record.Scope = *found.ScopeID
	} else {
		var application, environment uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT application_id, environment_id FROM instances WHERE workspace_id = $1 AND id = $2`,
			workspace, *found.InstanceID,
		).Scan(&application, &environment)
		if err != nil {
			return generated.Hold{}, fmt.Errorf("read hold instance: %w", err)
		}
		record.Scope = application
		record.Environment = &environment
	}

	if err := audit.Write(ctx, tx, record); err != nil {
		return generated.Hold{}, err
	}

	return readHoldRow(ctx, tx, workspace, id, now, false)
}

// HoldMember applies an instance hold for one member of a bulk operation.
func (handler *Handler) HoldMember(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	reason string,
	expiresAt *time.Time,
	key *string,
) (generated.InstanceOutcome, error) {
	trimmed := strings.TrimSpace(reason)
	var err error

	if trimmed == "" || len(reason) > 500 {
		err = fault.Invalid("A hold needs a reason of 1 to 500 characters.")
	} else {
		err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			_, err := handler.applyHold(ctx, tx, workspace, nil, &instance, trimmed, expiresAt)
			return err
		})
	}

	if err == nil {
		return generated.InstanceOutcome{InstanceID: instance}, nil
	}

	return handler.memberRefusal(ctx, workspace, instance, "hold.applied", err)
}

// ReleaseMember releases the active instance hold of one member of a bulk operation.
func (handler *Handler) ReleaseMember(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	reason *string,
	key *string,
) (generated.InstanceOutcome, error) {
	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := lockHolds(ctx, tx, workspace); err != nil {
			return err
		}

		now, err := handler.clock(ctx, tx)
		if err != nil {
			return err
		}

		var id uuid.UUID

		err = tx.QueryRow(ctx, `
			SELECT id FROM administrative_holds
			WHERE workspace_id = $1 AND instance_id = $2 AND released_at IS NULL
				AND (expires_at IS NULL OR expires_at > $3)
			ORDER BY id DESC LIMIT 1 FOR UPDATE`,
			workspace, instance, now,
		).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Conflict("hold_inactive", "The instance has no active hold of its own.")
		}
		if err != nil {
			return fmt.Errorf("find instance hold: %w", err)
		}

		_, err = handler.releaseHold(ctx, tx, workspace, id, reason)

		return err
	})

	if err == nil {
		return generated.InstanceOutcome{InstanceID: instance}, nil
	}

	return handler.memberRefusal(ctx, workspace, instance, "hold.released", err)
}

func (handler *Handler) memberRefusal(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	action string,
	err error,
) (generated.InstanceOutcome, error) {
	if ctx.Err() != nil {
		return generated.InstanceOutcome{}, err
	}

	var failure *fault.Error
	if !errors.As(err, &failure) {
		slog.ErrorContext(ctx, "An instance hold action failed.", "instance", instance, "error", err)
		failure = fault.New(http.StatusInternalServerError, "internal", "Runtime could not change the hold.")
	}

	result := audit.Failed
	switch failure.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests:
		result = audit.Denied
	}

	handler.reportRefusal(ctx, audit.Record{
		Workspace: workspace, Action: action, Kind: "instance", Resource: instance,
		Outcome: result, Code: failure.Code,
	})

	return generated.InstanceOutcome{
		InstanceID: instance,
		Error:      &generated.InstanceRefusal{Code: failure.Code, Message: failure.Message},
	}, nil
}

func decodeHolds(raw []byte) ([]generated.Hold, error) {
	if len(raw) == 0 {
		return []generated.Hold{}, nil
	}

	var holds []generated.Hold
	if err := json.Unmarshal(raw, &holds); err != nil {
		return nil, fmt.Errorf("decode instance holds: %w", err)
	}
	if holds == nil {
		holds = []generated.Hold{}
	}

	return holds, nil
}
