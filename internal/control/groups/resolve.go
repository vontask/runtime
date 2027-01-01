package groups

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
)

// ScopeInstance is one active instance resolved from a scope, with the environment and name that its consumers record.
type ScopeInstance struct {
	ID uuid.UUID

	Application uuid.UUID

	Environment uuid.UUID

	Name string

	Ordinal int
}

// ResolveInstances returns every active instance that a scope covers through homes, included members, or rules.
func ResolveInstances(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scope uuid.UUID,
) ([]ScopeInstance, error) {
	const statement = `
		WITH RECURSIVE below (id) AS (
			SELECT $2::uuid UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		)
		SELECT DISTINCT i.id, i.application_id, i.environment_id, i.name, i.ordinal
		FROM below b JOIN group_matches m ON m.group_id = b.id
		JOIN instances i ON i.id = m.instance_id
		WHERE i.workspace_id = $1 AND i.removed_at IS NULL
		ORDER BY i.name, i.id`

	rows, err := source.Query(ctx, statement, workspace, scope)

	if err != nil {
		return nil, fmt.Errorf("resolve scope instances: %w", err)
	}

	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ScopeInstance, error) {
		var item ScopeInstance
		err := row.Scan(&item.ID, &item.Application, &item.Environment, &item.Name, &item.Ordinal)

		return item, err
	})

	if err != nil {
		return nil, fmt.Errorf("resolve scope instances: %w", err)
	}

	return items, nil
}
