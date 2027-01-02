package extensions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
)

type activationPosition struct {
	CreatedAt time.Time `json:"at"`
	ID        uuid.UUID `json:"id"`
}

// ListAvailablePlugins lists installed compatible plugins a workspace manager can activate.
func (handler *Handler) ListAvailablePlugins(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()

	items, err := handler.listAvailable(ctx, handler.pool, workspaceID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.ExtensionAvailablePluginList{Items: items})
}

func (handler *Handler) ensureScope(ctx context.Context, source database.Source, workspace uuid.UUID, scopeID *uuid.UUID) (uuid.UUID, error) {
	if scopeID == nil {
		var root uuid.UUID

		err := source.QueryRow(ctx, "SELECT root_scope_id FROM workspaces WHERE id = $1", workspace).Scan(&root)

		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, fault.Missing("workspace")
		}

		if err != nil {
			return uuid.Nil, fmt.Errorf("read workspace root: %w", err)
		}

		return root, nil
	}

	var archived bool

	err := source.QueryRow(
		ctx,
		"SELECT archived_at IS NOT NULL FROM scopes WHERE workspace_id = $1 AND id = $2",
		workspace, *scopeID,
	).Scan(&archived)

	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fault.Missing("scope")
	}

	if err != nil {
		return uuid.Nil, fmt.Errorf("read scope: %w", err)
	}

	if archived {
		return uuid.Nil, fault.Conflict("scope_archived", "The application, group, or workspace is archived and cannot receive an activation.")
	}

	return *scopeID, nil
}

// ListExtensionActivations lists activations, or the running activations that apply at a scope or instance.
func (handler *Handler) ListExtensionActivations(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, params generated.ListExtensionActivationsParams,
) {
	ctx := r.Context()
	limit := httpapi.Limit((*int)(params.Limit))

	if params.ScopeID != nil || params.InstanceID != nil {
		handler.listEffectiveActivations(w, r, workspaceID, params, limit)

		return
	}

	after, err := httpapi.Position[activationPosition]((*string)(params.Cursor))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var afterAt *time.Time
	var afterID *uuid.UUID

	if after != nil {
		afterAt = &after.CreatedAt
		afterID = &after.ID
	}

	var result generated.ExtensionActivationPage

	err = database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspaceID, Permission: access.ConfigRead,
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE extension_activations
			SET state = 'active', failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
				degraded_reason = NULL, updated_at = now()
			WHERE workspace_id = $1 AND state = 'degraded' AND circuit_until IS NOT NULL AND circuit_until <= now()`,
			workspaceID); err != nil {
			return fmt.Errorf("settle expired circuits: %w", err)
		}

		clause := access.ScopedClause(ctx, "a.scope_id", "NULL::uuid", 4)

		query := `SELECT ` + activationAliasedColumns + ` FROM extension_activations a
			WHERE a.workspace_id = $1
				AND ($2::timestamptz IS NULL OR (a.created_at, a.id) < ($2::timestamptz, $3::uuid))
				AND ` + clause + `
			ORDER BY a.created_at DESC, a.id DESC LIMIT $6`

		rows, err := tx.Query(
			ctx, query, workspaceID, afterAt, afterID, access.Subject(ctx),
			access.Roles(access.ConfigRead), limit+1,
		)

		if err != nil {
			return fmt.Errorf("read activations: %w", err)
		}

		records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (activationRecord, error) {
			return scanActivation(row)
		})

		if err != nil {
			return fmt.Errorf("read activations: %w", err)
		}

		positions := make([]activationPosition, len(records))

		for index, record := range records {
			positions[index] = activationPosition{CreatedAt: record.CreatedAt, ID: record.ID}
		}

		chosen, next, err := httpapi.Paginate(positions, limit, func(item activationPosition) activationPosition {
			return item
		})

		if err != nil {
			return err
		}

		items := make([]generated.ExtensionActivation, 0, len(chosen))

		for _, position := range chosen {
			for _, record := range records {
				if record.ID != position.ID {
					continue
				}

				item, err := handler.describeActivation(ctx, tx, record)

				if err != nil {
					return err
				}

				items = append(items, item)
			}
		}

		extensionsEnabled, err := handler.extensionsEnabledAt(ctx, tx)

		if err != nil {
			return err
		}

		result = generated.ExtensionActivationPage{
			Items: items, NextCursor: next, ExtensionsEnabled: extensionsEnabled,
		}

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

func (handler *Handler) listEffectiveActivations(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListExtensionActivationsParams,
	limit int,
) {
	ctx := r.Context()
	var result generated.ExtensionActivationPage

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		target := uuid.Nil

		if params.InstanceID != nil {
			const findInstance = `SELECT application_id FROM instances WHERE workspace_id = $1 AND id = $2`

			if err := tx.QueryRow(ctx, findInstance, workspaceID, *params.InstanceID).Scan(&target); errors.Is(err, pgx.ErrNoRows) {
				return fault.Missing("instance")
			} else if err != nil {
				return fmt.Errorf("read instance: %w", err)
			}
		} else {
			target = *params.ScopeID
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspaceID, Permission: access.ConfigRead, Scope: target,
		}); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE extension_activations
			SET state = 'active', failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
				degraded_reason = NULL, updated_at = now()
			WHERE workspace_id = $1 AND state = 'degraded' AND circuit_until IS NOT NULL AND circuit_until <= now()`,
			workspaceID); err != nil {
			return fmt.Errorf("settle expired circuits: %w", err)
		}

		query := `SELECT ` + activationAliasedColumns + `, array_position(s.lineage, a.scope_id) AS depth
			FROM extension_activations a
			JOIN scopes s ON s.workspace_id = a.workspace_id AND s.id = $2
			WHERE a.workspace_id = $1 AND a.scope_id = ANY (s.lineage)
			ORDER BY array_position(s.lineage, a.scope_id) DESC, a.id`

		rows, err := tx.Query(ctx, query, workspaceID, target)

		if err != nil {
			return fmt.Errorf("read effective activations: %w", err)
		}

		records := make([]activationRecord, 0)

		for rows.Next() {
			var record activationRecord
			var settings []byte
			var depth int

			if err := rows.Scan(
				&record.ID, &record.WorkspaceID, &record.ScopeID, &record.PackageID, &record.VersionID,
				&record.PreviousVersionID, &record.PendingVersionID, &record.State, &settings, &record.Revision,
				&record.FailureCount, &record.FailureWindowAt, &record.CircuitUntil, &record.DegradedReason,
				&record.CreatedByKind, &record.CreatedByID, &record.CreatedByName, &record.CreatedAt,
				&record.UpdatedAt, &depth,
			); err != nil {
				rows.Close()

				return fmt.Errorf("read effective activations: %w", err)
			}

			record.Settings = settings
			records = append(records, record)
		}

		if err := rows.Err(); err != nil {
			rows.Close()

			return fmt.Errorf("read effective activations: %w", err)
		}

		rows.Close()

		// Rows are ordered from the most specific scope to the least specific one for each package.
		seen := map[string]bool{}
		chosen := make([]activationRecord, 0)

		for _, record := range records {
			if seen[record.PackageID] {
				continue
			}

			seen[record.PackageID] = true

			if !runningState(record.State) {
				continue
			}

			chosen = append(chosen, record)
		}

		sort.Slice(chosen, func(first, second int) bool {
			return chosen[first].PackageID < chosen[second].PackageID
		})

		positions := make([]string, len(chosen))

		for index, record := range chosen {
			positions[index] = record.PackageID
		}

		selected, next, err := httpapi.Paginate(positions, limit, func(item string) string { return item })

		if err != nil {
			return err
		}

		items := make([]generated.ExtensionActivation, 0, len(selected))

		for _, packageID := range selected {
			for _, record := range chosen {
				if record.PackageID != packageID {
					continue
				}

				item, err := handler.describeActivation(ctx, tx, record)

				if err != nil {
					return err
				}

				items = append(items, item)
			}
		}

		extensionsEnabled, err := handler.extensionsEnabledAt(ctx, tx)

		if err != nil {
			return err
		}

		result = generated.ExtensionActivationPage{
			Items: items, NextCursor: next, ExtensionsEnabled: extensionsEnabled,
		}

		return nil
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// CreateExtensionActivation places an installed plugin in the workspace at a chosen scope.
func (handler *Handler) CreateExtensionActivation(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID,
) {
	ctx := r.Context()
	var body generated.ExtensionActivationCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.ExtensionActivation
	active := false

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		scopeID, err := handler.ensureScope(ctx, tx, workspaceID, body.ScopeID)

		if err != nil {
			return err
		}

		if err := access.Require(ctx, tx, access.Request{
			Workspace: workspaceID, Permission: access.ScopeManage, Scope: scopeID,
		}); err != nil {
			return err
		}

		if err := access.RefuseArchived(ctx, tx, workspaceID, scopeID); err != nil {
			return err
		}

		var kind string

		err = tx.QueryRow(ctx, "SELECT kind FROM extension_packages WHERE id = $1", body.PackageID).Scan(&kind)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("package")
		}

		if err != nil {
			return fmt.Errorf("read package: %w", err)
		}

		if kind != "plugin" {
			return fault.Conflict("not_a_plugin", body.PackageID+" is not a plugin package.")
		}

		var existing uuid.UUID

		const findExisting = `SELECT id FROM extension_activations
			WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3`

		if err := tx.QueryRow(ctx, findExisting, workspaceID, body.PackageID, scopeID).Scan(&existing); err == nil {
			return fault.Conflict(
				"activation_exists", "This plugin is already activated at that application, group, or workspace.",
			).Detailed(map[string]any{"activationId": existing})
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read activation: %w", err)
		}

		version, err := handler.resolveVersion(ctx, tx, body.PackageID, body.Version)

		if err != nil {
			return err
		}

		if err := handler.checkDependencies(ctx, tx, workspaceID, scopeID, &version.Manifest); err != nil {
			return err
		}

		activationID := uuid.New()
		record := activationRecord{
			ID: activationID, WorkspaceID: workspaceID, ScopeID: scopeID, PackageID: body.PackageID,
			VersionID: version.ID, Revision: 1,
		}
		blockers, err := handler.dependantBlockers(ctx, tx, workspaceID, record, &version)

		if err != nil {
			return err
		}

		if len(blockers) > 0 {
			return fault.New(http.StatusConflict, "dependency_conflict", dependantMessage(blockers)).
				Detailed(map[string]any{"dependants": blockers})
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.activation.requested", map[string]any{
			"packageId": body.PackageID, "version": version.Version, "scopeId": scopeID,
		}); err != nil {
			return err
		}

		requests := requestedApprovals(&version.Manifest)
		state := "pending_approval"

		if len(requests) == 0 {
			state = "active"
		}

		author := access.Current(ctx)

		const insert = `INSERT INTO extension_activations (id, workspace_id, scope_id, package_id, version_id,
			state, settings, revision, created_by_kind, created_by_id, created_by_name)
			VALUES ($1, $2, $3, $4, $5, $6, '{}', 1, $7, $8, $9)`

		if _, err := tx.Exec(
			ctx, insert, activationID, workspaceID, scopeID, body.PackageID, version.ID, state,
			author.Kind, author.Identifier(), author.Name,
		); err != nil {
			return fmt.Errorf("insert activation: %w", err)
		}

		const insertApproval = `INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value,
			state, requested_version_id)
			VALUES ($1, $2, $3, $4, $5, 'pending', $6)`

		for _, request := range requests {
			if _, err := tx.Exec(
				ctx, insertApproval, uuid.New(), workspaceID, activationID, request.Kind, request.Value, version.ID,
			); err != nil {
				return fmt.Errorf("insert approval: %w", err)
			}
		}

		if state == "active" {
			active = true

			const history = `INSERT INTO extension_activation_versions (workspace_id, activation_id, version_id)
				VALUES ($1, $2, $3)`

			if _, err := tx.Exec(ctx, history, workspaceID, activationID, version.ID); err != nil {
				return fmt.Errorf("record approved activation version: %w", err)
			}
		}

		stored, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := writeActivationAudit(ctx, tx, stored, "extension.activation.requested", map[string]any{
			"packageId": body.PackageID, "version": version.Version, "scopeId": scopeID,
			"state": state, "requests": len(requests),
		}); err != nil {
			return err
		}

		result, err = handler.describeActivation(ctx, tx, stored)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if active {
		handler.notifyLifecycle(ctx, workspaceID, result.ID, "activate")
	}

	httpapi.Respond(w, r, http.StatusCreated, result)
}

// GetExtensionActivation reads one activation.
func (handler *Handler) GetExtensionActivation(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var result generated.ExtensionActivation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationRead(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		record, err = settleExpiredCircuit(ctx, tx, record)

		if err != nil {
			return err
		}

		result, err = handler.describeActivation(ctx, tx, record)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, result)
}

// UpdateExtensionActivation changes activation configuration and settings, and deactivates or reactivates it.
func (handler *Handler) UpdateExtensionActivation(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var body generated.ExtensionActivationUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if body.State == nil && body.Settings == nil {
		httpapi.Fail(w, r, fault.Invalid("Name state or settings to change."))

		return
	}

	var result generated.ExtensionActivation
	lifecycleEvent := ""

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		record, err = settleExpiredCircuit(ctx, tx, record)

		if err != nil {
			return err
		}

		if err := handler.checkRevision(record, body.Revision); err != nil {
			return err
		}

		details := map[string]any{}
		content := map[string]any{}

		if body.Settings != nil {
			keys := sortedKeys(*body.Settings)
			details["settings"] = keys
			content["settings"] = keys
		}

		if body.State != nil {
			details["state"] = string(*body.State)
			content["state"] = string(*body.State)
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.activation.updated", content); err != nil {
			return err
		}

		if body.Settings != nil {
			changed, err := handler.applySettings(ctx, tx, record, *body.Settings)

			if err != nil {
				return err
			}

			details["settings"] = changed
		}

		previousState := record.State

		if body.State != nil {
			version, err := loadVersionRecord(ctx, tx, record.VersionID)

			if err != nil {
				return err
			}

			switch *body.State {
			case generated.ExtensionActivationTargetStateDisabled:
				if previousState != "active" && previousState != "degraded" && previousState != "update_pending" {
					return fault.Conflict(
						"invalid_state", "Only an active, degraded, or updating activation can be deactivated.",
					)
				}

				if runningState(previousState) {
					if err := handler.checkDependantList(ctx, tx, record, nil); err != nil {
						return err
					}
				}

				if previousState == "update_pending" {
					if _, err := tx.Exec(ctx, `DELETE FROM extension_approvals
						WHERE workspace_id = $1 AND activation_id = $2 AND state = 'pending'`,
						workspaceID, activationID); err != nil {
						return fmt.Errorf("cancel pending approvals: %w", err)
					}
				}

				const disable = `UPDATE extension_activations
					SET state = 'disabled', pending_version_id = NULL, failure_count = 0, failure_window_at = NULL,
						circuit_until = NULL, degraded_reason = NULL, revision = revision + 1, updated_at = now()
					WHERE id = $1`

				if _, err := tx.Exec(ctx, disable, activationID); err != nil {
					return fmt.Errorf("disable activation: %w", err)
				}

				lifecycleEvent = "deactivate"
				details["previousState"] = previousState
			case generated.ExtensionActivationTargetStateActive:
				if previousState != "disabled" {
					return fault.Conflict(
						"invalid_state", "Only a disabled activation can be reactivated.",
					)
				}

				if !apiCompatible(&version.Manifest) {
					return apiIncompatibleError(&version.Manifest)
				}

				if err := handler.checkDependencies(ctx, tx, workspaceID, record.ScopeID, &version.Manifest); err != nil {
					return err
				}

				state, err := handler.reconcileApprovals(ctx, tx, record, version)

				if err != nil {
					return err
				}

				const reactivate = `UPDATE extension_activations
					SET state = $2, pending_version_id = NULL, failure_count = 0, failure_window_at = NULL,
						circuit_until = NULL, degraded_reason = NULL, revision = revision + 1, updated_at = now()
					WHERE id = $1`

				if _, err := tx.Exec(ctx, reactivate, activationID, state); err != nil {
					return fmt.Errorf("reactivate activation: %w", err)
				}

				if state == "active" {
					if err := recordApprovedVersion(ctx, tx, record, version.ID); err != nil {
						return err
					}

					lifecycleEvent = "activate"
				}

				details["state"] = state
				details["previousState"] = previousState
			}
		}

		if body.Settings != nil || body.State == nil {
			if body.Settings != nil && body.State == nil {
				const bump = `UPDATE extension_activations
					SET revision = revision + 1, updated_at = now() WHERE id = $1`

				if _, err := tx.Exec(ctx, bump, activationID); err != nil {
					return fmt.Errorf("raise activation revision: %w", err)
				}
			}
		}

		updated, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := writeActivationAudit(ctx, tx, updated, "extension.activation.updated", details); err != nil {
			return err
		}

		result, err = handler.describeActivation(ctx, tx, updated)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notifyLifecycle(ctx, workspaceID, activationID, lifecycleEvent)
	httpapi.Respond(w, r, http.StatusOK, result)
}

// RemoveExtensionActivation removes an activation and optionally its plugin storage.
func (handler *Handler) RemoveExtensionActivation(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	activationID openapi_types.UUID,
	params generated.RemoveExtensionActivationParams,
) {
	ctx := r.Context()
	deleteStorage := params.DeleteStorage != nil && *params.DeleteStorage

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		if err := handler.checkRevision(record, int64(params.Revision)); err != nil {
			return err
		}

		if runningState(record.State) {
			if err := handler.checkDependantList(ctx, tx, record, nil); err != nil {
				return err
			}
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.activation.removed", map[string]any{
			"packageId": record.PackageID, "deleteStorage": deleteStorage,
		}); err != nil {
			return err
		}

		if deleteStorage {
			const erase = `DELETE FROM extension_storage
				WHERE workspace_id = $1 AND package_id = $2 AND scope_id = $3`

			if _, err := tx.Exec(ctx, erase, workspaceID, record.PackageID, record.ScopeID); err != nil {
				return fmt.Errorf("delete activation storage: %w", err)
			}
		}

		if _, err := tx.Exec(ctx, "DELETE FROM extension_activations WHERE id = $1", activationID); err != nil {
			return fmt.Errorf("delete activation: %w", err)
		}

		return writeActivationAudit(ctx, tx, record, "extension.activation.removed", map[string]any{
			"packageId": record.PackageID, "scopeId": record.ScopeID, "deleteStorage": deleteStorage,
			"previousState": record.State,
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// UpdateExtensionActivationVersion switches or requests a newer installed version.
func (handler *Handler) UpdateExtensionActivationVersion(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var body generated.ExtensionActivationVersionUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.ExtensionActivation
	lifecycleEvent := ""

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		record, err = settleExpiredCircuit(ctx, tx, record)

		if err != nil {
			return err
		}

		if err := handler.checkRevision(record, body.Revision); err != nil {
			return err
		}

		if record.State != "active" && record.State != "disabled" {
			return fault.Conflict(
				"invalid_state", "Only an active or disabled activation can change version.",
			)
		}

		current, err := loadVersionRecord(ctx, tx, record.VersionID)

		if err != nil {
			return err
		}

		target, err := handler.resolveVersion(ctx, tx, record.PackageID, body.Version)

		if err != nil {
			return err
		}

		if target.ID == current.ID {
			return fault.Conflict("already_running", "The activation already uses that version.")
		}

		if err := handler.checkDependencies(ctx, tx, workspaceID, record.ScopeID, &target.Manifest); err != nil {
			return err
		}

		blockers, err := handler.dependantBlockers(ctx, tx, workspaceID, record, &target)

		if err != nil {
			return err
		}

		if len(blockers) > 0 {
			return fault.New(http.StatusConflict, "dependency_conflict", dependantMessage(blockers)).
				Detailed(map[string]any{"dependants": blockers})
		}

		approvals, err := loadApprovals(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		approved := map[string]bool{}

		for _, approval := range approvals {
			if approval.State == "approved" {
				approved[approvalKey(approval.Kind, approval.Value)] = true
			}
		}

		requests := requestedApprovals(&target.Manifest)
		needsApproval := false

		for _, request := range requests {
			if !approved[approvalKey(request.Kind, request.Value)] {
				needsApproval = true
			}
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.activation.update_requested", map[string]any{
			"from": current.Version, "to": target.Version, "pending": needsApproval,
		}); err != nil {
			return err
		}

		details := map[string]any{
			"packageId": record.PackageID, "from": current.Version, "to": target.Version,
			"pending": needsApproval,
		}

		if needsApproval {
			if err := ensurePendingApprovals(ctx, tx, workspaceID, activationID, target.ID, requests); err != nil {
				return err
			}

			const pending = `UPDATE extension_activations
				SET pending_version_id = $2, state = 'update_pending', revision = revision + 1, updated_at = now()
				WHERE id = $1`

			if _, err := tx.Exec(ctx, pending, activationID, target.ID); err != nil {
				return fmt.Errorf("request activation update: %w", err)
			}
		} else {
			nextState := "active"

			if record.State == "disabled" {
				nextState = "disabled"
			}

			if err := switchActivationVersion(ctx, tx, record, current, target, nextState); err != nil {
				return err
			}

			if nextState == "active" {
				lifecycleEvent = "activate"
			}
		}

		updated, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := writeActivationAudit(ctx, tx, updated, "extension.activation.update_requested", details); err != nil {
			return err
		}

		result, err = handler.describeActivation(ctx, tx, updated)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notifyLifecycle(ctx, workspaceID, activationID, lifecycleEvent)
	httpapi.Respond(w, r, http.StatusOK, result)
}

func ensurePendingApprovals(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	activationID uuid.UUID,
	versionID uuid.UUID,
	requests []approvalRequest,
) error {
	approvals, err := loadApprovals(ctx, tx, workspace, activationID)

	if err != nil {
		return err
	}

	existing := map[string]approvalRecord{}

	for _, approval := range approvals {
		existing[approvalKey(approval.Kind, approval.Value)] = approval
	}

	const insert = `INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value, state,
		requested_version_id)
		VALUES ($1, $2, $3, $4, $5, 'pending', $6)`

	const refresh = `UPDATE extension_approvals
		SET state = 'pending', requested_version_id = $2, requested_at = now(), decided_by_kind = NULL,
			decided_by_id = NULL, decided_by_name = NULL, decided_at = NULL, reason = NULL
		WHERE id = $1`

	for _, request := range requests {
		current, found := existing[approvalKey(request.Kind, request.Value)]

		if !found {
			if _, err := tx.Exec(
				ctx, insert, uuid.New(), workspace, activationID, request.Kind, request.Value, versionID,
			); err != nil {
				return fmt.Errorf("insert pending approval: %w", err)
			}

			continue
		}

		if current.State == "approved" {
			continue
		}

		if current.State == "pending" && current.RequestedVersionID == versionID {
			continue
		}

		if _, err := tx.Exec(ctx, refresh, current.ID, versionID); err != nil {
			return fmt.Errorf("refresh pending approval: %w", err)
		}
	}

	return nil
}

func switchActivationVersion(
	ctx context.Context,
	tx pgx.Tx,
	record activationRecord,
	current versionRecord,
	target versionRecord,
	nextState string,
) error {
	if err := pruneSettingsForManifest(ctx, tx, record, &target.Manifest); err != nil {
		return err
	}

	if err := refreshNonSecretSettings(ctx, tx, record); err != nil {
		return err
	}

	if err := reconcileApprovalsForVersion(ctx, tx, record, target.ID, &target.Manifest); err != nil {
		return err
	}

	const update = `UPDATE extension_activations
		SET version_id = $2, previous_version_id = $3, pending_version_id = NULL, state = $4,
			failure_count = 0, failure_window_at = NULL, circuit_until = NULL, degraded_reason = NULL,
			revision = revision + 1, updated_at = now()
		WHERE id = $1`

	if _, err := tx.Exec(ctx, update, record.ID, target.ID, current.ID, nextState); err != nil {
		return fmt.Errorf("switch activation version: %w", err)
	}

	return recordApprovedVersion(ctx, tx, record, target.ID)
}

func recordApprovedVersion(ctx context.Context, tx pgx.Tx, record activationRecord, versionID uuid.UUID) error {
	const retire = `UPDATE extension_activation_versions
		SET retired_at = now()
		WHERE workspace_id = $1 AND activation_id = $2 AND retired_at IS NULL AND version_id <> $3`

	if _, err := tx.Exec(ctx, retire, record.WorkspaceID, record.ID, versionID); err != nil {
		return fmt.Errorf("retire activation version: %w", err)
	}

	const upsert = `INSERT INTO extension_activation_versions (workspace_id, activation_id, version_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (activation_id, version_id) DO UPDATE SET retired_at = NULL`

	if _, err := tx.Exec(ctx, upsert, record.WorkspaceID, record.ID, versionID); err != nil {
		return fmt.Errorf("record activation version: %w", err)
	}

	return nil
}

// ReconcileApprovals makes approval rows match the requested values of the running version.
func (handler *Handler) reconcileApprovals(
	ctx context.Context, tx pgx.Tx, record activationRecord, version versionRecord,
) (string, error) {
	requests := requestedApprovals(&version.Manifest)
	approvals, err := loadApprovals(ctx, tx, record.WorkspaceID, record.ID)

	if err != nil {
		return "", err
	}

	existing := map[string]approvalRecord{}

	for _, approval := range approvals {
		existing[approvalKey(approval.Kind, approval.Value)] = approval
	}

	requested := map[string]bool{}
	pending := false

	for _, request := range requests {
		key := approvalKey(request.Kind, request.Value)
		requested[key] = true

		current, found := existing[key]

		if !found {
			pending = true

			const insert = `INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value, state,
				requested_version_id)
				VALUES ($1, $2, $3, $4, $5, 'pending', $6)`

			if _, err := tx.Exec(
				ctx, insert, uuid.New(), record.WorkspaceID, record.ID, request.Kind, request.Value, version.ID,
			); err != nil {
				return "", fmt.Errorf("insert approval: %w", err)
			}

			continue
		}

		switch current.State {
		case "approved":
			if current.RequestedVersionID != version.ID {
				const touch = `UPDATE extension_approvals SET requested_version_id = $2 WHERE id = $1`

				if _, err := tx.Exec(ctx, touch, current.ID, version.ID); err != nil {
					return "", fmt.Errorf("update approval version: %w", err)
				}
			}
		case "withdrawn":
			// A person withdrew this right deliberately; changing version must not grant it again.
			if current.RequestedVersionID != version.ID {
				const touch = `UPDATE extension_approvals SET requested_version_id = $2 WHERE id = $1`

				if _, err := tx.Exec(ctx, touch, current.ID, version.ID); err != nil {
					return "", fmt.Errorf("update approval version: %w", err)
				}
			}
		default:
			pending = true
		}
	}

	for _, approval := range approvals {
		key := approvalKey(approval.Kind, approval.Value)

		if requested[key] {
			continue
		}

		if approval.State == "pending" {
			if _, err := tx.Exec(ctx, "DELETE FROM extension_approvals WHERE id = $1", approval.ID); err != nil {
				return "", fmt.Errorf("delete pending approval: %w", err)
			}

			continue
		}

		if approval.State == "approved" {
			const withdraw = `UPDATE extension_approvals SET state = 'withdrawn' WHERE id = $1`

			if _, err := tx.Exec(ctx, withdraw, approval.ID); err != nil {
				return "", fmt.Errorf("withdraw unused approval: %w", err)
			}
		}
	}

	if pending {
		return "pending_approval", nil
	}

	return "active", nil
}

func reconcileApprovalsForVersion(
	ctx context.Context, tx pgx.Tx, record activationRecord, targetVersionID uuid.UUID, manifest *extension.Manifest,
) error {
	handler := &Handler{}

	state, err := handler.reconcileApprovals(
		ctx, tx, record, versionRecord{ID: targetVersionID, Manifest: *manifest},
	)

	if err != nil {
		return err
	}

	if state != "active" {
		return fault.Conflict("approval_missing", "An approval required by this version is missing.")
	}

	return nil
}

// RollbackExtensionActivation restores a version that the activation previously ran and was approved for.
func (handler *Handler) RollbackExtensionActivation(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var body generated.ExtensionActivationRollback

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.ExtensionActivation
	lifecycleEvent := ""

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		record, err = settleExpiredCircuit(ctx, tx, record)

		if err != nil {
			return err
		}

		if err := handler.checkRevision(record, body.Revision); err != nil {
			return err
		}

		if record.State == "pending_approval" {
			return fault.Conflict("invalid_state", "A pending activation has no previous version.")
		}

		current, err := loadVersionRecord(ctx, tx, record.VersionID)

		if err != nil {
			return err
		}

		var target versionRecord

		if body.Version != nil {
			target, err = handler.resolvePreviousVersion(ctx, tx, record, *body.Version)
		} else if record.PreviousVersionID != nil {
			target, err = loadVersionRecord(ctx, tx, *record.PreviousVersionID)

			if err == nil && target.State != "installed" {
				err = fault.Conflict("version_removed", "The previous version was removed and cannot run.")
			}
		} else {
			err = fault.Conflict("no_previous_version", "This activation has no previous version to return to.")
		}

		if err != nil {
			return err
		}

		if target.ID == current.ID {
			return fault.Conflict("already_running", "The activation already uses that version.")
		}

		var approved bool

		const checkApproved = `SELECT EXISTS (
			SELECT 1 FROM extension_activation_versions av
			JOIN extension_package_versions v ON v.id = av.version_id
			WHERE av.workspace_id = $1 AND av.activation_id = $2 AND av.version_id = $3 AND v.state = 'installed')`

		if err := tx.QueryRow(ctx, checkApproved, workspaceID, activationID, target.ID).Scan(&approved); err != nil {
			return fmt.Errorf("check approved version: %w", err)
		}

		if !approved {
			return fault.Conflict(
				"version_not_approved", "This activation never ran that version, or it is no longer installed.",
			)
		}

		if !apiCompatible(&target.Manifest) {
			return apiIncompatibleError(&target.Manifest)
		}

		if !handler.compatibleVersion(&target.Manifest) {
			return fault.Conflict(
				"runtime_incompatible",
				"The target version requires Runtime "+target.Manifest.Runtime+", but this server is "+
					handler.options.Version+".",
			)
		}

		if err := handler.checkDependencies(ctx, tx, workspaceID, record.ScopeID, &target.Manifest); err != nil {
			return err
		}

		blockers, err := handler.dependantBlockers(ctx, tx, workspaceID, record, &target)

		if err != nil {
			return err
		}

		if len(blockers) > 0 {
			return fault.New(http.StatusConflict, "dependency_conflict", dependantMessage(blockers)).
				Detailed(map[string]any{"dependants": blockers})
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.activation.rolled_back", map[string]any{
			"from": current.Version, "to": target.Version,
		}); err != nil {
			return err
		}

		nextState := "active"

		if record.State == "disabled" {
			nextState = "disabled"
		}

		if record.PendingVersionID != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM extension_approvals
				WHERE workspace_id = $1 AND activation_id = $2 AND state = 'pending'`,
				workspaceID, activationID); err != nil {
				return fmt.Errorf("cancel pending approvals: %w", err)
			}
		}

		if err := switchActivationVersion(ctx, tx, record, current, target, nextState); err != nil {
			return err
		}

		if nextState == "active" {
			lifecycleEvent = "activate"
		}

		updated, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := writeActivationAudit(ctx, tx, updated, "extension.activation.rolled_back", map[string]any{
			"packageId": record.PackageID, "from": current.Version, "to": target.Version,
		}); err != nil {
			return err
		}

		result, err = handler.describeActivation(ctx, tx, updated)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notifyLifecycle(ctx, workspaceID, activationID, lifecycleEvent)
	httpapi.Respond(w, r, http.StatusOK, result)
}

func (handler *Handler) resolvePreviousVersion(
	ctx context.Context, source database.Source, record activationRecord, version string,
) (versionRecord, error) {
	const query = `SELECT id, package_id, version, digest, state, manifest
		FROM extension_package_versions WHERE package_id = $1 AND version = $2`

	var found versionRecord
	var manifestData []byte

	err := source.QueryRow(ctx, query, record.PackageID, version).Scan(
		&found.ID, &found.Package, &found.Version, &found.Digest, &found.State, &manifestData,
	)

	if errors.Is(err, pgx.ErrNoRows) {
		return versionRecord{}, fault.Missing("package version")
	}

	if err != nil {
		return versionRecord{}, fmt.Errorf("read package version: %w", err)
	}

	if err := jsonUnmarshal(manifestData, &found.Manifest); err != nil {
		return versionRecord{}, err
	}

	if found.State != "installed" {
		return versionRecord{}, fault.Conflict("version_removed", "That version was removed and cannot run.")
	}

	return found, nil
}

// RetryExtensionActivation closes a degraded activation's circuit and lets it run again.
func (handler *Handler) RetryExtensionActivation(
	w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID, activationID openapi_types.UUID,
) {
	ctx := r.Context()
	var body generated.ExtensionActivationRetry

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var result generated.ExtensionActivation

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		record, err := lockActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := requireActivationManage(ctx, tx, workspaceID, record); err != nil {
			return err
		}

		if err := handler.checkRevision(record, body.Revision); err != nil {
			return err
		}

		if record.State != "degraded" {
			return fault.Conflict("invalid_state", "Only a degraded activation can be retried.")
		}

		if err := handler.admitActivation(ctx, tx, record, "extension.activation.retried", map[string]any{
			"previousState": record.State, "degradedReason": record.DegradedReason,
		}); err != nil {
			return err
		}

		const retry = `UPDATE extension_activations
			SET state = 'active', failure_count = 0, failure_window_at = NULL, circuit_until = NULL,
				degraded_reason = NULL, revision = revision + 1, updated_at = now()
			WHERE id = $1`

		if _, err := tx.Exec(ctx, retry, activationID); err != nil {
			return fmt.Errorf("retry activation: %w", err)
		}

		updated, err := loadActivation(ctx, tx, workspaceID, activationID)

		if err != nil {
			return err
		}

		if err := writeActivationAudit(ctx, tx, updated, "extension.activation.retried", map[string]any{
			"packageId": record.PackageID, "previousState": record.State,
			"degradedReason": record.DegradedReason,
		}); err != nil {
			return err
		}

		result, err = handler.describeActivation(ctx, tx, updated)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.notifyLifecycle(ctx, workspaceID, activationID, "activate")
	httpapi.Respond(w, r, http.StatusOK, result)
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))

	for key := range values {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	return keys
}

func jsonUnmarshal(data []byte, target any) error {
	return json.Unmarshal(data, target)
}
