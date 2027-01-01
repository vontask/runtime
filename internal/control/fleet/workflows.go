package fleet

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// QueueInstanceCommand queues a start, stop, or restart operation through the ordinary command path and returns
// its ID. A repeated key returns the operation created first. The principal in the context is the one recorded and
// authorised.
func (handler *Handler) QueueInstanceCommand(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	action string,
	key *string,
) (uuid.UUID, error) {
	command := generated.InstanceCommandAction(action)

	if !command.Valid() {
		return uuid.Nil, fault.Invalid("A power action must be start, stop, or restart.")
	}

	var id uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		operation, err := handler.queueCommand(ctx, tx, workspace, instance, command, nil, key)

		if err != nil {
			return err
		}

		id = operation.ID

		return nil
	})

	return id, err
}

// CreateDeployment records an ordinary deployment of a release through the governance gate and returns its ID. A
// repeated key returns the deployment created first. The principal in the context is its author.
func (handler *Handler) DeployRelease(
	ctx context.Context,
	workspace uuid.UUID,
	release uuid.UUID,
	key *string,
) (uuid.UUID, error) {
	var id, target uuid.UUID

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		created, owner, err := handler.createDeployment(ctx, tx, workspace, release, deploymentChoice{}, key)

		if err != nil {
			return err
		}

		id = created
		target = owner

		return nil
	})

	if err != nil {
		return uuid.Nil, err
	}

	if target != uuid.Nil {
		handler.settleTarget(ctx, target)
	}

	if id == uuid.Nil {
		return uuid.Nil, fmt.Errorf("create deployment returned no ID")
	}

	return id, nil
}

// DeployCreated deploys a release that the caller creates in the same transaction, so that a refused deployment leaves
// no release behind. The key identifies the deployment as it does when a release is deployed on its own.
func (handler *Handler) DeployCreated(
	ctx context.Context,
	workspace uuid.UUID,
	body generated.ReleaseDeploymentCreate,
	key *string,
	create func(context.Context, pgx.Tx) (uuid.UUID, error),
) (generated.Deployment, error) {
	var id, target uuid.UUID

	choice := deploymentChoice{live: body.Live != nil && *body.Live, hooks: body.ChangeHooks}

	if choice.hooks != nil && !choice.hooks.Valid() {
		return generated.Deployment{}, fault.Invalid("changeHooks must be skip, automatic, or deferred.")
	}

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		release, err := create(ctx, tx)

		if err != nil {
			return err
		}

		id, target, err = handler.createDeployment(ctx, tx, workspace, release, choice, key)

		return err
	})

	if err != nil {
		return generated.Deployment{}, err
	}

	if target != uuid.Nil {
		handler.settleTarget(ctx, target)
	}

	return handler.readDeployment(ctx, workspace, id)
}
