package command

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

const toleratedOutages = 10

// errUnfinished tells poll to keep waiting.
var errUnfinished = errors.New("unfinished")

// poll calls check until it stops returning errUnfinished, riding out brief server outages.
func (cli *console) poll(ctx context.Context, check func() error) error {
	delay := cli.streams.Interval

	outages := 0

	for {
		err := check()

		switch {
		case err == nil:
			return nil
		case errors.Is(err, errUnfinished):
			outages = 0
		case ctx.Err() != nil:
			return ctx.Err()
		case cli.classify(err).exit == exitUnavailable && outages < toleratedOutages:
			outages++
		default:
			return err
		}

		if err := pause(ctx, delay); err != nil {
			return err
		}

		delay = min(delay*3/2, cli.streams.Interval*5)
	}
}

// follow waits for a deployment, prints it, and fails unless it succeeded.
func (cli *console) follow(ctx context.Context, space, deployment uuid.UUID) error {
	var last record[client.Deployment]
	var reported string

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.Deployment](cli.api.GetDeployment(ctx, space, deployment))

		if err != nil {
			return err
		}

		last = current

		value := current.value

		line := fmt.Sprintf("Deployment %s: %d of %d succeeded, %d failed.",
			value.State, value.Progress.Succeeded, value.Progress.Total, value.Progress.Failed)

		if line != reported {
			cli.note("%s", line)

			reported = line
		}

		switch value.State {
		case client.DeploymentStatePending, client.DeploymentStateRunning:
			return errUnfinished
		default:
			return nil
		}
	})

	if err != nil {
		return err
	}

	if err := show(cli, deployments, last); err != nil {
		return err
	}

	if last.value.State == client.DeploymentStateSucceeded {
		return nil
	}

	if last.value.State == client.DeploymentStateAwaitingApproval {
		message := fmt.Sprintf("Deployment %s waits for approval and has not started.", deployment)

		return &failure{Code: "approval_required", Message: message, exit: exitFailed}
	}

	message := fmt.Sprintf("Deployment %s %s. %s", deployment, last.value.State, optional(last.value.Message))

	return &failure{Code: "deployment_failed", Message: message, exit: exitFailed}
}

// watch waits for an operation, prints its events as they arrive, and fails unless it succeeded.
func (cli *console) watch(ctx context.Context, space, operation uuid.UUID) error {
	var last record[client.Operation]
	var reported string

	seen := map[[2]int]bool{}

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.Operation](cli.api.GetOperation(ctx, space, operation))

		if err != nil {
			return err
		}

		last = current

		value := current.value

		if state := string(value.State); state != reported {
			cli.note("Operation %s.", state)

			reported = state
		}

		if value.Events != nil {
			for _, event := range *value.Events {
				identity := [2]int{event.Attempt, event.Sequence}

				if !seen[identity] {
					seen[identity] = true

					cli.note("%s", describeEvent(event))
				}
			}
		}

		switch value.State {
		case client.OperationStateQueued, client.OperationStateLeased:
			return errUnfinished
		default:
			return nil
		}
	})

	if err != nil {
		return err
	}

	if err := show(cli, operationDetail, last); err != nil {
		return err
	}

	if last.value.State == client.OperationStateSucceeded {
		return nil
	}

	value := last.value

	code, detail := optional(value.Code), optional(value.Message)

	message := fmt.Sprintf("Operation %s %s. %s %s", operation, value.State, code, detail)

	return &failure{Code: "operation_failed", Message: message, exit: exitFailed}
}

// describeEvent names the source of an event, including the procedure that produced it.
func describeEvent(event client.OperationEvent) string {
	if event.Procedure != nil {
		label := fmt.Sprintf("%s procedure %s", event.Procedure.Name, event.Procedure.Phase)

		if code := optional(event.Procedure.Code); code != "" {
			label += " (" + code + ")"
		}

		return label + ": " + event.Message
	}

	return fmt.Sprintf("%s: %s", event.Stage, event.Message)
}
