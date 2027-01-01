package workspace

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Fleet ends what runs beneath a scope that is being archived.
type Fleet interface {
	HoldTargets(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) (bool, int, error)

	RetireTargets(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) error
}

func (handler *Handler) GetScopeArchive(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
) {
	var archive generated.ScopeArchive

	err := configuration.ReadSnapshot(r.Context(), handler.pool, func(tx pgx.Tx) (err error) {
		archive, err = describeArchive(r.Context(), tx, workspaceID, scopeID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, archive)
}

func describeArchive(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
) (generated.ScopeArchive, error) {
	const count = `
		SELECT count(*) FILTER (WHERE kind = 'group'), count(*) FILTER (WHERE kind = 'application') FROM scopes
		WHERE workspace_id = $1 AND $2 = ANY (lineage) AND deleted_at IS NULL
			AND archive_id IS NOT DISTINCT FROM $3`

	archive := generated.ScopeArchive{Violations: []generated.Violation{}}

	if err := requireScope(ctx, tx, workspace, scope, access.ConfigRead); err != nil {
		return archive, err
	}

	current, err := readScope(ctx, tx, workspace, scope)

	if err != nil {
		return archive, err
	}

	if current.ParentID == nil {
		return archive, refuseRootArchival()
	}

	err = tx.QueryRow(ctx, count, workspace, scope, current.ArchivedWith).Scan(&archive.Groups, &archive.Applications)

	if err != nil {
		return archive, fmt.Errorf("count archived scopes: %w", err)
	}

	archive.Instances, err = fleet.CountRemaining(ctx, tx, workspace, scope)

	if err != nil || current.ArchivedAt == nil || current.DeletedAt != nil {
		return archive, err
	}

	restoration, err := configuration.MeasureRestore(ctx, tx, workspace, scope)

	if err != nil {
		return archive, err
	}

	archive.Violations = restoration.Violations

	return archive, nil
}

func (handler *Handler) ArchiveScope(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
) {
	ctx := r.Context()

	var body generated.ScopeArchival

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var archived scopeRecord

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) (err error) {
		if err := handler.ArchiveTree(ctx, tx, workspaceID, scopeID, body); err != nil {
			return err
		}

		archived, err = readScope(ctx, tx, workspaceID, scopeID)

		return err
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, archived.Scope)
}

// ArchiveTree archives a scope and everything beneath it that is in use, as the context's principal.
func (handler *Handler) ArchiveTree(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	body generated.ScopeArchival,
) error {
	// The locks wait for whoever is scaling a target up, and make everybody after that see the archived scope.
	const lock = `
		SELECT id FROM scopes WHERE workspace_id = $1 AND $2 = ANY (lineage) AND archived_at IS NULL
		ORDER BY id FOR NO KEY UPDATE`

	const archive = "UPDATE scopes SET archived_at = now(), archive_id = $2 WHERE workspace_id = $1 AND id = ANY ($3)"

	current, err := admitArchival(ctx, tx, workspace, scope)

	if err != nil {
		return err
	}

	if current.ArchivedAt != nil {
		return access.RefuseScope("This application or group is already archived.")
	}

	retiring := body.RetireInstances != nil && *body.RetireInstances

	if retiring {
		if err := requireScope(ctx, tx, workspace, scope, access.TargetWrite); err != nil {
			return err
		}
	}

	rows, err := tx.Query(ctx, lock, workspace, scope)

	if err != nil {
		return fmt.Errorf("lock scopes: %w", err)
	}

	covered, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("lock scopes: %w", err)
	}

	occupied, instances, err := handler.fleet.HoldTargets(ctx, tx, workspace, scope)

	if err != nil {
		return err
	}

	if occupied && !retiring {
		return refuseInstances(
			instances, "Instances run here. Scale to zero first, or archive with the instances retired.",
		)
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "scope.archive",
		Resource:  scope,
		Places:    []access.Place{{Scope: scope}},
		Relocates: true,
		Content:   map[string]any{"scopes": covered, "retireInstances": retiring},
	})

	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, archive, workspace, scope, covered); err != nil {
		return fmt.Errorf("archive scope: %w", err)
	}

	if err := handler.fleet.RetireTargets(ctx, tx, workspace, scope); err != nil {
		return err
	}

	if err := settleReaching(ctx, tx, workspace, scope); err != nil {
		return err
	}

	return recordArchival(ctx, tx, workspace, current, "scope.archived", map[string]any{
		"scopeCount": len(covered), "retiredInstances": instances,
	})
}

func (handler *Handler) RestoreScope(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
) {
	ctx := r.Context()

	var body generated.ScopeRestoration

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := handler.RestoreTree(ctx, workspaceID, scopeID, body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.GetScope(w, r, workspaceID, scopeID)
}

// RestoreTree restores a scope with everything that was archived with it, as the context's principal. It resolves the
// configuration without holding a lock, because a large group takes a while.
func (handler *Handler) RestoreTree(
	ctx context.Context,
	workspace uuid.UUID,
	scope uuid.UUID,
	body generated.ScopeRestoration,
) error {
	const restore = `
		UPDATE scopes SET archived_at = NULL, archive_id = NULL
		WHERE workspace_id = $1 AND archive_id = $2 AND deleted_at IS NULL`

	lenient := body.AllowViolations != nil && *body.AllowViolations

	return configuration.Retry(func() error {
		var restoration configuration.Restoration

		err := configuration.ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) error {
			_, err := admitRestoration(ctx, tx, workspace, scope)

			if err != nil {
				return err
			}

			restoration, err = configuration.MeasureRestore(ctx, tx, workspace, scope)

			if err != nil || lenient {
				return err
			}

			return restoration.RefuseViolations()
		})

		if err != nil {
			return err
		}

		return database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
			if err := lockTree(ctx, tx, workspace); err != nil {
				return err
			}

			current, err := admitRestoration(ctx, tx, workspace, scope)

			if err != nil {
				return err
			}

			if err := restoration.Confirm(ctx, tx); err != nil {
				return err
			}

			err = handler.gate.AdmitChange(ctx, tx, access.Change{
				Workspace: workspace,
				Action:    "scope.restore",
				Resource:  scope,
				Places:    []access.Place{{Scope: scope}},
				Relocates: true,
				Content:   map[string]any{"allowViolations": lenient},
				Impact:    restoration.Impact,
			})

			if err != nil {
				return err
			}

			restored, err := tx.Exec(ctx, restore, workspace, scope)

			if err != nil {
				return fmt.Errorf("restore scope: %w", err)
			}

			if err := settleReaching(ctx, tx, workspace, scope); err != nil {
				return err
			}

			return recordArchival(ctx, tx, workspace, current, "scope.restored", map[string]any{
				"scopeCount": restored.RowsAffected(), "violationCount": len(restoration.Violations),
			})
		})
	})
}

func (handler *Handler) DeleteScope(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	scopeID generated.ScopeID,
	params generated.DeleteScopeParams,
) {
	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		return handler.DeleteTree(ctx, tx, workspaceID, scopeID, params.Confirm)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

// DeleteTree leaves only the history of an archived scope and everything beneath it, as the context's principal. The
// rows stay, because revisions, releases, and audit records name them.
func (handler *Handler) DeleteTree(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	scope uuid.UUID,
	confirmation string,
) error {
	const find = "SELECT id FROM scopes WHERE workspace_id = $1 AND $2 = ANY (lineage) AND deleted_at IS NULL ORDER BY id"

	current, err := admitArchival(ctx, tx, workspace, scope)

	if err != nil {
		return err
	}

	if err := allowArchival(ctx, tx, workspace, current, *current.ParentID); err != nil {
		return err
	}

	if current.ArchivedAt == nil {
		return fault.Conflict("scope_active", "Archive this application or group before deleting it.")
	}

	if confirmation != current.Path {
		return fault.Unprocessable("confirmation_mismatch", "Confirm the deletion with the exact path.")
	}

	remaining, err := fleet.CountRemaining(ctx, tx, workspace, scope)

	if err != nil {
		return err
	}

	if remaining > 0 {
		return refuseInstances(remaining, "Instances are still being removed. Delete this once they are gone.")
	}

	rows, err := tx.Query(ctx, find, workspace, scope)

	if err != nil {
		return fmt.Errorf("read deleted scopes: %w", err)
	}

	covered, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read deleted scopes: %w", err)
	}

	err = handler.gate.AdmitChange(ctx, tx, access.Change{
		Workspace: workspace,
		Action:    "scope.delete",
		Resource:  scope,
		Places:    []access.Place{{Scope: scope}},
		Relocates: true,
		Content:   map[string]any{"scopes": covered},
	})

	if err != nil {
		return err
	}

	// An archived scope brings nothing to the groups that include it, so nobody's access to instances changes.
	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return err
	}

	details := map[string]any{"scopeCount": len(covered)}

	for _, step := range []struct {
		count string

		statement string
	}{
		{"", "UPDATE scopes SET deleted_at = now() WHERE id = ANY ($1)"},
		{"", "DELETE FROM scope_inclusions WHERE group_id = ANY ($1) OR member_id = ANY ($1)"},
		{"", "DELETE FROM included_instances WHERE group_id = ANY ($1)"},
		{"", "DELETE FROM group_rules WHERE group_id = ANY ($1)"},
		{"grantCount", "DELETE FROM grants WHERE scope_id = ANY ($1)"},
		{"mappingCount", "DELETE FROM group_mappings WHERE scope_id = ANY ($1)"},
		{"policyCount", "UPDATE policies SET deleted_at = now() WHERE scope_id = ANY ($1) AND deleted_at IS NULL"},
		{"", "UPDATE assets SET archived_at = now() WHERE scope_id = ANY ($1) AND archived_at IS NULL"},
		{"", "UPDATE templates SET archived_at = now() WHERE scope_id = ANY ($1) AND archived_at IS NULL"},
	} {
		changed, err := tx.Exec(ctx, step.statement, covered)

		if err != nil {
			return fmt.Errorf("delete scope: %w", err)
		}

		if step.count != "" {
			details[step.count] = changed.RowsAffected()
		}
	}

	return recordArchival(ctx, tx, workspace, current, "scope.deleted", details)
}

// admitArchival locks the tree and returns a scope that exists and that the caller may archive, restore, or delete.
func admitArchival(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) (scopeRecord, error) {
	if err := lockTree(ctx, tx, workspace); err != nil {
		return scopeRecord{}, err
	}

	return findArchivable(ctx, tx, workspace, scope)
}

func findArchivable(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) (scopeRecord, error) {
	if scope == uuid.Nil {
		return scopeRecord{}, fault.Missing("scope")
	}

	request := access.Request{Workspace: workspace, Scope: scope}

	// What it is decides whether the second permission is enough, and only somebody with one of them learns that.
	if err := access.RequireEither(ctx, tx, request, access.ScopeManage, access.GroupManage); err != nil {
		return scopeRecord{}, err
	}

	current, err := readScope(ctx, tx, workspace, scope)

	if err != nil {
		return scopeRecord{}, err
	}

	if current.ParentID == nil {
		return scopeRecord{}, refuseRootArchival()
	}

	if err := allowArchival(ctx, tx, workspace, current, scope); err != nil {
		return scopeRecord{}, err
	}

	if current.DeletedAt != nil {
		return scopeRecord{}, fault.Conflict("scope_deleted", "This application or group is deleted. Its history remains.")
	}

	return current, nil
}

// allowArchival checks the caller's permission at a place. An empty group holds no settings that anything uses, so
// whoever may manage groups may also remove it.
func allowArchival(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	current scopeRecord,
	place uuid.UUID,
) error {
	const inhabited = "SELECT EXISTS (SELECT 1 FROM scopes WHERE parent_id = $1 AND deleted_at IS NULL)"

	permissions := []access.Permission{access.ScopeManage}

	if current.Kind == generated.ScopeKindGroup {
		var used bool

		if err := tx.QueryRow(ctx, inhabited, current.ID).Scan(&used); err != nil {
			return fmt.Errorf("read members of group: %w", err)
		}

		if !used {
			permissions = append(permissions, access.GroupManage)
		}
	}

	return access.RequireEither(ctx, tx, access.Request{Workspace: workspace, Scope: place}, permissions...)
}

// admitRestoration returns an archived scope that can return to the place where it lives.
func admitRestoration(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) (scopeRecord, error) {
	current, err := findArchivable(ctx, tx, workspace, scope)

	if err != nil {
		return scopeRecord{}, err
	}

	if current.ArchivedAt == nil {
		return scopeRecord{}, fault.Conflict("scope_active", "This application or group is not archived.")
	}

	home, err := readScope(ctx, tx, workspace, *current.ParentID)

	if err != nil {
		return scopeRecord{}, err
	}

	if home.ArchivedAt != nil {
		return scopeRecord{}, fault.Conflict("home_archived", "Restore the group that it lives in first.")
	}

	return current, nil
}

// settleReaching suspends the inclusions that name an archived scope, or resumes them. It ends the access to instances
// that groups no longer include, and what they include again after a restoration waits for approval. Call it last,
// because the background loop takes the locks on targets and groups in that order.
func settleReaching(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, scope uuid.UUID) error {
	const statement = `
		SELECT id FROM scopes WHERE workspace_id = $1 AND $2 = ANY (lineage) AND kind = 'group'
		UNION
		SELECT parent_id FROM scopes WHERE id = $2
		UNION
		SELECT n.group_id FROM scope_inclusions n JOIN scopes s ON s.id = n.member_id
		WHERE n.workspace_id = $1 AND $2 = ANY (s.lineage)`

	const suspend = `
		UPDATE scope_inclusions n SET suspended = g.archived_at IS NOT NULL OR m.archived_at IS NOT NULL
		FROM scopes g, scopes m
		WHERE n.workspace_id = $1 AND g.id = n.group_id AND m.id = n.member_id
			AND ($2 = ANY (g.lineage) OR $2 = ANY (m.lineage))`

	if err := access.LockGroups(ctx, tx, workspace); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, suspend, workspace, scope); err != nil {
		return fmt.Errorf("suspend inclusions: %w", err)
	}

	rows, err := tx.Query(ctx, statement, workspace, scope)

	if err != nil {
		return fmt.Errorf("read groups of scope: %w", err)
	}

	reaching, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("read groups of scope: %w", err)
	}

	return access.SettleGroups(ctx, tx, workspace, reaching...)
}

func recordArchival(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	current scopeRecord,
	action string,
	details map[string]any,
) error {
	details["path"] = current.Path
	details["name"] = current.Name

	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    action,
		Kind:      "scope",
		Resource:  current.ID,
		Scope:     current.ID,
		Details:   details,
	})
}

func refuseInstances(remaining int, message string) error {
	return fault.Conflict("scope_in_use", message).Detailed(map[string]any{"instances": remaining})
}

func refuseRootArchival() error {
	return fault.Conflict("root_scope", "The root scope cannot be archived or deleted.")
}
