package mcp

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/client"
)

type backupInput struct {
	Action    string `json:"action" jsonschema:"create, restore, delete, protect, accept, undo, or delete-replaced"`
	Workspace string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Backup    string `json:"backup,omitempty" jsonschema:"backup ID"`
	Restore   string `json:"restore,omitempty" jsonschema:"restore ID"`
	Reason    string `json:"reason,omitempty" jsonschema:"why a restore is undone, for the audit log"`
	Instance  string `json:"instance,omitempty" jsonschema:"instance ID"`
	Label     string `json:"label,omitempty" jsonschema:"label for a new backup"`
	Protected *bool  `json:"protected,omitempty" jsonschema:"whether protect sets or clears protection"`
	Key       string `json:"idempotencyKey,omitempty" jsonschema:"repeat the same request safely"`
}

type workflowInput struct {
	Action       string `json:"action" jsonschema:"start, cancel, or retry"`
	Workspace    string `json:"workspace,omitempty" jsonschema:"workspace slug or ID"`
	Workflow     string `json:"workflow,omitempty" jsonschema:"workflow ID for start"`
	Run          string `json:"run,omitempty" jsonschema:"workflow run ID for cancel or retry"`
	Key          string `json:"idempotencyKey,omitempty" jsonschema:"repeat the same request safely"`
	BatchSize    *int   `json:"batchSize,omitempty" jsonschema:"instances per batch for start or retry"`
	FailureLimit *int   `json:"failureLimit,omitempty" jsonschema:"failed instances before stopping, for start or retry"`
}

func (link *bridge) operations() {
	register(link, "manage_backup",
		"Create, restore, delete, protect or unprotect, or accept a backup restore. Accepting keeps the "+
			"replaced data until undoUntil. Undo puts it back and keeps the data it displaces; delete-replaced "+
			"deletes what is kept, which cannot be reversed. The server applies the backup permissions, policies, "+
			"auditing, and governance.",
		replaces, choices[backupInput](map[string][]string{
			"action": {"create", "restore", "delete", "protect", "accept", "undo", "delete-replaced"},
		}), bounded(link, link.backup))

	register(link, "manage_workflow",
		"Start a workflow run, cancel or retry a run. The server applies workflow permissions, batching, and "+
			"failure limits.",
		replaces, choices[workflowInput](map[string][]string{
			"action": {"start", "cancel", "retry"},
		}), bounded(link, link.workflow))
}

func finished(kind, state string) bool {
	switch kind {
	case "backup":
		return slices.Contains([]string{"available", "failed"}, state)
	case "restore":
		return slices.Contains([]string{"restored", "accepted", "undone", "failed", "cancelled"}, state)
	case "workflowRun":
		return slices.Contains([]string{"succeeded", "failed", "cancelled", "skipped"}, state)
	default:
		return slices.Contains(settled, state)
	}
}

func (link *bridge) backup(ctx context.Context, input backupInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	switch input.Action {
	case "create":
		instance, err := identifier("instance", input.Instance)

		if err != nil {
			return result, err
		}

		body := client.BackupCreate{InstanceID: instance, Protect: input.Protected}

		if input.Label != "" {
			label := input.Label
			body.Label = &label
		}

		result.Record, err = record(link.api.CreateBackup(ctx, space, body))

		if err == nil {
			result.Next = "Call follow with kind backup and the returned ID. It runs on the instance's agent."
		}

		return result, err
	case "restore":
		id, err := identifier("backup", input.Backup)

		if err != nil {
			return result, err
		}

		body := client.BackupRestoreCreate{}

		if input.Instance != "" {
			instance, err := identifier("instance", input.Instance)

			if err != nil {
				return result, err
			}

			body.InstanceID = &instance
		}

		result.Record, err = record(link.api.RestoreBackup(ctx, space, id, body))

		if err == nil {
			result.Next = "Call follow with kind restore and the returned ID."
		}

		return result, err
	case "delete":
		id, err := identifier("backup", input.Backup)

		if err != nil {
			return result, err
		}

		if _, err := receive(link.api.DeleteBackup(ctx, space, id)); err != nil {
			return result, err
		}

		result.Record = map[string]any{"deleted": true, "id": id.String()}

		return result, nil
	case "protect":
		if input.Protected == nil {
			return result, invalid("Say whether protect sets or clears protection.")
		}

		id, err := identifier("backup", input.Backup)

		if err != nil {
			return result, err
		}

		result.Record, err = record(link.api.ProtectBackup(
			ctx, space, id, client.BackupProtection{Protected: *input.Protected},
		))

		return result, err
	case "accept":
		id, err := identifier("restore", input.Restore)

		if err != nil {
			return result, err
		}

		result.Record, err = record(link.api.AcceptRestore(ctx, space, id))

		if err == nil {
			result.Next = "The replaced data is kept until undoUntil. Action undo puts it back until then."
		}

		return result, err
	case "undo", "delete-replaced":
		return link.reverse(ctx, space, input)
	default:
		return result, invalid("The backup action is one of create, restore, delete, protect, accept, undo, or delete-replaced.")
	}
}

func (link *bridge) workflow(ctx context.Context, input workflowInput) (report, error) {
	result := report{Record: map[string]any{}, Notice: notice}

	space, err := link.workspace(ctx, input.Workspace)

	if err != nil {
		return result, err
	}

	key := input.Key

	if key == "" {
		key = uuid.NewString()
	}

	body := client.WorkflowRunCreate{BatchSize: input.BatchSize, FailureLimit: input.FailureLimit}

	switch input.Action {
	case "start":
		id, err := identifier("workflow", input.Workflow)

		if err != nil {
			return result, err
		}

		params := &client.CreateWorkflowRunParams{IdempotencyKey: &key}

		result.Related = map[string]any{"idempotencyKey": key}
		result.Record, err = record(link.api.CreateWorkflowRun(ctx, space, id, params, body))

		if err == nil {
			result.Next = "Call follow with kind workflowRun and the returned ID."
		}

		return result, err
	case "cancel":
		id, err := identifier("workflowRun", input.Run)

		if err != nil {
			return result, err
		}

		result.Record, err = record(link.api.CancelWorkflowRun(ctx, space, id))
		result.Next = "Call follow with kind workflowRun to wait for the cancellation."

		if err != nil {
			result.Next = ""
		}

		return result, err
	case "retry":
		id, err := identifier("workflowRun", input.Run)

		if err != nil {
			return result, err
		}

		params := &client.RetryWorkflowRunParams{IdempotencyKey: &key}

		result.Related = map[string]any{"idempotencyKey": key}
		result.Record, err = record(link.api.RetryWorkflowRun(ctx, space, id, params, body))

		if err == nil {
			result.Next = "Call follow with kind workflowRun and the returned ID."
		}

		return result, err
	default:
		return result, invalid("The workflow action is one of start, cancel, or retry.")
	}
}
