package transfers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protection"
)

const codeForbidden = "forbidden"

// visible is true for a transfer, t, whose author is the caller, or for which the caller has the permission of every
// end. The parameters are the caller's ID, and the permissions of each role in pairs. An end at an instance also accepts
// a grant on that instance or on a group that includes it, for the permissions that take effect there.
var visible = `(
	t.author_id = $1 OR (
		EXISTS (SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.permission IS NOT NULL)
		AND NOT EXISTS (
			SELECT 1 FROM transfer_ends e WHERE e.transfer_id = t.id AND e.permission IS NOT NULL AND NOT EXISTS (
				SELECT 1 FROM grants g JOIN scopes s ON s.workspace_id = g.workspace_id AND s.id = e.scope_id
				JOIN unnest($2::text[], $3::text[]) AS allowed (permission, holder)
					ON allowed.permission = e.permission AND allowed.holder = ANY (g.authority)
				WHERE g.subject_id = $1 AND g.scope_id = ANY (s.lineage)
					AND (g.environment_id IS NULL OR g.environment_id = e.environment_id)
			) AND NOT EXISTS (
				SELECT 1 FROM instance_authority g
				JOIN unnest($2::text[], $3::text[]) AS allowed (permission, holder)
					ON allowed.permission = e.permission AND allowed.holder = ANY (g.authority)
				WHERE g.instance_id = e.instance_id AND g.state = 'approved' AND NOT g.direct AND g.subject_id = $1
					AND e.permission IN (` + shareable + `)))))`

// shareable lists, as SQL literals, the permissions that take effect on an included instance.
var shareable = func() string {
	var literals []string

	for _, permission := range access.Shareable([]string{"admin"}) {
		literals = append(literals, "'"+string(permission)+"'")
	}

	return strings.Join(literals, ", ")
}()

// holders lists every pair of a permission and an element of authority that includes it.
var holders = func() [2][]string {
	var pairs [2][]string

	for _, permission := range access.Permissions("admin") {
		for _, holder := range access.Roles(permission) {
			pairs[0] = append(pairs[0], string(permission))
			pairs[1] = append(pairs[1], holder)
		}
	}

	return pairs
}()

// needed returns every permission that an end takes. Changing what a release owns is a change to configuration.
func (end *End) needed() []access.Permission {
	if end.Permission == "" {
		return nil
	}

	needed := []access.Permission{end.Permission}

	if end.Details.Managed {
		needed = append(needed, access.ConfigWrite)
	}

	if end.Details.Rendered {
		needed = append(needed, access.SecretReveal)
	}

	return needed
}

func admit(ctx context.Context, source database.Source, workspace uuid.UUID, end *End) error {
	for _, permission := range end.needed() {
		err := access.Require(ctx, source, access.Request{
			Workspace: workspace, Permission: permission, Scope: end.Scope, Environment: end.Environment,
			Instance: end.Instance,
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// judge asks the gate whether a file that a release owns may be changed. It returns the policies that allowed it.
func (handler *Handler) judge(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	end *End,
) ([]map[string]any, error) {
	if handler.gate == nil || end.Kind != KindAgent || !end.Details.Managed {
		return nil, nil
	}

	place := access.Place{Scope: end.Scope, Environment: end.Environment}

	return handler.gate.AdmitEdit(ctx, source, workspace, place, []string{path.Clean(end.Details.Path)})
}

// authorise repeats the checks that began the transfer in the name of its author, because the grant may have ended or
// a policy may have been added.
func (handler *Handler) authorise(ctx context.Context, source database.Source, transfer *Transfer) error {
	const alive = `
		SELECT EXISTS (
			SELECT 1 FROM tokens WHERE id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now()))`

	if transfer.Author.Kind == access.KindToken {
		var usable bool

		if err := source.QueryRow(ctx, alive, transfer.Author.ID).Scan(&usable); err != nil {
			return fmt.Errorf("read token: %w", err)
		}

		if !usable {
			return fault.Forbidden("The token that began this transfer has been revoked or has expired.")
		}
	}

	ctx = access.Attach(ctx, transfer.Author)

	for _, end := range []*End{&transfer.Source, &transfer.Target} {
		if err := admit(ctx, source, transfer.Workspace, end); err != nil {
			return err
		}

		// Backups, moves, and other system transfers carry protected data on purpose. Only interactive file transfers
		// by people are limited by protected paths.
		if transfer.Purpose == PurposeUpload || transfer.Purpose == PurposeDownload {
			if err := handler.protect(ctx, source, transfer.Workspace, end); err != nil {
				return err
			}
		}
	}

	_, err := handler.judge(ctx, source, transfer.Workspace, &transfer.Target)

	return err
}

// protect refuses a transfer that would read or change a protected path for a caller who is not exempt.
func (handler *Handler) protect(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	end *End,
) error {
	if handler.rules == nil || end.Kind != KindAgent || end.Instance == uuid.Nil {
		return nil
	}

	rules, err := handler.rules(ctx, source, workspace, end.Instance)

	if err != nil {
		return err
	}

	if len(rules) == 0 {
		return nil
	}

	held, err := access.Held(ctx, source, access.Request{
		Workspace: workspace, Scope: end.Scope, Environment: end.Environment, Instance: end.Instance,
	})

	if err != nil {
		return err
	}

	for _, permission := range held {
		if permission == access.PolicyManage {
			return nil
		}
	}

	set, err := protection.New(rules)

	if err != nil {
		return fmt.Errorf("compile protected paths: %w", err)
	}

	rule, covered := protection.Rule{}, false

	if end.Details.Archive {
		rule, covered = set.Overlaps(end.Details.Volume, end.Details.Path)
	} else {
		rule, covered = set.Match(end.Details.Volume, end.Details.Path)
	}

	if !covered {
		return nil
	}

	ruleSource := rule.Source
	if ruleSource == "" {
		ruleSource = "a protection rule"
	}

	details := map[string]any{"path": end.Details.Path, "source": ruleSource}

	if end.Details.Volume != "" {
		details["volume"] = end.Details.Volume
	}

	return fault.New(
		http.StatusForbidden, "path_protected", "The path \""+end.Details.Path+"\" is protected by "+ruleSource+".",
	).Detailed(details)
}

// withdrawn reports whether an error of authorise means that the author has lost the permission.
func withdrawn(err error) bool {
	var failure *fault.Error

	return errors.As(err, &failure) && (failure.Code == codeForbidden || failure.Status == http.StatusNotFound)
}

// refuse ends a transfer that authorise did not allow. It returns false when the check itself failed.
func refuse(ctx context.Context, tx pgx.Tx, transfer *Transfer, cause error) (bool, error) {
	var failure *fault.Error

	if withdrawn(cause) {
		return true, revoke(ctx, tx, transfer)
	}

	if errors.As(cause, &failure) && failure.Status < http.StatusInternalServerError {
		return true, fail(ctx, tx, transfer, failure.Code)
	}

	return false, cause
}

// confirm authorises a request about a transfer, and ends the transfer when its author may no longer make it. The error
// is still returned.
func (handler *Handler) confirm(ctx context.Context, transfer *Transfer) error {
	refused := handler.authorise(ctx, handler.pool, transfer)

	if refused == nil || transfer.Ended() || transfer.settled() {
		return refused
	}

	ctx = context.WithoutCancel(ctx)

	err := handler.alter(ctx, transfer.Workspace, transfer.ID, func(tx pgx.Tx, transfer *Transfer) error {
		if transfer.Ended() || transfer.settled() {
			return nil
		}

		_, err := refuse(ctx, tx, transfer, refused)

		return err
	})

	// A check that failed is returned by both.
	if errors.Is(err, refused) {
		return refused
	}

	return errors.Join(refused, err)
}

// settled reports whether the author can no longer influence the result. Declared content already is a version, whose
// digest decides.
func (transfer *Transfer) settled() bool {
	return transfer.State == statePlacing || transfer.Verifying()
}

// revoke cancels a transfer whose author has lost the permission. Nobody asked for that, so the system did it.
func revoke(ctx context.Context, tx pgx.Tx, transfer *Transfer) error {
	return finish(access.Attach(ctx, access.System), tx, transfer, stateCancelled, codeForbidden)
}

// observe returns a transfer that the caller may see.
func (handler *Handler) observe(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (*Transfer, error) {
	statement := "SELECT EXISTS (SELECT 1 FROM transfers t WHERE t.workspace_id = $4 AND t.id = $5 AND " + visible + ")"

	if err := handler.enter(ctx, workspace); err != nil {
		return nil, err
	}

	var seen bool

	row := handler.pool.QueryRow(ctx, statement, access.Current(ctx).ID, holders[0], holders[1], workspace, id)

	if err := row.Scan(&seen); err != nil {
		return nil, fmt.Errorf("read visibility of transfer: %w", err)
	}

	if !seen {
		return nil, fault.Missing("transfer")
	}

	return find(ctx, handler.pool, workspace, id, false)
}

// possess returns a transfer that the caller began. Nobody else can send its content.
func (handler *Handler) possess(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (*Transfer, error) {
	found, err := find(ctx, handler.pool, workspace, id, false)

	if err != nil {
		return nil, err
	}

	if found.Author.ID != access.Current(ctx).ID {
		return nil, fault.Missing("transfer")
	}

	return found, nil
}

// enter requires any grant in the workspace, also one on a single instance.
func (handler *Handler) enter(ctx context.Context, workspace uuid.UUID) error {
	const statement = `
		SELECT EXISTS (SELECT 1 FROM grants WHERE workspace_id = $1 AND subject_id = $2)
			OR EXISTS (SELECT 1 FROM instance_grants WHERE workspace_id = $1 AND subject_id = $2)`

	var member bool

	if err := handler.pool.QueryRow(ctx, statement, workspace, access.Current(ctx).ID).Scan(&member); err != nil {
		return fmt.Errorf("read grants: %w", err)
	}

	if !member {
		return fault.Missing("workspace")
	}

	return nil
}

// ended explains why a finished or paused transfer accepts nothing, and returns nil for any other.
func ended(transfer *Transfer) error {
	if transfer.State == statePaused {
		return fault.Conflict("transfer_paused", "The transfer is paused. Resume it first.")
	}

	if !transfer.Ended() {
		return nil
	}

	details := map[string]any{"state": transfer.State}

	if transfer.Code != nil {
		details["code"] = *transfer.Code
	}

	return fault.Conflict("transfer_ended", "The transfer has already ended.").Detailed(details)
}
