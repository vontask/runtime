package extensions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func loadApproval(
	ctx context.Context, source database.Source, workspace uuid.UUID, activationID uuid.UUID, approvalID uuid.UUID,
) (approvalRecord, error) {
	const query = `SELECT id, workspace_id, activation_id, kind, value, state, requested_version_id,
		requested_at, decided_by_kind, decided_by_id, decided_by_name, decided_at, reason
		FROM extension_approvals
		WHERE workspace_id = $1 AND activation_id = $2 AND id = $3`

	var record approvalRecord

	err := source.QueryRow(ctx, query, workspace, activationID, approvalID).Scan(
		&record.ID, &record.WorkspaceID, &record.ActivationID, &record.Kind, &record.Value, &record.State,
		&record.RequestedVersionID, &record.RequestedAt, &record.DecidedByKind, &record.DecidedByID,
		&record.DecidedByName, &record.DecidedAt, &record.Reason,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return approvalRecord{}, fault.Missing("approval")
	}

	if err != nil {
		return approvalRecord{}, fmt.Errorf("read approval: %w", err)
	}

	return record, nil
}

// ListExtensionApprovals lists every request of an activation with its decision state.
func (handler *Handler) ListExtensionApprovals(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	items := make([]generated.ExtensionApproval, 0)

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationRead(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		approvals, err := loadApprovals(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		for _, approval := range approvals {
			item, err := describeApproval(ctx, tx, approval)

			if err != nil {
				return err
			}

			items = append(items, item)
		}

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ExtensionApprovalList{Items: items})
}

// DecideExtensionApproval approves, rejects, or withdraws one request as a person.
func (handler *Handler) DecideExtensionApproval(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	activationID openapi_types.UUID,
	approvalID openapi_types.UUID,
) {
	ctx := r.Context()
	var body generated.ExtensionApprovalDecision

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	lifecycleEvent := ""

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		principal := access.Current(ctx)

		if principal.Kind != access.KindUser {
			return fault.Forbidden("Only a person can decide an approval.")
		}

		if err := handler.checkRevision(record, body.Revision); err != nil {
			return err
		}

		approval, err := loadApproval(ctx, tx, workspaceID, activationID, approvalID)

		if err != nil {
			return err
		}

		decision := string(body.Decision)
		content := map[string]any{
			"approvalId": approval.ID, "kind": approval.Kind, "value": approval.Value, "decision": decision,
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.approval.decided", content); err != nil {
			return err
		}

		switch body.Decision {
		case generated.Approve:
			if approval.State != "pending" {
				return fault.Conflict("approval_decided", "This request has already been decided.")
			}

			if approval.Kind == "permission" {
				if err := requireApproverPermission(ctx, tx, workspaceID, record, approval.Value); err != nil {
					return err
				}
			}

			if err := decideRow(ctx, tx, approval.ID, "approved", string(body.Decision), principal, body.Reason); err != nil {
				return err
			}

			state, err := handler.settleApprovedActivation(ctx, tx, record)

			if err != nil {
				return err
			}

			if state == "active" {
				lifecycleEvent = "activate"
			}

			updated, err := loadActivation(ctx, tx, workspaceID, activationID)

			if err != nil {
				return err
			}

			if state != "" && state != updated.State {
				updated, err = loadActivation(ctx, tx, workspaceID, activationID)

				if err != nil {
					return err
				}
			}

			return writeActivationAudit(ctx, tx, updated, "extension.approval.decided", map[string]any{
				"approvalId": approval.ID, "kind": approval.Kind, "value": approval.Value,
				"decision": decision, "state": updated.State, "packageId": updated.PackageID,
			})
		case generated.Reject:
			if approval.State != "pending" {
				return fault.Conflict("approval_decided", "This request has already been decided.")
			}

			if err := decideRow(ctx, tx, approval.ID, "rejected", decision, principal, body.Reason); err != nil {
				return err
			}

			switch record.State {
			case "pending_approval":
				if _, err := tx.Exec(
					ctx, "DELETE FROM extension_activations WHERE workspace_id = $1 AND id = $2",
					workspaceID, activationID,
				); err != nil {
					return fmt.Errorf("delete rejected activation: %w", err)
				}

				return writeActivationAudit(ctx, tx, record, "extension.approval.decided", map[string]any{
					"approvalId": approval.ID, "kind": approval.Kind, "value": approval.Value,
					"decision": decision, "deleted": true, "packageId": record.PackageID,
				})
			case "update_pending":
				if _, err := tx.Exec(ctx, `DELETE FROM extension_approvals
					WHERE workspace_id = $1 AND activation_id = $2 AND state = 'pending' AND id <> $3`,
					workspaceID, activationID, approval.ID); err != nil {
					return fmt.Errorf("cancel pending approvals: %w", err)
				}

				const cancel = `UPDATE extension_activations
					SET state = 'active', pending_version_id = NULL, revision = revision + 1, updated_at = now()
					WHERE id = $1`

				if _, err := tx.Exec(ctx, cancel, activationID); err != nil {
					return fmt.Errorf("cancel pending update: %w", err)
				}

				updated, err := loadActivation(ctx, tx, workspaceID, activationID)

				if err != nil {
					return err
				}

				return writeActivationAudit(ctx, tx, updated, "extension.approval.decided", map[string]any{
					"approvalId": approval.ID, "kind": approval.Kind, "value": approval.Value,
					"decision": decision, "state": updated.State, "pendingVersion": nil,
				})
			default:
				return fault.Conflict("approval_decided", "This request is not waiting for activation.")
			}
		case generated.Withdraw:
			if approval.State != "approved" {
				return fault.Conflict("approval_not_granted", "Only an approved request can be withdrawn.")
			}

			if err := decideRow(ctx, tx, approval.ID, "withdrawn", decision, principal, body.Reason); err != nil {
				return err
			}

			if err := bumpActivationRevision(ctx, tx, activationID); err != nil {
				return err
			}

			updated, err := loadActivation(ctx, tx, workspaceID, activationID)

			if err != nil {
				return err
			}

			return writeActivationAudit(ctx, tx, updated, "extension.approval.decided", map[string]any{
				"approvalId": approval.ID, "kind": approval.Kind, "value": approval.Value,
				"decision": decision, "state": updated.State, "packageId": updated.PackageID,
			})
		default:
			return fault.Invalid("Choose approve, reject, or withdraw.")
		}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notifyLifecycle(ctx, workspaceID, activationID, lifecycleEvent)
	w.WriteHeader(http.StatusNoContent)
}

func requireApproverPermission(
	ctx context.Context, source database.Source, workspace uuid.UUID, record activationRecord, permission string,
) error {
	held, err := access.Held(ctx, source, access.Request{
		Workspace: workspace, Scope: record.ScopeID,
	})

	if err != nil {
		return err
	}

	if !slices.Contains(held, access.Permission(permission)) {
		return fault.Forbidden(
			"You cannot approve the " + permission + " permission because you do not hold it here.",
		)
	}

	return nil
}

func decideRow(
	ctx context.Context,
	tx pgx.Tx,
	approvalID uuid.UUID,
	state string,
	_ string,
	principal access.Principal,
	reason *string,
) error {
	const update = `UPDATE extension_approvals
		SET state = $2, decided_by_kind = $3, decided_by_id = $4, decided_by_name = $5, decided_at = now(),
			reason = $6
		WHERE id = $1`

	if _, err := tx.Exec(
		ctx, update, approvalID, state, principal.Kind, principal.Identifier(), principal.Name, reason,
	); err != nil {
		return fmt.Errorf("record approval decision: %w", err)
	}

	return nil
}

func pendingApprovalCount(ctx context.Context, source database.Source, workspace uuid.UUID, activationID uuid.UUID) (int, error) {
	var count int

	const query = `SELECT count(*) FROM extension_approvals
		WHERE workspace_id = $1 AND activation_id = $2 AND state = 'pending'`

	if err := source.QueryRow(ctx, query, workspace, activationID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count pending approvals: %w", err)
	}

	return count, nil
}

// settleApprovedActivation acts after one approval was granted. It returns the state that the approval brought about,
// or the empty string when the activation remains waiting.
func (handler *Handler) settleApprovedActivation(
	ctx context.Context, tx pgx.Tx, record activationRecord,
) (string, error) {
	pending, err := pendingApprovalCount(ctx, tx, record.WorkspaceID, record.ID)

	if err != nil {
		return "", err
	}

	switch record.State {
	case "pending_approval":
		if pending > 0 {
			if err := bumpActivationRevision(ctx, tx, record.ID); err != nil {
				return "", err
			}

			return "pending_approval", nil
		}

		version, err := loadVersionRecord(ctx, tx, record.VersionID)

		if err != nil {
			return "", err
		}

		if err := handler.checkDependencies(ctx, tx, record.WorkspaceID, record.ScopeID, &version.Manifest); err != nil {
			return "", err
		}

		const activate = `UPDATE extension_activations
			SET state = 'active', failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
				degraded_reason = NULL, revision = revision + 1, updated_at = now()
			WHERE id = $1`

		if _, err := tx.Exec(ctx, activate, record.ID); err != nil {
			return "", fmt.Errorf("activate approved activation: %w", err)
		}

		if err := recordApprovedVersion(ctx, tx, record, record.VersionID); err != nil {
			return "", err
		}

		return "active", nil
	case "update_pending":
		if record.PendingVersionID == nil {
			return "", fault.Conflict("invalid_state", "The activation has no pending version.")
		}

		if pending > 0 {
			if err := bumpActivationRevision(ctx, tx, record.ID); err != nil {
				return "", err
			}

			return "update_pending", nil
		}

		current, err := loadVersionRecord(ctx, tx, record.VersionID)

		if err != nil {
			return "", err
		}

		target, err := loadVersionRecord(ctx, tx, *record.PendingVersionID)

		if err != nil {
			return "", err
		}

		if err := handler.checkDependencies(ctx, tx, record.WorkspaceID, record.ScopeID, &target.Manifest); err != nil {
			return "", err
		}

		if err := switchActivationVersion(ctx, tx, record, current, target, "active"); err != nil {
			return "", err
		}

		return "active", nil
	default:
		return "", fault.Conflict("invalid_state", "The activation is not waiting for this approval.")
	}
}
