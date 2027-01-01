package fleet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// revert asks for the previous release after a deployment failed, when its release says so. The new deployment passes
// the gate like any other and may wait for approval. A deployment that is itself a rollback never causes another, so two
// failing releases cannot alternate.
func (pass *pass) revert(ctx context.Context) error {
	const explain = "UPDATE deployments SET message = $2 WHERE id = $1"

	ended := pass.rollout

	// Somebody who cancelled the deployment has taken over the decision.
	if !ended.reverts || ended.cancelling || ended.origin != nil || ended.previous == nil {
		return nil
	}

	changed := slices.ContainsFunc(pass.items, func(item *replica) bool {
		return includes(item.release, ended.release) || includes(item.observed, ended.release)
	})

	// Agents return a failed instance to its last good release themselves.
	if !changed || *ended.previous == ended.release {
		return nil
	}

	// Starting the rollback reads the state that is still queued here.
	if err := pass.flush(ctx); err != nil {
		return err
	}

	var id uuid.UUID

	// The savepoint keeps the failed deployment's own ending when the rollback is refused.
	err := pgx.BeginFunc(ctx, pass.tx, func(tx pgx.Tx) (err error) {
		id, err = pass.handler.createReversal(ctx, tx, pass.target, ended)

		return err
	})

	if err == nil {
		pass.changed = true

		if err := pass.announce(ctx, "deployment.updated", ended.id); err != nil {
			return err
		}

		return pass.announce(ctx, "deployment.updated", id)
	}

	var failure *fault.Error

	// The whole pass repeats when the rollback could not be judged.
	if !errors.As(err, &failure) || failure.Status >= http.StatusInternalServerError {
		return fmt.Errorf("roll back deployment %s: %w", ended.id, err)
	}

	reason := "The automatic rollback did not start: " + failure.Message
	message := cleanText(strings.TrimSpace(reason+"\n"+pointed(ended.message, "")), messageLimit)
	ended.message = &message

	pass.queue(explain, ended.id, message)

	return audit.Write(ctx, pass.tx, audit.Record{
		Workspace:   pass.target.workspace,
		Action:      "deployment.created",
		Kind:        "deployment",
		Resource:    ended.id,
		Scope:       pass.target.application,
		Environment: &pass.target.environment,
		Release:     *ended.previous,
		Outcome:     audit.Denied,
		Code:        failure.Code,
		Details:     map[string]any{"rollbackOf": ended.id, "requestedBy": describeActor(ended.author)},
	})
}

// createReversal keeps the failed deployment's author, so a rule against approving one's own work still holds.
func (handler *Handler) createReversal(
	ctx context.Context,
	tx pgx.Tx,
	owner *target,
	failed *rollout,
) (uuid.UUID, error) {
	const find = "SELECT digest, expired_at IS NOT NULL FROM releases WHERE id = $1 FOR SHARE"

	var digest string
	var expired bool

	if err := tx.QueryRow(ctx, find, *failed.previous).Scan(&digest, &expired); err != nil {
		return uuid.Nil, fmt.Errorf("read release: %w", err)
	}

	if expired {
		return uuid.Nil, fault.Conflict("release_expired", "Retention no longer keeps the previous release's assets.")
	}

	id, err := uuid.NewV7()

	if err != nil {
		return uuid.Nil, fmt.Errorf("create deployment ID: %w", err)
	}

	err = handler.insertDeployment(ctx, tx, owner, draft{
		id:      id,
		kind:    generated.DeploymentKindRelease,
		release: *failed.previous,
		digest:  digest,
		author:  failed.author,
		origin:  &failed.id,
		live:    failed.live,
		hooks:   failed.hooks,
		// Whatever decided about the failed deployment still holds, so live application does not try it again.
		revision: &failed.revision,
	})

	if err != nil {
		return uuid.Nil, err
	}

	return id, handler.StartDeployment(ctx, tx, owner.workspace, id)
}
