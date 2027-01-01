package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/workflows"
)

// workflowPollInterval is how often a waiting workflow step reads the state of its operation or deployment.
const workflowPollInterval = 250 * time.Millisecond

// workflowActions connects workflow steps to the ordinary operation, command, deployment, and backup paths.
type workflowActions struct {
	fleet *fleet.Handler

	commands workflows.Commander

	backups workflows.BackupAction

	pool *pgxpool.Pool
}

func (actions *workflowActions) Power(ctx context.Context, request workflows.PowerRequest) (workflows.Work, error) {
	key := request.Key
	id, err := actions.fleet.QueueInstanceCommand(ctx, request.Workspace, request.Instance, request.Action, &key)

	if err != nil {
		return nil, err
	}

	return &operationWork{pool: actions.pool, workspace: request.Workspace, id: id}, nil
}

func (actions *workflowActions) Command(ctx context.Context, request workflows.CommandRequest) error {
	return actions.commands.SendCommand(ctx, request.Workspace, request.Instance, request.Line)
}

func (actions *workflowActions) Backup(ctx context.Context, request workflows.BackupRequest) (workflows.Work, error) {
	if actions.backups == nil {
		return nil, fault.Unprocessable(
			"backup_unavailable", "Backup steps need the backups capability, which this server does not have yet.",
		)
	}

	return actions.backups.Backup(ctx, request)
}

func (actions *workflowActions) Deploy(ctx context.Context, request workflows.DeployRequest) (workflows.Work, error) {
	key := request.Key
	id, err := actions.fleet.DeployRelease(ctx, request.Workspace, request.Release, &key)

	if err != nil {
		return nil, err
	}

	return &deploymentWork{pool: actions.pool, workspace: request.Workspace, id: id}, nil
}

// operationWork waits for an ordinary operation to reach a terminal state.
type operationWork struct {
	pool *pgxpool.Pool

	workspace uuid.UUID

	id uuid.UUID
}

func (work *operationWork) Reference() uuid.UUID { return work.id }

func (work *operationWork) Wait(ctx context.Context) error {
	ticker := time.NewTicker(workflowPollInterval)
	defer ticker.Stop()

	const statement = `
		SELECT state, coalesce(code, ''), coalesce(message, '') FROM operations
		WHERE workspace_id = $1 AND id = $2`

	for {
		var state, code, message string

		err := work.pool.QueryRow(ctx, statement, work.workspace, work.id).Scan(&state, &code, &message)

		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			return fmt.Errorf("read workflow operation: %w", err)
		}

		switch state {
		case "succeeded":
			return nil
		case "failed", "cancelled":
			if code == "" {
				code = "operation_" + state
			}

			if message == "" {
				message = "The operation " + state + "."
			}

			return fault.New(http.StatusBadGateway, code, message)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// deploymentWork waits for an ordinary deployment to finish. A deployment held for approval fails the step with
// approval_required and stays waiting for a person to start it.
type deploymentWork struct {
	pool *pgxpool.Pool

	workspace uuid.UUID

	id uuid.UUID
}

func (work *deploymentWork) Reference() uuid.UUID { return work.id }

func (work *deploymentWork) Wait(ctx context.Context) error {
	ticker := time.NewTicker(workflowPollInterval)
	defer ticker.Stop()

	const statement = `
		SELECT state, coalesce(message, '') FROM deployments WHERE workspace_id = $1 AND id = $2`

	for {
		var state, message string

		err := work.pool.QueryRow(ctx, statement, work.workspace, work.id).Scan(&state, &message)

		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			return fmt.Errorf("read workflow deployment: %w", err)
		}

		switch state {
		case "succeeded":
			return nil
		case "awaiting_approval":
			return fault.New(
				http.StatusForbidden, "approval_required",
				"The deployment needs approval before it can run. Approve and start it as an ordinary deployment.",
			)
		case "failed", "cancelled":
			if message == "" {
				message = "The deployment " + state + "."
			}

			return fault.New(http.StatusBadGateway, "deployment_"+state, message)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
