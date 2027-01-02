package fleet

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	// roundLimit bounds how often one pass reloads after a decision that changes what follows.
	roundLimit = 5

	removalDelay = 30 * time.Second

	// stopDelay is how long a held instance that could not be stopped waits for the next attempt.
	stopDelay = time.Minute

	removalCeiling = time.Hour

	// erasureDelay is how long the retention rule waits after moved data could not be erased.
	erasureDelay = 5 * time.Minute

	unsettledDelay = 15 * time.Second
)

// pass brings one locked target's instances towards what is desired. It decides from what it loaded, queues its writes,
// and sends them together.
type pass struct {
	handler *Handler

	tx pgx.Tx

	now time.Time

	target *target

	rollout *rollout

	items []*replica

	// machines is nil until something needs a reservation. Loading it takes the placement lock.
	machines map[uuid.UUID]*machine

	demands map[uuid.UUID]demand

	batch *pgx.Batch

	// again asks for another round because a write changed what the loaded state says.
	again bool

	changed bool
}

// ReconcileTargets visits every target that differs from what is desired. A failing target does not stop the others.
func (handler *Handler) ReconcileTargets(ctx context.Context) error {
	const statement = `
		SELECT t.id FROM targets t
		WHERE t.replicas <> (
				SELECT count(*) FROM instances i
				WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
					AND i.removed_at IS NULL AND NOT i.desired_removed)
			OR EXISTS (
				SELECT 1 FROM deployments d
				WHERE d.application_id = t.application_id AND d.environment_id = t.environment_id
					AND d.state IN ('pending', 'running'))
			OR EXISTS (
				SELECT 1 FROM instances i LEFT JOIN agents a ON a.id = i.agent_id
				WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
					AND i.removed_at IS NULL AND (
						i.desired_removed
						OR (t.active_release_id IS NOT NULL AND (i.agent_id IS NULL OR i.desired_release_id IS NULL
							OR (NOT EXISTS (
								SELECT 1 FROM operations w WHERE w.instance_id = i.id AND w.kind = 'deploy')
								AND NOT EXISTS (
									SELECT 1 FROM instance_migrations m WHERE m.kind = 'clone'
										AND m.target_instance_id = i.id
										AND m.state NOT IN ('accepted', 'failed', 'cancelled')))))
						OR (a.revoked_at IS NOT NULL AND EXISTS (
							SELECT 1 FROM operations w WHERE w.instance_id = i.id AND w.state IN ` + openStates + `))))
			OR EXISTS (
				SELECT 1 FROM instances i
				WHERE i.application_id = t.application_id AND i.environment_id = t.environment_id
					AND i.removed_at IS NULL AND (i.desired_running OR EXISTS (
						SELECT 1 FROM operations w WHERE w.instance_id = i.id AND w.state IN ` + openStates + `
							AND w.kind NOT IN ('stop', 'remove', 'takeover', 'erase', 'import'))
						OR (EXISTS (SELECT 1 FROM instance_observations o
								WHERE o.instance_id = i.id AND o.state IN ('running', 'starting'))
							AND NOT EXISTS (SELECT 1 FROM operations w
								WHERE w.instance_id = i.id AND w.kind = 'stop' AND w.state IN ` + openStates + `)))
					AND EXISTS (
						SELECT 1 FROM administrative_holds h
						WHERE h.workspace_id = i.workspace_id AND h.released_at IS NULL
							AND (h.expires_at IS NULL OR h.expires_at > clock_timestamp())
							AND (h.instance_id = i.id OR h.scope_id IN (
								WITH RECURSIVE related(id) AS (
									SELECT m.group_id FROM group_matches m WHERE m.instance_id = i.id
									UNION
									SELECT e.parent_id FROM related r JOIN group_edges e ON e.child_id = r.id
								) SELECT id FROM related))))
		ORDER BY t.id`

	targets, err := collectRows(ctx, handler.pool, pgx.RowTo[uuid.UUID], "find targets to reconcile", statement)

	if err != nil {
		return err
	}

	for _, id := range targets {
		if err := handler.reconcileTarget(ctx, id, true); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			slog.ErrorContext(ctx, "A deployment target could not be reconciled.", "target", id, "error", err)
		}
	}

	return nil
}

func (handler *Handler) reconcileTarget(ctx context.Context, id uuid.UUID, skip bool) error {
	limited, cancel := context.WithTimeout(ctx, reconcileTimeout)

	defer cancel()

	// The work is Runtime's own, even when a user's request or an agent's result made it due.
	limited = access.Attach(limited, access.System)

	return database.Transact(limited, handler.pool, func(tx pgx.Tx) error {
		locked, err := lockTarget(limited, tx, id, skip)

		if err != nil || locked == nil {
			return err
		}

		now, err := handler.clock(limited, tx)

		if err != nil {
			return err
		}

		current := &pass{handler: handler, tx: tx, now: now, target: locked, demands: map[uuid.UUID]demand{}}

		return current.run(limited)
	})
}

// settleTarget reconciles after a change that is already committed. The background loop repeats the work if it fails.
func (handler *Handler) settleTarget(ctx context.Context, id uuid.UUID) {
	if err := handler.reconcileTarget(ctx, id, false); err != nil && ctx.Err() == nil {
		slog.ErrorContext(ctx, "A deployment target could not be reconciled and will be retried.", "target", id, "error", err)
	}
}

func (pass *pass) run(ctx context.Context) error {
	for range roundLimit {
		pass.again = false

		if err := pass.load(ctx); err != nil {
			return err
		}

		for _, stage := range []func(context.Context) error{
			pass.sever, pass.holds, pass.scale, pass.retire, pass.enlist, pass.place, pass.roll, pass.converge, pass.trim,
		} {
			if err := stage(ctx); err != nil {
				return err
			}

			if pass.again {
				break
			}
		}

		if err := pass.flush(ctx); err != nil {
			return err
		}

		if !pass.again {
			break
		}
	}

	if !pass.changed {
		return nil
	}

	if pass.rollout != nil {
		if err := pass.announce(ctx, "deployment.updated", pass.rollout.id); err != nil {
			return err
		}
	}

	return pass.announce(ctx, "target.updated", pass.target.id)
}

func (pass *pass) announce(ctx context.Context, kind string, resource uuid.UUID) error {
	return events.Append(ctx, pass.tx, events.Event{
		Workspace:   pass.target.workspace,
		Type:        kind,
		Resource:    resource,
		Scope:       pass.target.application,
		Environment: &pass.target.environment,
	})
}

func (pass *pass) load(ctx context.Context) error {
	pass.batch = &pgx.Batch{}

	found, err := loadRollout(ctx, pass.tx, pass.target)

	if err != nil {
		return err
	}

	// A rollout that finished in an earlier round stays known so that its last change is announced.
	if found != nil {
		pass.rollout = found
	}

	pass.items, err = loadReplicas(ctx, pass.tx, pass.target, pass.now)

	if err != nil {
		return err
	}

	errands, err := loadErrands(ctx, pass.tx, pass.target)

	if err != nil {
		return err
	}

	index := make(map[uuid.UUID]*replica, len(pass.items))

	for _, item := range pass.items {
		index[item.id] = item
	}

	for _, errand := range errands {
		if item := index[errand.instance]; item != nil {
			item.open = append(item.open, errand)
		}
	}

	if !pass.rolling() {
		return nil
	}

	steps, err := loadSteps(ctx, pass.tx, pass.rollout.id)

	if err != nil {
		return err
	}

	for _, step := range steps {
		if item := index[step.instance]; item != nil {
			item.step = step
		}
	}

	return nil
}

func (pass *pass) queue(statement string, arguments ...any) {
	pass.changed = true

	pass.batch.Queue(statement, arguments...)
}

func (pass *pass) flush(ctx context.Context) error {
	if pass.batch.Len() == 0 {
		return nil
	}

	if err := pass.tx.SendBatch(ctx, pass.batch).Close(); err != nil {
		return fmt.Errorf("write reconciliation: %w", err)
	}

	pass.batch = &pgx.Batch{}

	return nil
}

// sever ends operations that a revoked agent can no longer claim or report.
func (pass *pass) sever(ctx context.Context) error {
	for _, item := range pass.items {
		if !item.severed {
			continue
		}

		for _, errand := range item.open {
			ended := outcome{
				status:  protocol.StatusFailed,
				code:    "agent_revoked",
				message: "The machine's agent was revoked before it reported a result.",
			}

			if err := concludeOperation(ctx, pass.tx, errand.id, ended, pass.now); err != nil {
				return err
			}

			pass.changed = true
			pass.again = true
		}
	}

	return nil
}

// holds keeps administratively held instances stopped, withdraws their queued work, and fails pending rollout steps.
func (pass *pass) holds(ctx context.Context) error {
	var cancelled []uuid.UUID

	for _, item := range pass.items {
		if !item.heldBy || item.removed {
			continue
		}

		wasRunning := item.running
		if item.running {
			item.running = false
			pass.queue("UPDATE instances SET desired_running = false WHERE id = $1", item.id)
		}

		for _, errand := range item.open {
			if errand.leased {
				continue
			}
			switch errand.kind {
			case protocol.KindStop, protocol.KindRemove, protocol.KindTakeover, protocol.KindErase,
				protocol.KindImport:
				continue
			}
			cancelled = append(cancelled, errand.id)
		}

		hasStop := slices.ContainsFunc(item.open, func(errand errand) bool { return errand.kind == protocol.KindStop })
		waiting := item.unstopped != nil && pass.now.Before(item.unstopped.Add(stopDelay))

		if !hasStop && !waiting && item.agent != nil && !item.severed && (wasRunning || item.observedRunning) {
			if err := pass.enqueue(ctx, item, protocol.KindStop, nil, nil); err != nil {
				return err
			}
		}

		if item.step != nil && item.step.state == "pending" {
			message := "The instance is on hold."
			item.step.state = "failed"
			item.step.message = &message
			pass.queue(
				"UPDATE deployment_steps SET state = 'failed', message = $3 WHERE deployment_id = $1 AND instance_id = $2",
				pass.rollout.id, item.id, message,
			)
			pass.changed = true
			pass.again = true
		}
	}

	if len(cancelled) == 0 {
		return nil
	}

	stopped := outcome{status: protocol.StatusCancelled, code: "instance_held", message: holdMessage}
	if err := cancelOperations(ctx, pass.tx, cancelled, false, stopped, pass.now); err != nil {
		return err
	}

	pass.changed = true
	pass.again = true

	return nil
}

// scale adds missing instances and marks surplus ones for removal.
func (pass *pass) scale(ctx context.Context) error {
	const insert = `
		INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider, created_at,
			desired_running)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	var present []*replica

	taken := map[int]bool{}

	for _, item := range pass.items {
		// An instance being removed keeps its ordinal until it has gone.
		taken[item.ordinal] = true

		if !item.removed {
			present = append(present, item)
		}
	}

	if surplus := len(present) - pass.target.replicas; surplus > 0 {
		slices.SortFunc(present, compareSurplus)

		for _, item := range present[:surplus] {
			if err := pass.discard(ctx, item); err != nil {
				return err
			}
		}

		return nil
	}

	heldTarget, err := targetHeld(
		ctx, pass.tx, pass.target.workspace, pass.target.application, pass.target.environment, pass.now,
	)
	if err != nil {
		return err
	}

	ordinal := 0

	for range pass.target.replicas - len(present) {
		for taken[ordinal] {
			ordinal++
		}

		taken[ordinal] = true

		id, err := uuid.NewV7()

		if err != nil {
			return fmt.Errorf("create instance ID: %w", err)
		}

		item := &replica{
			id: id, ordinal: ordinal, name: pass.target.name + "-" + strconv.Itoa(ordinal), running: !heldTarget,
			heldBy: heldTarget,
		}

		pass.items = append(pass.items, item)
		pass.queue(
			insert, id, pass.target.workspace, pass.target.application, pass.target.environment, ordinal, item.name,
			pass.target.provider, pass.now, !heldTarget,
		)
		pass.again = true

		if err := pass.record(ctx, "instance.created", id, map[string]any{"name": item.name}); err != nil {
			return err
		}
	}

	return nil
}

// compareSurplus puts the instances whose loss matters least first.
func compareSurplus(first *replica, second *replica) int {
	rank := func(item *replica) int {
		switch {
		case item.severed:
			return 0
		case item.agent == nil:
			return 1
		case item.running && !item.available:
			return 2
		default:
			return 3
		}
	}

	return cmp.Or(cmp.Compare(rank(first), rank(second)), cmp.Compare(second.ordinal, first.ordinal))
}

func (pass *pass) discard(ctx context.Context, item *replica) error {
	const mark = "UPDATE instances SET desired_removed = true WHERE id = $1"

	const leave = `
		DELETE FROM deployment_steps s USING deployments d
		WHERE s.deployment_id = d.id AND s.instance_id = $1 AND d.state IN ('awaiting_approval', 'pending', 'running')`

	var pending []uuid.UUID

	for _, errand := range item.open {
		if errand.kind != protocol.KindRemove {
			pending = append(pending, errand.id)
		}
	}

	stopped := outcome{
		status: protocol.StatusCancelled, code: "instance_removed", message: "The instance is being removed.",
	}

	if err := cancelOperations(ctx, pass.tx, pending, true, stopped, pass.now); err != nil {
		return err
	}

	item.removed = true
	item.step = nil

	pass.queue(mark, item.id)
	pass.queue(leave, item.id)

	if err := pass.record(ctx, "instance.discarded", item.id, map[string]any{"name": item.name}); err != nil {
		return err
	}

	// Cancelling may have raced with a claim, so removal starts from what the database now says.
	pass.again = true

	return nil
}

// retire removes instances through an operation unless no agent has, or can have, anything to remove.
func (pass *pass) retire(ctx context.Context) error {
	const forget = "DELETE FROM instance_observations WHERE instance_id = $1"

	for _, item := range pass.items {
		if !item.removed {
			continue
		}

		if item.agent == nil || item.severed || (!item.touched && len(item.open) == 0) {
			pass.queue(removeStatement, item.id, pass.now)
			pass.queue(forget, item.id)

			// Files may remain on a revoked agent's machine, which nobody can confirm.
			details := map[string]any{"name": item.name, "agentId": item.agent, "confirmed": !item.severed}

			if err := pass.record(ctx, "instance.removed", item.id, details); err != nil {
				return err
			}

			continue
		}

		started := slices.ContainsFunc(item.open, func(errand errand) bool {
			return errand.kind == protocol.KindRemove
		})

		if started || pass.now.Before(item.retry()) {
			continue
		}

		if err := pass.enqueue(ctx, item, protocol.KindRemove, nil, nil); err != nil {
			return err
		}
	}

	pass.items = slices.DeleteFunc(pass.items, func(item *replica) bool { return item.removed })

	return nil
}

// retry is when a failed removal may be attempted again.
func (item *replica) retry() time.Time {
	if item.failed == nil {
		return time.Time{}
	}

	delay := removalDelay << min(max(item.failures-1, 0), 10)

	return item.failed.Add(min(delay, removalCeiling))
}

// enqueue adds an operation behind any that is still open for the instance. It adds nothing while the instance moves
// between machines or receives an import, so callers must not rely on an open operation afterwards.
func (pass *pass) enqueue(
	ctx context.Context,
	item *replica,
	kind protocol.Kind,
	release *uuid.UUID,
	cause *rollout,
) error {
	moving, err := movingMigration(ctx, pass.tx, item.id)

	if err != nil {
		return err
	}

	// A hold and a removal still have to stop what runs, whatever becomes of an import.
	if !moving && kind != protocol.KindStop && kind != protocol.KindRemove {
		moving, err = openImport(ctx, pass.tx, item.id)

		if err != nil {
			return err
		}
	}

	if moving {
		return nil
	}

	id, err := uuid.NewV7()

	if err != nil {
		return fmt.Errorf("create operation ID: %w", err)
	}

	author := access.System

	var deployment *uuid.UUID

	if cause != nil {
		author = cause.author
		deployment = &cause.id
	}

	pass.queue(
		insertOperation, id, pass.target.workspace, item.id, *item.agent, deployment, release, kind,
		item.running && kind != protocol.KindRemove, author.Kind, author.Identifier(), author.Name, pass.now,
	)
	pass.queue(notifyStatement, item.agent.String())

	item.open = append(item.open, errand{id: id, instance: item.id, kind: kind})

	return nil
}

// place gives instances without an agent the release they should start with, and then an agent.
func (pass *pass) place(ctx context.Context) error {
	const aim = "UPDATE instances SET desired_release_id = $2 WHERE id = $1"

	const assign = `
		UPDATE instances SET agent_id = $2, placement = placement + 1, reserved_memory_bytes = $3,
			reserved_cpu_millis = $4, reserved_ports = $5
		WHERE id = $1`

	placed := map[uuid.UUID]int{}

	var positions []Position

	for _, item := range pass.items {
		if item.agent != nil {
			placed[*item.agent]++

			continue
		}

		positions = append(positions, Position{
			Instance: item.id, Application: pass.target.application, Environment: pass.target.environment,
		})
	}

	var owed map[uuid.UUID]Obligation

	for _, item := range pass.items {
		if item.agent != nil {
			continue
		}

		release := pass.target.active

		if item.step != nil && item.step.state == "pending" {
			release = &pass.rollout.release
		}

		if release == nil {
			if item.release != nil {
				item.release = nil

				pass.queue(aim, item.id, nil)
			}

			continue
		}

		if !includes(item.release, *release) {
			item.release = release

			pass.queue(aim, item.id, *release)
		}

		wanted, err := pass.measure(ctx, *release)

		if err != nil {
			return err
		}

		machines, err := pass.survey(ctx)

		if err != nil {
			return err
		}

		// Read under the placement lock, which a policy that asks for more takes as well.
		if owed == nil {
			owed, err = pass.handler.findObligations(ctx, pass.tx, pass.target.workspace, positions)

			if err != nil {
				return err
			}
		}

		wanted.owed = owed[item.id]

		chosen := chooseMachine(machines, placed, pass.target, wanted)

		if chosen == nil {
			continue
		}

		offered, _ := chosen.find(pass.target.provider)
		held := wanted.within(offered)

		chosen.adjust(reservation{}, held)

		chosen.load++
		chosen.held[pass.target.provider]++
		placed[chosen.id]++
		item.agent = &chosen.id
		item.held = held
		item.reachable = true

		pass.queue(assign, item.id, chosen.id, held.memory, held.cpu, listPorts(held))

		details := map[string]any{"name": item.name, "agentId": chosen.id, "releaseId": *release}

		if err := pass.record(ctx, "instance.placed", item.id, details); err != nil {
			return err
		}
	}

	return nil
}

// chooseMachine spreads a target's instances, then prefers the agent with the least on it.
func chooseMachine(machines map[uuid.UUID]*machine, placed map[uuid.UUID]int, owner *target, wanted demand) *machine {
	var best *machine

	for _, host := range machines {
		if host.admits(owner.provider, owner.labels, wanted) != nil {
			continue
		}

		if best == nil || cmp.Or(
			cmp.Compare(placed[host.id], placed[best.id]),
			cmp.Compare(host.load, best.load),
			slices.Compare(host.id[:], best.id[:]),
		) < 0 {
			best = host
		}
	}

	return best
}

// survey loads agents once for each pass while holding the placement lock.
func (pass *pass) survey(ctx context.Context) (map[uuid.UUID]*machine, error) {
	if pass.machines != nil {
		return pass.machines, nil
	}

	if err := LockPlacement(ctx, pass.tx, pass.target.workspace); err != nil {
		return nil, err
	}

	found, err := loadMachines(ctx, pass.tx, pass.target.workspace, pass.now)

	if err != nil {
		return nil, err
	}

	pass.machines = make(map[uuid.UUID]*machine, len(found))

	for _, host := range found {
		pass.machines[host.id] = host
	}

	return pass.machines, nil
}

func (pass *pass) measure(ctx context.Context, release uuid.UUID) (demand, error) {
	if known, exists := pass.demands[release]; exists {
		return known, nil
	}

	manifest, _, err := pass.handler.loader(ctx, pass.tx, pass.target.workspace, release)

	if err != nil {
		return demand{}, fmt.Errorf("load release %s: %w", release, err)
	}

	measured := measureManifest(manifest)
	pass.demands[release] = measured

	return measured, nil
}

// start reserves what the release needs beside what is already held and queues its deployment. It returns the reason
// when the instance's own agent cannot take the release.
func (pass *pass) start(ctx context.Context, item *replica, release uuid.UUID, cause *rollout) (*reason, error) {
	const reserve = `
		UPDATE instances SET desired_release_id = $2, reserved_memory_bytes = $3, reserved_cpu_millis = $4,
			reserved_ports = $5
		WHERE id = $1`

	wanted, err := pass.measure(ctx, release)

	if err != nil {
		return nil, err
	}

	machines, err := pass.survey(ctx)

	if err != nil {
		return nil, err
	}

	host := machines[*item.agent]

	if host == nil {
		return nil, errors.New("the instance's agent was revoked during reconciliation")
	}

	if problem := host.supports(pass.target.provider, wanted); problem != nil {
		return problem, nil
	}

	offered, _ := host.find(pass.target.provider)
	needed := item.held.widen(wanted.within(offered))

	if problem := host.fits(item.held, needed); problem != nil {
		return problem, nil
	}

	host.adjust(item.held, needed)

	item.held = needed
	item.release = &release

	pass.queue(reserve, item.id, release, needed.memory, needed.cpu, listPorts(needed))

	return nil, pass.enqueue(ctx, item, protocol.KindDeploy, &release, cause)
}

// converge deploys the active release to instances that no rollout covers. A restart brings no release, so it does not
// hold this back.
func (pass *pass) converge(ctx context.Context) error {
	if pass.target.active == nil || (pass.rolling() && pass.rollout.kind == generated.DeploymentKindRelease) {
		return nil
	}

	const aim = "UPDATE instances SET desired_release_id = $2 WHERE id = $1"

	active := *pass.target.active

	for _, item := range pass.items {
		if item.heldBy || item.agent == nil || item.severed || !item.reachable || len(item.open) > 0 {
			continue
		}

		if item.release != nil && !includes(item.release, active) {
			continue
		}

		if item.attempted(active) {
			if item.release == nil {
				pass.queue(aim, item.id, active)
			}

			continue
		}

		blocked, err := blockedData(ctx, pass.tx, item.id)

		if err != nil {
			return err
		}

		if blocked {
			continue
		}

		// Nothing depends on this instance yet, so one that does not fit waits for the next pass.
		if _, err := pass.start(ctx, item, active, nil); err != nil {
			return err
		}
	}

	return nil
}

// trim gives back what a rollout reserved once the agent confirms the release that is wanted.
func (pass *pass) trim(ctx context.Context) error {
	const shrink = `
		UPDATE instances SET reserved_memory_bytes = $2, reserved_cpu_millis = $3, reserved_ports = $4 WHERE id = $1`

	for _, item := range pass.items {
		if item.release == nil || !includes(item.observed, *item.release) || !item.reachable || len(item.open) > 0 {
			continue
		}

		wanted, err := pass.measure(ctx, *item.release)

		if err != nil {
			return err
		}

		held := wanted.widen(reservation{})

		// An empty reservation belongs to a small release or to a provider that enforces nothing, so it never grows
		// here.
		if item.held.equals(reservation{}) || item.held.equals(held) {
			continue
		}

		pass.queue(shrink, item.id, held.memory, held.cpu, listPorts(held))
	}

	return nil
}

// listPorts avoids a null array.
func listPorts(held reservation) []string {
	if held.ports == nil {
		return []string{}
	}

	return held.ports
}
