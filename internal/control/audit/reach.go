package audit

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

// concerning continues matching with the records that concern a group, its members, or one instance. Parameter 14 says
// whether this applies, and parameters 15 to 19 hold a reach.
const concerning = `
	AND (NOT $14::boolean OR $15::uuid = ANY (coalesce(s.lineage, a.lineage)) OR a.scope_id = ANY ($16::uuid[])
		OR EXISTS (
			SELECT 1 FROM unnest($17::uuid[], $18::uuid[]) AS part (application, environment)
			WHERE a.scope_id = part.application AND a.environment_id = part.environment
		)
		OR (a.resource_kind = 'instance' AND a.resource_id = ANY ($19::uuid[]))
		OR a.operation_id IN (SELECT o.id FROM operations o WHERE o.instance_id = ANY ($19::uuid[])))`

// reach is what a group or an instance covers at the moment of the request. It only selects among the records that the
// caller may read in any case.
type reach struct {
	home *uuid.UUID

	scopes []uuid.UUID

	applications, environments []uuid.UUID

	instances []uuid.UUID
}

func (reach *reach) arguments() []any {
	if reach == nil {
		return []any{false, nil, nil, nil, nil, nil}
	}

	return []any{true, reach.home, reach.scopes, reach.applications, reach.environments, reach.instances}
}

// resolve reads what the chosen group or instance covers. A group that the caller cannot see is missing, because the
// selection would otherwise tell them its members.
func (filter *filter) resolve(ctx context.Context, source database.Source, workspace uuid.UUID) error {
	if filter.group != nil && filter.instance != nil {
		return fault.Invalid("Choose either a group or an instance.")
	}

	if filter.instance != nil {
		filter.reach = &reach{instances: []uuid.UUID{*filter.instance}}

		return nil
	}

	if filter.group == nil {
		return nil
	}

	found, err := readReach(ctx, source, workspace, *filter.group)

	filter.reach = found

	return err
}

func readReach(ctx context.Context, source database.Source, workspace, group uuid.UUID) (*reach, error) {
	const below = `
		WITH RECURSIVE below (id) AS (
			SELECT $1::uuid UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		)
		SELECT array_agg(id) FROM below`

	const members = `
		SELECT application_id, environment_id, instance_id FROM included_members($1)
		WHERE environment_id IS NOT NULL OR instance_id IS NOT NULL`

	visible := "SELECT s.kind FROM scopes s WHERE s.workspace_id = $1 AND s.id = $3 AND " + access.Nameable("s", 2)

	var kind string

	err := source.QueryRow(ctx, visible, workspace, access.Current(ctx).ID, group).Scan(&kind)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fault.Missing("group")
	}

	if err != nil {
		return nil, fmt.Errorf("find group: %w", err)
	}

	if kind != "group" {
		return nil, fault.Invalid("Choose a group. For anything else, filter by its scope.")
	}

	found := &reach{home: &group}

	if err := source.QueryRow(ctx, below, group).Scan(&found.scopes); err != nil {
		return nil, fmt.Errorf("read groups inside: %w", err)
	}

	rows, err := source.Query(ctx, members, group)

	if err != nil {
		return nil, fmt.Errorf("read included members: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var application uuid.UUID
		var environment, instance *uuid.UUID

		if err := rows.Scan(&application, &environment, &instance); err != nil {
			return nil, fmt.Errorf("read included members: %w", err)
		}

		if instance != nil {
			found.instances = append(found.instances, *instance)

			continue
		}

		found.applications = append(found.applications, application)
		found.environments = append(found.environments, *environment)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read included members: %w", err)
	}

	return found, nil
}
