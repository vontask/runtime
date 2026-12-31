package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// LockGroups makes changes to a workspace's groups, and to the grants on them, take turns until the transaction ends.
// It locks the workspace first, as every other change to somebody's access does, so that the two cannot deadlock.
func LockGroups(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
	if _, err := tx.Exec(ctx, "SELECT 1 FROM workspaces WHERE id = $1 FOR NO KEY UPDATE", workspace); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}

	if _, err := tx.Exec(ctx, "SELECT lock_groups($1)", workspace); err != nil {
		return fmt.Errorf("lock groups: %w", err)
	}

	return nil
}

// SettleGroups compares the grants that reach the groups with what they cover now. Access of an included member that
// has left ends, and a new one waits for approval. Call it after every change to a group, while LockGroups is held.
func SettleGroups(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, groups ...uuid.UUID) error {
	if _, err := tx.Exec(ctx, "SELECT settle_group_access($1, $2, false)", workspace, groups); err != nil {
		return fmt.Errorf("settle access through groups: %w", err)
	}

	return nil
}

// spot is a place that can be compared. The zero environment stands for all of them.
type spot struct {
	scope uuid.UUID

	environment uuid.UUID
}

func locate(place Place) spot {
	found := spot{scope: place.Scope}

	if place.Environment != nil {
		found.environment = *place.Environment
	}

	return found
}

// Warrants holds what the caller may grant at each place, so that many members and grants need only one query. It is
// valid for one transaction.
type Warrants map[spot][]Permission

// Prepare reads what the caller holds at the places that are not known yet.
func (warrants Warrants) Prepare(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	places []Place,
) error {
	const statement = `
		SELECT p.place, g.authority FROM unnest($3::uuid[], $4::uuid[]) WITH ORDINALITY AS p (scope, environment, place)
		JOIN scopes s ON s.workspace_id = $1
			AND (s.id = p.scope OR p.scope = '00000000-0000-0000-0000-000000000000' AND s.kind = 'root')
		JOIN grants g ON g.workspace_id = $1 AND g.subject_id = $2 AND g.scope_id = ANY (s.lineage)
			AND (g.environment_id IS NULL OR g.environment_id = p.environment)`

	var scopes []uuid.UUID
	var environments []*uuid.UUID
	var spots []spot

	for _, place := range places {
		found := locate(place)

		if _, known := warrants[found]; !known {
			warrants[found] = []Permission{}
			spots = append(spots, found)
			scopes = append(scopes, place.Scope)
			environments = append(environments, place.Environment)
		}
	}

	if len(spots) == 0 {
		return nil
	}

	rows, err := source.Query(ctx, statement, workspace, Current(ctx).ID, scopes, environments)

	if err != nil {
		return fmt.Errorf("read what the caller may grant: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var place int
		var authority []string

		if err := rows.Scan(&place, &authority); err != nil {
			return fmt.Errorf("read what the caller may grant: %w", err)
		}

		found := spots[place-1]
		warrants[found] = merge(warrants[found], Expand(authority))
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("read what the caller may grant: %w", err)
	}

	return nil
}

// Check fails unless the caller manages access at the place and holds all of the permissions there. Prepare must have
// read the place.
func (warrants Warrants) Check(place Place, permissions []Permission) error {
	held := warrants[locate(place)]

	if len(held) == 0 {
		return fault.Missing("scope")
	}

	return Delegate(held, permissions)
}

// Holds reports whether the caller has a permission at a place that Prepare has read.
func (warrants Warrants) Holds(place Place, permission Permission) bool {
	return slices.Contains(warrants[locate(place)], permission)
}

// Delegate allows handing out permissions only to somebody who manages access and holds all of them.
func Delegate(held []Permission, permissions []Permission) error {
	if !slices.Contains(held, AccessManage) {
		return fault.Forbidden("You need the " + string(AccessManage) + " permission here.")
	}

	for _, permission := range permissions {
		if !slices.Contains(held, permission) {
			return fault.Forbidden("You cannot grant " + string(permission) + " because you do not hold it here.")
		}
	}

	return nil
}
