package fleet

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const messageLimit = 4096

func (pass *pass) rolling() bool {
	return pass.rollout != nil && (pass.rollout.state == "pending" || pass.rollout.state == "running")
}

// halted is whether the rollout must start nothing more. Below the threshold it still stops once failed instances use
// up the whole allowance, because it would otherwise wait for them forever.
func (pass *pass) halted() bool {
	if pass.rollout.cancelling {
		return true
	}

	running := 0
	failed := 0
	lost := 0

	for _, item := range pass.items {
		if item.step == nil {
			continue
		}

		switch item.step.state {
		case "cancelled":
			return true
		case "running":
			running++
		case "failed":
			failed++

			if item.counted() && item.down() {
				lost++
			}
		}
	}

	return failed >= pass.rollout.threshold || (failed > 0 && running == 0 && lost >= pass.rollout.allowance)
}

// enlist adds instances created during the rollout and drops those nothing can change any more. A restart covers only
// the instances that ran when it was requested, and leaves out any that somebody has stopped since.
func (pass *pass) enlist(context.Context) error {
	const add = `
		INSERT INTO deployment_steps (workspace_id, deployment_id, instance_id) VALUES ($1, $2, $3)
		ON CONFLICT DO NOTHING`

	const drop = "DELETE FROM deployment_steps WHERE deployment_id = $1 AND instance_id = $2"

	if !pass.rolling() || pass.halted() {
		return nil
	}

	restarting := pass.rollout.kind == generated.DeploymentKindRestart

	for _, item := range pass.items {
		excluded := item.severed || item.heldBy || (restarting && !item.running)

		if excluded && item.step != nil && item.step.state == "pending" {
			item.step = nil

			pass.queue(drop, pass.rollout.id, item.id)
		}

		if !excluded && !restarting && item.step == nil {
			item.step = &step{instance: item.id, state: "pending"}

			pass.queue(add, pass.target.workspace, pass.rollout.id, item.id)
		}
	}

	return nil
}

// roll starts as many steps as the target allows, stops the rollout after a failure, and finishes it.
func (pass *pass) roll(ctx context.Context) error {
	if !pass.rolling() {
		return nil
	}

	if !pass.halted() {
		if err := pass.advance(ctx); err != nil {
			return err
		}
	}

	if !pass.halted() {
		return pass.finish(ctx)
	}

	// The writes below read rows that queued writes may still change.
	if err := pass.flush(ctx); err != nil {
		return err
	}

	changed, err := haltDeployment(ctx, pass.tx, pass.rollout.id, pass.rollout.cancelling, pass.now)

	if err != nil {
		return err
	}

	if changed {
		pass.changed = true
		pass.again = true

		return nil
	}

	return pass.finish(ctx)
}

// advance starts pending steps. A step never makes more instances unavailable than the deployment allows, counting
// those that are unavailable for any other reason. Updating an instance that is already down costs nothing.
func (pass *pass) advance(ctx context.Context) error {
	const begin = `
		UPDATE deployment_steps SET state = 'running', operation_id = $3, message = NULL
		WHERE deployment_id = $1 AND instance_id = $2`

	const refuse = `
		UPDATE deployment_steps SET state = 'failed', message = $3 WHERE deployment_id = $1 AND instance_id = $2`

	var pending []*replica

	active := 0
	down := 0

	for _, item := range pass.items {
		if item.counted() && item.down() {
			down++
		}

		if item.step == nil {
			continue
		}

		switch item.step.state {
		case "running":
			active++
		case "pending":
			pending = append(pending, item)
		}
	}

	idle := func(item *replica) bool { return !item.counted() || item.down() }

	slices.SortStableFunc(pending, func(first *replica, second *replica) int {
		if idle(first) == idle(second) {
			return cmp.Compare(first.ordinal, second.ordinal)
		}

		if idle(first) {
			return -1
		}

		return 1
	})

	for _, item := range pending {
		if active >= pass.rollout.allowance {
			break
		}

		if item.heldBy {
			continue
		}

		if item.agent == nil || !item.reachable || len(item.open) > 0 {
			continue
		}

		serving := !idle(item)

		if serving && down >= pass.rollout.allowance {
			break
		}

		// The step waits for a move, and then starts on the machine that has the instance, or for an import.
		blocked, err := blockedData(ctx, pass.tx, item.id)

		if err != nil {
			return err
		}

		if blocked {
			continue
		}

		problem, err := pass.begin(ctx, item)

		if err != nil {
			return err
		}

		if problem != nil {
			item.step.state = "failed"
			item.step.message = &problem.message

			pass.queue(refuse, pass.rollout.id, item.id, problem.message)

			// Whether other instances may still start depends on the threshold.
			pass.again = true

			return nil
		}

		active++

		if serving {
			down++
		}

		item.step.state = "running"

		pass.queue(begin, pass.rollout.id, item.id, item.open[0].id)
	}

	return nil
}

// begin queues one step. A restart needs nothing from the agent that the instance does not already hold.
func (pass *pass) begin(ctx context.Context, item *replica) (*reason, error) {
	if pass.rollout.kind == generated.DeploymentKindRestart {
		return nil, pass.enqueue(ctx, item, protocol.KindRestart, nil, pass.rollout)
	}

	return pass.start(ctx, item, pass.rollout.release, pass.rollout)
}

// finish records the rollout's state. The active release changes only here, once every instance has the new one.
func (pass *pass) finish(ctx context.Context) error {
	const update = `
		UPDATE deployments SET state = $2, message = $3,
			finished_at = CASE WHEN $4 THEN $5::timestamptz END
		WHERE id = $1`

	const activate = "UPDATE targets SET active_release_id = $2, updated_at = $3 WHERE id = $1"

	counts := map[string]int{}

	var failures []string

	for _, item := range pass.items {
		if item.step == nil {
			continue
		}

		counts[item.step.state]++

		if item.step.state == "failed" {
			failures = append(failures, item.name+": "+pointed(item.step.message, "The deployment failed."))
		}
	}

	state := "succeeded"
	message := ""
	ended := counts["pending"] == 0 && counts["running"] == 0

	switch {
	case !ended && counts["running"] == 0 && counts["succeeded"] == 0:
		state = "pending"
		message = pass.explain()
	case !ended:
		state = "running"

		if counts["running"] == 0 {
			message = pass.explain()
		}
	case counts["failed"] > 0:
		state = "failed"
	// Without steps, every instance was removed before the cancelled rollout reached any.
	case counts["cancelled"] > 0 || (pass.rollout.cancelling && len(counts) == 0):
		state = "cancelled"
		message = "The deployment was cancelled before it reached every instance."
	}

	if len(failures) > 0 {
		message = cleanText(strings.Join(failures, "\n"), messageLimit)
	}

	if pass.rollout.state != state || pointed(pass.rollout.message, "") != message {
		pass.queue(update, pass.rollout.id, state, optionalText(message), ended, pass.now)
	}

	pass.rollout.state = state
	pass.rollout.message = optionalText(message)

	if state == "succeeded" && pass.rollout.kind == generated.DeploymentKindRelease {
		pass.target.active = &pass.rollout.release

		pass.queue(activate, pass.target.id, pass.rollout.release, pass.now)
	}

	if !ended {
		return nil
	}

	// Instances the rollout did not reach still need the active release.
	pass.again = true

	code := ""

	switch state {
	case "failed":
		code = "deployment_failed"
	case "cancelled":
		code = "cancelled"
	}

	if err := recordRollout(ctx, pass.tx, pass.target, pass.rollout, protocol.Status(state), code); err != nil {
		return err
	}

	if state != "failed" {
		return nil
	}

	return pass.revert(ctx)
}

// explain says why nothing is in progress.
func (pass *pass) explain() string {
	unplaced := 0
	unreachable := 0
	unavailable := 0

	for _, item := range pass.items {
		switch {
		case item.step == nil || item.severed:
		case item.agent == nil:
			unplaced++
		case !item.reachable:
			unreachable++
		case item.counted() && item.down():
			unavailable++
		}
	}

	return fmt.Sprintf(
		"Waiting for instances to recover: %d without an agent, %d on an agent that is not reporting, %d not ready.",
		unplaced, unreachable, unavailable,
	)
}

// haltDeployment cancels everything that has not reached an agent. With interrupt it also asks agents to stop work in
// progress, which they do unless promotion has begun. It reports whether anything changed.
func haltDeployment(
	ctx context.Context,
	tx pgx.Tx,
	deployment uuid.UUID,
	interrupt bool,
	now time.Time,
) (bool, error) {
	const find = `
		SELECT id FROM operations
		WHERE deployment_id = $1 AND (state = 'queued' OR ($2 AND state = 'leased' AND NOT cancelling))`

	const cancel = `
		UPDATE deployment_steps SET state = 'cancelled' WHERE deployment_id = $1 AND state = 'pending'
		RETURNING instance_id`

	const read = "SELECT kind FROM deployments WHERE id = $1"

	operations, err := collectRows(
		ctx, tx, pgx.RowTo[uuid.UUID], "find deployment operations", find, deployment, interrupt,
	)

	if err != nil {
		return false, err
	}

	stopped := outcome{
		status:  protocol.StatusCancelled,
		code:    "deployment_stopped",
		message: "The deployment stopped before this instance.",
	}

	if err := cancelOperations(ctx, tx, operations, interrupt, stopped, now); err != nil {
		return false, err
	}

	instances, err := collectRows(ctx, tx, pgx.RowTo[uuid.UUID], "cancel deployment steps", cancel, deployment)

	if err != nil {
		return false, err
	}

	kind, err := collectOne(ctx, tx, pgx.RowTo[generated.DeploymentKind], "deployment", read, deployment)

	if err != nil {
		return false, err
	}

	changed := len(operations)+len(instances) > 0

	// A restart never changed which release an instance should have.
	if kind == generated.DeploymentKindRestart {
		return changed, nil
	}

	return changed, revertInstances(ctx, tx, instances)
}

func pointed(text *string, fallback string) string {
	if text == nil {
		return fallback
	}

	return *text
}
