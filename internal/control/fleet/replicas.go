package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// openStates are the operation states that still occupy an instance.
const openStates = "('queued', 'leased')"

// target is the locked row that every change to its instances is serialised by.
type target struct {
	id uuid.UUID

	workspace uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	replicas int

	provider string

	labels map[string]string

	allowance int

	active *uuid.UUID

	name string

	// archived is whether the environment was archived.
	archived bool
}

// rollout is the target's unfinished deployment.
type rollout struct {
	id uuid.UUID

	release uuid.UUID

	state string

	cancelling bool

	message *string

	// allowance is the one the deployment was requested with, whatever the target says now.
	allowance int

	author access.Principal

	kind generated.DeploymentKind

	// threshold is how many failed instances stop the rollout.
	threshold int

	// reverts is whether a failure brings back the previous release.
	reverts bool

	previous *uuid.UUID

	// origin is the failed deployment that this one undoes.
	origin *uuid.UUID

	// live is whether the application keeps running while its files are replaced.
	live bool

	// hooks is the mode chosen for change hooks, or nil.
	hooks *generated.ChangeHookMode

	// revision is the newest one when the deployment was requested.
	revision int64
}

// replica is one instance with everything the reconciler decides from.
type replica struct {
	id uuid.UUID

	ordinal int

	name string

	agent *uuid.UUID

	// release is the desired release.
	release *uuid.UUID

	// observed is the release the agent last confirmed.
	observed *uuid.UUID

	running bool

	removed bool

	held reservation

	// heldBy is true while an administrative hold applies, and observedRunning records that the agent reported the
	// application running or starting.
	heldBy bool

	observedRunning bool

	// severed is true when the agent's credential was revoked, so nothing can change the instance again.
	severed bool

	reachable bool

	available bool

	// touched is true once an agent has leased any operation for the instance.
	touched bool

	// tried lists releases the instance has attempted. The reconciler never repeats one by itself.
	tried []uuid.UUID

	// failures counts removals that failed, and failed is when the last one did.
	failures int

	// unstopped is when a stop last failed. A held instance that keeps running is not stopped again at once.
	unstopped *time.Time

	failed *time.Time

	open []errand

	step *step
}

// errand is a queued or leased operation.
type errand struct {
	id uuid.UUID

	instance uuid.UUID

	kind protocol.Kind

	leased bool
}

// step is one instance's place in a rollout.
type step struct {
	instance uuid.UUID

	state string

	message *string
}

const targetColumns = `
	t.id, t.workspace_id, t.application_id, t.environment_id, t.replicas, t.provider, t.labels, t.max_unavailable,
	t.active_release_id, s.slug || '-' || e.slug, e.archived_at IS NOT NULL`

const targetJoins = `
	JOIN scopes s ON s.id = t.application_id
	JOIN environments e ON e.id = t.environment_id`

// lockTarget returns nil when the target does not exist, or when skip is set and another server is working on it.
func lockTarget(ctx context.Context, tx pgx.Tx, id uuid.UUID, skip bool) (*target, error) {
	statement := "SELECT " + targetColumns + " FROM targets t" + targetJoins + " WHERE t.id = $1 FOR NO KEY UPDATE OF t"

	if skip {
		statement += " SKIP LOCKED"
	}

	locked := &target{}

	err := tx.QueryRow(ctx, statement, id).Scan(
		&locked.id,
		&locked.workspace,
		&locked.application,
		&locked.environment,
		&locked.replicas,
		&locked.provider,
		&locked.labels,
		&locked.allowance,
		&locked.active,
		&locked.name,
		&locked.archived,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("lock target: %w", err)
	}

	return locked, nil
}

func loadRollout(ctx context.Context, tx pgx.Tx, owner *target) (*rollout, error) {
	const statement = `
		SELECT id, release_id, state, cancelling, message, (settings ->> 'maxUnavailable')::int, author_kind,
			coalesce(author_id, '00000000-0000-0000-0000-000000000000'), author_name, kind, failure_threshold,
			automatic_rollback, previous_release_id, rollback_of, live, head_revision, change_hooks
		FROM deployments
		WHERE workspace_id = $1 AND application_id = $2 AND environment_id = $3 AND state IN ('pending', 'running')`

	current := &rollout{}

	err := tx.QueryRow(ctx, statement, owner.workspace, owner.application, owner.environment).Scan(
		&current.id,
		&current.release,
		&current.state,
		&current.cancelling,
		&current.message,
		&current.allowance,
		&current.author.Kind,
		&current.author.ID,
		&current.author.Name,
		&current.kind,
		&current.threshold,
		&current.reverts,
		&current.previous,
		&current.origin,
		&current.live,
		&current.revision,
		&current.hooks,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read deployment: %w", err)
	}

	return current, nil
}

func loadReplicas(ctx context.Context, tx pgx.Tx, owner *target, now time.Time) ([]*replica, error) {
	statement := `
		SELECT i.id, i.ordinal, i.name, i.agent_id, i.desired_release_id, o.release_id, i.desired_running,
			i.desired_removed, i.reserved_memory_bytes, i.reserved_cpu_millis, i.reserved_ports,
			a.revoked_at IS NOT NULL, ` + reachCondition(4) + `, ` + readyCondition(4) + `,
			EXISTS (SELECT 1 FROM operations w WHERE w.instance_id = i.id AND w.attempt > 0),
			ARRAY(SELECT DISTINCT w.release_id FROM operations w WHERE w.instance_id = i.id AND w.kind = 'deploy'
				AND (w.attempt > 0 OR w.state IN ` + openStates + `)),
			(SELECT count(*) FROM operations w WHERE w.instance_id = i.id AND w.kind = 'remove' AND w.state = 'failed'),
			(SELECT max(w.finished_at) FROM operations w WHERE w.instance_id = i.id AND w.kind = 'remove'),
			(SELECT max(w.finished_at) FROM operations w
				WHERE w.instance_id = i.id AND w.kind = 'stop' AND w.state = 'failed'),
			EXISTS (
				WITH RECURSIVE related(id) AS (
					SELECT m.group_id FROM group_matches m WHERE m.instance_id = i.id
					UNION
					SELECT e.parent_id FROM related r JOIN group_edges e ON e.child_id = r.id
				)
				SELECT 1 FROM administrative_holds h
				WHERE h.workspace_id = i.workspace_id AND h.released_at IS NULL
					AND (h.expires_at IS NULL OR h.expires_at > $5)
					AND (h.instance_id = i.id OR h.scope_id IN (SELECT id FROM related))
			),
			coalesce(o.state IN ('running', 'starting'), false)
		FROM instances i` + observationJoins + `
		WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3 AND i.removed_at IS NULL
		ORDER BY i.ordinal`

	scan := func(row pgx.CollectableRow) (*replica, error) {
		item := &replica{}

		err := row.Scan(
			&item.id,
			&item.ordinal,
			&item.name,
			&item.agent,
			&item.release,
			&item.observed,
			&item.running,
			&item.removed,
			&item.held.memory,
			&item.held.cpu,
			&item.held.ports,
			&item.severed,
			&item.reachable,
			&item.available,
			&item.touched,
			&item.tried,
			&item.failures,
			&item.failed,
			&item.unstopped,
			&item.heldBy,
			&item.observedRunning,
		)

		return item, err
	}

	return collectRows(
		ctx, tx, scan, "load instances", statement,
		owner.workspace, owner.application, owner.environment, freshAfter(now), now,
	)
}

func loadErrands(ctx context.Context, tx pgx.Tx, owner *target) ([]errand, error) {
	const statement = `
		SELECT w.id, w.instance_id, w.kind, w.state = 'leased'
		FROM operations w JOIN instances i ON i.id = w.instance_id
		WHERE i.workspace_id = $1 AND i.application_id = $2 AND i.environment_id = $3 AND i.removed_at IS NULL
			AND w.state IN ` + openStates + ` ORDER BY w.created_at, w.id`

	scan := func(row pgx.CollectableRow) (item errand, err error) {
		err = row.Scan(&item.id, &item.instance, &item.kind, &item.leased)

		return item, err
	}

	return collectRows(
		ctx, tx, scan, "load operations", statement, owner.workspace, owner.application, owner.environment,
	)
}

func loadSteps(ctx context.Context, tx pgx.Tx, deployment uuid.UUID) ([]*step, error) {
	const statement = "SELECT instance_id, state, message FROM deployment_steps WHERE deployment_id = $1"

	scan := func(row pgx.CollectableRow) (*step, error) {
		item := &step{}

		return item, row.Scan(&item.instance, &item.state, &item.message)
	}

	return collectRows(ctx, tx, scan, "load deployment steps", statement, deployment)
}

func (item *replica) attempted(release uuid.UUID) bool {
	return slices.Contains(item.tried, release)
}

// counted is whether the instance is supposed to be serving. One that a user stopped, or that Runtime can no longer
// reach for good, would otherwise use up a rollout's allowance forever.
func (item *replica) counted() bool {
	return item.running && !item.removed && !item.severed
}

// down is whether a counted instance is not serving, or may stop serving at any moment.
func (item *replica) down() bool {
	return !item.available || len(item.open) > 0
}

// includes reports whether the pointer names the release.
func includes(pointer *uuid.UUID, release uuid.UUID) bool {
	return pointer != nil && *pointer == release
}
