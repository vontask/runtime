package access

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
		return nil
	}

	if slot, ok := ctx.Value(refusalKey{}).(*atomic.Pointer[Request]); ok {
		slot.Store(&request)
	}

	visible, err := sees(ctx, source, request)

	if err != nil {
		return err
	}

	if !visible {
		if request.Scope == uuid.Nil {
			return fault.Missing("workspace")
		}

		return fault.Missing("scope")
	}

	return fault.Forbidden("You need the " + string(request.Permission) + " permission here.")
}

// Held returns every permission the caller has at the request's scope and environment, ignoring its permission.
func Held(ctx context.Context, source database.Source, request Request) ([]Permission, error) {
	const statement = `
		SELECT DISTINCT g.role
		FROM scopes s
		JOIN grants g ON g.workspace_id = s.workspace_id AND g.scope_id = ANY (s.lineage)
		WHERE s.workspace_id = $1
			AND (s.id = $2 OR ($2 = '00000000-0000-0000-0000-000000000000' AND s.kind = 'root'))
			AND g.subject_id = $3
			AND (g.environment_id IS NULL OR g.environment_id = $4)
			AND ($4::uuid IS NULL OR EXISTS (SELECT 1 FROM environments e WHERE e.workspace_id = $1 AND e.id = $4))`

	subject := Current(ctx).ID

	rows, err := source.Query(ctx, statement, request.Workspace, request.Scope, subject, request.Environment)

	if err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	granted, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		return nil, fmt.Errorf("read grants: %w", err)
	}

	var held []Permission

	for _, role := range granted {
		held = append(held, Permissions(role)...)
	}

	slices.Sort(held)

	return slices.Compact(held), nil
}

// Anywhere allows an action that needs the permission at any scope in the workspace.
func Anywhere(ctx context.Context, source database.Source, workspace uuid.UUID, permission Permission) error {
	const statement = `
		SELECT count(*) > 0, coalesce(bool_or(role = ANY ($3)), false)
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

// Clause returns an SQL condition that keeps rows the principal may act on. Scope and environment are trusted SQL
// expressions naming the row's columns. Use "NULL::uuid" as the environment for rows that affect all environments. The
// condition uses parameters first, the principal's ID, and first+1, the result of Roles.
func Clause(scope string, environment string, first int) string {
	subject := "$" + strconv.Itoa(first)
	roles := "$" + strconv.Itoa(first+1)

	return `EXISTS (
		SELECT 1 FROM grants held JOIN scopes covered ON covered.workspace_id = held.workspace_id
		WHERE covered.id = ` + scope + ` AND held.scope_id = ANY (covered.lineage)
			AND held.subject_id = ` + subject + ` AND held.role = ANY (` + roles + `)
			AND (held.environment_id IS NULL OR held.environment_id = ` + environment + `))`
}

// Visible returns an SQL condition for scopes the principal is granted or that contain one they are granted. Scope is
// a trusted alias of the scopes table and position is the parameter holding the principal's ID.
func Visible(scope string, position int) string {
	return `EXISTS (
		SELECT 1 FROM grants held JOIN scopes covered ON covered.id = held.scope_id
		WHERE held.subject_id = $` + strconv.Itoa(position) + ` AND held.workspace_id = ` + scope + `.workspace_id
			AND (covered.id = ANY (` + scope + `.lineage) OR ` + scope + `.id = ANY (covered.lineage)))`
}

func sees(ctx context.Context, source database.Source, request Request) (bool, error) {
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
