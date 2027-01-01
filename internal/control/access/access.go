package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// Request names one action by the current principal.
type Request struct {
	Workspace uuid.UUID

	Permission Permission

	// Scope is where the action takes effect. The zero value means the workspace root.
	Scope uuid.UUID

	// Environment is nil when the action affects every environment. A grant limited to one environment never allows it.
	Environment *uuid.UUID

	// Instance names the instance when the action concerns only that one. Grants on it and on groups that include it
	// count for such a request and for no other. Scope and Environment must be the instance's own.
	Instance uuid.UUID
}

type refusalKey struct{}

// Watch returns a context that remembers the last request Require refused, and a function that reads it. The audit log
// uses it to place a refusal at the scope it concerned.
func Watch(ctx context.Context) (context.Context, func() *Request) {
	slot := &atomic.Pointer[Request]{}

	return context.WithValue(ctx, refusalKey{}, slot), slot.Load
}

// Require allows the action or returns not_found when the caller cannot see the scope and forbidden when they can.
// Call it with the transaction that performs the change.
func Require(ctx context.Context, source database.Source, request Request) error {
	held, err := Held(ctx, source, request)

	if err != nil {
		return err
	}

	if slices.Contains(held, request.Permission) {
		if frozen[request.Permission] {
			return RefuseArchived(ctx, source, request.Workspace, request.Scope)
		}

		return nil
	}

	if slot, ok := ctx.Value(refusalKey{}).(*atomic.Pointer[Request]); ok {
		slot.Store(&request)
	}

	visible := len(held) > 0

	if !visible {
		visible, err = sees(ctx, source, request)

		if err != nil {
			return err
		}
	}

	if !visible {
		if request.Scope == uuid.Nil {
			return fault.Missing("workspace")
		}

		return fault.Missing("scope")
	}

	return fault.Forbidden("You need the " + string(request.Permission) + " permission here.")
}

// RequireEither is Require for an action that any one of the permissions allows.
func RequireEither(
	ctx context.Context,
	source database.Source,
	request Request,
	permissions ...Permission,
) error {
	var refused error

	for _, permission := range permissions {
		request.Permission = permission

		if refused = Require(ctx, source, request); !denied(refused) {
			return refused
		}
	}

	return refused
}

// Held returns every permission the caller has at the request's scope and environment, ignoring its permission. For an
// instance it includes what grants on it and on groups that include it allow.
func Held(ctx context.Context, source database.Source, request Request) ([]Permission, error) {
	principal := Current(ctx)

	if principal.Kind == KindPlugin {
		return heldPlugin(ctx, source, request, principal)
	}

	return heldGrants(ctx, source, request, principal.ID)
}

func heldGrants(
	ctx context.Context,
	source database.Source,
	request Request,
	subject uuid.UUID,
) ([]Permission, error) {
	const place = `
		SELECT DISTINCT g.authority, true
		FROM scopes s
		JOIN grants g ON g.workspace_id = s.workspace_id AND g.scope_id = ANY (s.lineage)
		WHERE s.workspace_id = $1
			AND (s.id = $2 OR ($2 = '00000000-0000-0000-0000-000000000000' AND s.kind = 'root'))
			AND g.subject_id = $3
			AND (g.environment_id IS NULL OR g.environment_id = $4)
			AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.workspace_id = $1 AND e.id = $4))`

	const instance = `
		SELECT DISTINCT authority, direct FROM instance_authority
		WHERE workspace_id = $1 AND instance_id = $2 AND subject_id = $3 AND state = 'approved'`

	statement := place
	arguments := []any{request.Workspace, request.Scope, subject, request.Environment}

	if request.Instance != uuid.Nil {
		statement = instance
		arguments = []any{request.Workspace, request.Instance, subject}
	}

	rows, err := source.Query(ctx, statement, arguments...)

	if err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	defer rows.Close()

	var held []Permission

	for rows.Next() {
		var authority []string
		var direct bool

		if err := rows.Scan(&authority, &direct); err != nil {
			return nil, fmt.Errorf("read grants: %w", err)
		}

		held = merge(held, effective(authority, direct))
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	return held, nil
}

// Anywhere allows an action that needs the permission at any scope in the workspace.
func Anywhere(ctx context.Context, source database.Source, workspace uuid.UUID, permission Permission) error {
	if Current(ctx).Kind == KindPlugin {
		return anywherePlugin(ctx, source, workspace, permission, Current(ctx))
	}

	const statement = `
		SELECT count(*) > 0, coalesce(bool_or(authority && $3), false)
		FROM grants WHERE workspace_id = $1 AND subject_id = $2`

	var visible, allowed bool

	subject := Current(ctx).ID
	roles := Roles(permission)

	if err := source.QueryRow(ctx, statement, workspace, subject, roles).Scan(&visible, &allowed); err != nil {
		return fmt.Errorf("read grants: %w", err)
	}

	if !visible {
		return fault.Missing("workspace")
	}

	if !allowed {
		return fault.Forbidden("You need the " + string(permission) + " permission.")
	}

	return nil
}

// Reachable is Anywhere for an action on single instances. It also accepts access to an included instance.
func Reachable(ctx context.Context, source database.Source, workspace uuid.UUID, permission Permission) error {
	if Current(ctx).Kind == KindPlugin {
		principal := Current(ctx)
		refused := Anywhere(ctx, source, workspace, permission)

		if refused == nil || !denied(refused) {
			return refused
		}

		return reachablePlugin(ctx, source, workspace, permission, principal, refused)
	}

	const statement = `
		SELECT count(*) > 0, coalesce(bool_or(h.authority && $3), false) FROM (
			SELECT authority FROM instance_grants WHERE workspace_id = $1 AND subject_id = $2
			UNION ALL
			SELECT g.authority FROM grants g WHERE g.workspace_id = $1 AND g.subject_id = $2 AND EXISTS (
				SELECT 1 FROM instance_access a WHERE a.grant_id = g.id AND a.state = 'approved'
			)
		) h`

	refused := Anywhere(ctx, source, workspace, permission)

	if refused == nil || !denied(refused) || !Shared(permission) {
		return refused
	}

	var visible, allowed bool

	subject := Current(ctx).ID
	roles := Roles(permission)

	if err := source.QueryRow(ctx, statement, workspace, subject, roles).Scan(&visible, &allowed); err != nil {
		return fmt.Errorf("read grants on instances: %w", err)
	}

	if allowed {
		return nil
	}

	if visible {
		return fault.Forbidden("You need the " + string(permission) + " permission.")
	}

	return refused
}

// Enter allows what everybody with access to a part of the workspace may do, such as reading its name. It accepts
// config.read at any scope, or a grant on one instance.
func Enter(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	const statement = "SELECT EXISTS (SELECT 1 FROM instance_grants WHERE workspace_id = $1 AND subject_id = $2)"

	refused := Anywhere(ctx, source, workspace, ConfigRead)

	if refused == nil || !denied(refused) {
		return refused
	}

	if Current(ctx).Kind == KindPlugin {
		return enterPlugin(ctx, source, workspace, Current(ctx), refused)
	}

	var member bool

	if err := source.QueryRow(ctx, statement, workspace, Current(ctx).ID).Scan(&member); err != nil {
		return fmt.Errorf("read grants on instances: %w", err)
	}

	if member {
		return nil
	}

	return refused
}

func denied(err error) bool {
	var failure *fault.Error

	return errors.As(err, &failure)
}

// OverviewClause returns an SQL condition for scopes where the principal may read the access of others: it holds
// access.manage or the auditor role there, for the row's environment. The parameters are those of Clause.
func OverviewClause(scope string, environment string, first int) string {
	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)

	return `EXISTS (
		SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
		WHERE covered.id = ` + scope + ` AND held.scope_id = ANY (covered.lineage)
			AND held.subject_id = ` + subject + `
			AND (held.authority && ` + roles + `::text[] OR held.role = 'auditor')
			AND (held.environment_id IS NULL OR held.environment_id = ` + environment + `))`
}

// Clause returns an SQL condition that keeps rows the principal may act on. Scope and environment are trusted SQL
// expressions naming the row's columns. Use "NULL::uuid" as the environment for rows that affect all environments. The
// condition uses parameters first, the principal's ID, and first+1, the result of Roles.
func Clause(scope string, environment string, first int) string {
	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)

	return `EXISTS (
		SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
		WHERE covered.id = ` + scope + ` AND held.scope_id = ANY (covered.lineage)
			AND held.subject_id = ` + subject + ` AND held.authority && ` + roles + `::text[]
			AND (held.environment_id IS NULL OR held.environment_id = ` + environment + `))`
}

// InstanceClause is Clause for rows that each belong to one instance, named by a trusted SQL expression. It also keeps
// the instances of SharedClause, so use it only with a permission that Shareable can return.
func InstanceClause(instance string, scope string, environment string, first int) string {
	return "(" + Clause(scope, environment, first) + " OR " + SharedClause(instance, first) + ")"
}

// SharedClause returns an SQL condition for the instances that the principal reaches through a grant on them or on a
// group that includes them. Its parameters are those of Clause.
func SharedClause(instance string, first int) string {
	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)

	return instance + ` IN (
		SELECT shared.instance_id FROM grants held JOIN instance_access shared ON shared.grant_id = held.id
		WHERE held.subject_id = ` + subject + ` AND held.authority && ` + roles + `::text[] AND shared.state = 'approved'
		UNION ALL
		SELECT held.instance_id FROM instance_grants held
		WHERE held.subject_id = ` + subject + ` AND held.authority && ` + roles + `::text[])`
}

// Visible returns an SQL condition for scopes the principal is granted or that contain one they are granted. Scope is
// a trusted alias of the scopes table and position is the parameter holding the principal's ID.
func Visible(scope string, position int) string {
	return `EXISTS (
		SELECT 1 FROM grants held JOIN scopes covered ON covered.id = held.scope_id
		WHERE held.subject_id = $` + strconv.Itoa(position) + ` AND held.workspace_id = ` + scope + `.workspace_id
			AND (covered.id = ANY (` + scope + `.lineage) OR ` + scope + `.id = ANY (covered.lineage)))`
}

// Nameable is Visible for reading a scope's name and place in the tree, and nothing else about it. It also keeps the
// scopes above an instance that the principal reaches through SharedClause.
func Nameable(scope string, position int) string {
	subject := "$" + strconv.Itoa(position)

	return "(" + Visible(scope, position) + ` OR ` + scope + `.id IN (
		SELECT unnest(covered.lineage) FROM (
			SELECT shared.instance_id FROM grants held
			JOIN instance_access shared ON shared.grant_id = held.id AND shared.state = 'approved'
			WHERE held.subject_id = ` + subject + `
			UNION
			SELECT held.instance_id FROM instance_grants held WHERE held.subject_id = ` + subject + `
		) reached JOIN instances member ON member.id = reached.instance_id
		JOIN scopes covered ON covered.id = member.application_id))`
}

func sees(ctx context.Context, source database.Source, request Request) (bool, error) {
	if Current(ctx).Kind == KindPlugin {
		return seesPlugin(ctx, source, request, Current(ctx))
	}

	statement := `
		SELECT EXISTS (
			SELECT 1 FROM scopes s
			WHERE s.workspace_id = $1
				AND (s.id = $2 OR ($2 = '00000000-0000-0000-0000-000000000000' AND s.kind = 'root'))
				AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.workspace_id = $1 AND e.id = $4))
				AND ` + Visible("s", 3) + `)`

	var visible bool

	subject := Current(ctx).ID

	row := source.QueryRow(ctx, statement, request.Workspace, request.Scope, subject, request.Environment)

	if err := row.Scan(&visible); err != nil {
		return false, fmt.Errorf("read visibility: %w", err)
	}

	return visible, nil
}
