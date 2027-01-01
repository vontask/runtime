package fleet

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/protocol"
)

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// recognised lists the codes that may enter the audit log. An agent could otherwise put any text there.
var recognised = map[string]bool{
	"abandoned":            true,
	"adoption_required":    true,
	"agent_revoked":        true,
	"approval_required":    true,
	"attempts_exhausted":   true,
	"cancelled":            true,
	"change_hook_failed":   true,
	"deployment_stopped":   true,
	"drain_failed":         true,
	"evidence_unavailable": true,
	"hook_failed":          true,
	"hook_interrupted":     true,
	"hook_refused":         true,
	"hook_timed_out":       true,
	"install_failed":       true,
	"insufficient_space":   true,
	"instance_damaged":     true,
	"instance_present":     true,
	"instance_removed":     true,
	"instance_running":     true,
	"internal":             true,
	"source_changed":       true,
	"source_refused":       true,
	"source_missing":       true,
	"tree_invalid":         true,
	"data_occupied":        true,
	"owner_unassignable":   true,
	"owner_unknown":        true,
	"import_completed":     true,
	"instance_importing":   true,
	"instance_moving":      true,
	"interrupted":          true,
	"invalid_release":      true,
	"lease_expired":        true,
	"lease_lost":           true,
	"limit_exceeded":       true,
	"networks_exhausted":   true,
	"not_deployed":         true,
	"not_running":          true,
	"outcome_unknown":      true,
	"path_obstructed":      true,
	"digest_mismatch":      true,
	"archive_invalid":      true,
	"path_invalid":         true,
	"backup_missing":       true,
	"placement_superseded": true,
	"preparation_failed":   true,
	"promotion_failed":     true,
	"port_conflict":        true,
	"procedure_timed_out":  true,
	"provider_failed":      true,
	"ports_exhausted":      true,
	"restore_failed":       true,
	"settings_failed":      true,
	"start_failed":         true,
	"superseded":           true,
	"unsupported":          true,
	"upgrade_failed":       true,
	"validation_failed":    true,
	"variable_undefined":   true,
	"volume_missing":       true,
	"volume_occupied":      true,
}

// ending is a finished operation as its audit record describes it. The operation's message is left out, because it may
// quote an application or a provider.
type ending struct {
	workspace uuid.UUID

	application uuid.UUID

	environment uuid.UUID

	instance uuid.UUID

	agent uuid.UUID

	deployment *uuid.UUID

	release *uuid.UUID

	kind protocol.Kind

	// detached is true for an erasure of data that a relocation left on a former agent.
	detached bool

	// author asked for the operation. The principal in the context is whoever ended it.
	author access.Principal
}

func recordOperation(ctx context.Context, tx pgx.Tx, operation uuid.UUID, ended outcome, about ending) error {
	record := audit.Record{
		Workspace:   about.workspace,
		Action:      "operation.finished",
		Kind:        "operation",
		Resource:    operation,
		Scope:       about.application,
		Environment: &about.environment,
		Outcome:     translateStatus(ended.status),
		Code:        checkCode(ended.code),
		Operation:   operation,
		Details: map[string]any{
			"status":       ended.status,
			"kind":         about.kind,
			"instanceId":   about.instance,
			"agentId":      about.agent,
			"deploymentId": about.deployment,
			"rolledBack":   ended.restored,
			"requestedBy":  describeActor(about.author),
		},
	}

	if about.release != nil {
		record.Release = *about.release
	}

	return audit.Write(ctx, tx, record)
}

func recordRollout(
	ctx context.Context,
	tx pgx.Tx,
	owner *target,
	ended *rollout,
	status protocol.Status,
	code string,
) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace:   owner.workspace,
		Action:      "deployment.finished",
		Kind:        "deployment",
		Resource:    ended.id,
		Scope:       owner.application,
		Environment: &owner.environment,
		Outcome:     translateStatus(status),
		Code:        code,
		Release:     ended.release,
		Details: map[string]any{
			"status": status, "kind": ended.kind, "requestedBy": describeActor(ended.author),
		},
	})
}

// record describes a change the reconciler made to one instance.
func (pass *pass) record(ctx context.Context, action string, instance uuid.UUID, details map[string]any) error {
	pass.changed = true

	return audit.Write(ctx, pass.tx, audit.Record{
		Workspace:   pass.target.workspace,
		Action:      action,
		Kind:        "instance",
		Resource:    instance,
		Scope:       pass.target.application,
		Environment: &pass.target.environment,
		Details:     details,
	})
}

// recordRevocation keeps the last evidence received, because nothing more will be accepted from the agent.
func recordRevocation(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agent uuid.UUID, name string) error {
	const statement = `
		SELECT jsonb_build_object('journalId', journal_id, 'sequence', sequence, 'receivedAt', received_at)
		FROM agent_journals WHERE agent_id = $1 ORDER BY received_at DESC, created_at DESC LIMIT 1`

	var evidence map[string]any

	if err := tx.QueryRow(ctx, statement, agent).Scan(&evidence); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read last evidence: %w", err)
	}

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "agent.revoked",
		Kind:      "agent",
		Resource:  agent,
		Details:   map[string]any{"name": name, "lastEvidence": evidence},
	})
}

// translateStatus records a cancelled outcome as a failure, because the audit log has no third one. Its code and status
// tell them apart.
func translateStatus(status protocol.Status) audit.Outcome {
	if status == protocol.StatusSucceeded {
		return audit.Succeeded
	}

	return audit.Failed
}

func describeActor(principal access.Principal) map[string]any {
	return map[string]any{"kind": principal.Kind, "id": principal.Identifier(), "name": principal.Name}
}

func checkCode(code string) string {
	if code == "" || recognised[code] {
		return code
	}

	return "unrecognised"
}

// cleanCode keeps an agent's code for the operation itself when it has the documented form.
func cleanCode(code string) string {
	if code == "" || codePattern.MatchString(code) {
		return code
	}

	return "unrecognised"
}
