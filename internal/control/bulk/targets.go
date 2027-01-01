package bulk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// targetsMost is how many instances one operation can have.
const targetsMost = 5000

// target is an instance of a selection.
type target struct {
	instance uuid.UUID

	name string

	application uuid.UUID

	title string

	environment uuid.UUID

	// controlled reports whether the caller may command it now. The command itself checks that again.
	controlled bool

	// reasons names the groups and applications of the selection that hold it directly.
	reasons []string
}

// targets is what a selection resolved to for one caller.
type targets struct {
	items []target

	// incomplete reports instances that the caller cannot read. They are not targets.
	incomplete bool

	summary generated.BulkSummary
}

// resolve finds the instances of a selection in one consistent read, ordered by name.
func resolve(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	selection generated.BulkSelection,
) (targets, error) {
	statement := `
		WITH RECURSIVE below (id) AS (
			SELECT unnest($6::uuid[]) UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), named AS MATERIALIZED (
			SELECT s.id, CASE WHEN ` + access.ScopedNameable(ctx, "s", 2) + ` THEN s.name END AS name
			FROM below b JOIN scopes s ON s.id = b.id
		), held AS (
			SELECT m.instance_id, array_agg(DISTINCT n.name) FILTER (WHERE n.name IS NOT NULL) AS reasons
			FROM named n JOIN group_matches m ON m.group_id = n.id GROUP BY m.instance_id
		), found AS (
			SELECT i.id, i.name, i.application_id, i.environment_id, coalesce(h.reasons, '{}') AS reasons,
				` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 2) + ` AS seen,
				` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 4) + ` AS controlled
			FROM instances i LEFT JOIN held h ON h.instance_id = i.id
			WHERE i.workspace_id = $1 AND i.removed_at IS NULL
				AND ($8 OR h.instance_id IS NOT NULL OR i.id = ANY ($7::uuid[]))
				AND ($9::uuid[] IS NULL OR i.application_id = ANY ($9))
				AND ($10::uuid[] IS NULL OR i.environment_id = ANY ($10))
				AND ($11::text[] IS NULL OR i.provider = ANY ($11))
				AND ($12::jsonb IS NULL OR i.labels @> $12)
				AND strpos(lower(i.name), lower($13)) > 0
		)
		SELECT f.id, f.name, f.application_id, a.name, f.environment_id, f.reasons, f.controlled, f.seen
		FROM found f JOIN scopes a ON a.id = f.application_id
		ORDER BY f.seen DESC, f.name, f.id LIMIT $14`

	var found targets
	var scopes, instances []uuid.UUID
	var filter generated.BulkFilter

	if selection.ScopeIds != nil {
		scopes = *selection.ScopeIds
	}

	if selection.InstanceIds != nil {
		instances = *selection.InstanceIds
	}

	if selection.Filter != nil {
		filter = *selection.Filter
	}

	names, err := nameScopes(ctx, source, workspace, scopes)

	if err != nil {
		return found, err
	}

	found.summary = generated.BulkSummary{Filter: selection.Filter, Instances: len(instances), Names: names}

	caller := access.Subject(ctx)
	everything := len(scopes)+len(instances) == 0
	search := ""

	if filter.Search != nil {
		search = *filter.Search
	}

	rows, err := source.Query(
		ctx, statement, workspace, caller, access.Allowed(ctx, access.InstanceRead), caller, access.Allowed(ctx, access.InstanceControl),
		scopes, instances, everything, filter.ApplicationIds, filter.EnvironmentIds, filter.Providers, filter.Labels, search,
		targetsMost+1,
	)

	if err != nil {
		return found, fmt.Errorf("resolve targets: %w", err)
	}

	defer rows.Close()

	for rows.Next() {
		var item target
		var seen bool

		err := rows.Scan(
			&item.instance, &item.name, &item.application, &item.title, &item.environment, &item.reasons, &item.controlled,
			&seen,
		)

		if err != nil {
			return found, fmt.Errorf("resolve targets: %w", err)
		}

		if seen {
			found.items = append(found.items, item)
		} else {
			found.incomplete = true
		}
	}

	if err := rows.Err(); err != nil {
		return found, fmt.Errorf("resolve targets: %w", err)
	}

	if len(found.items) > targetsMost {
		return found, fault.Unprocessable(
			"too_many_targets", fmt.Sprintf("Choose at most %d instances. A filter can divide them.", targetsMost),
		)
	}

	return found, checkNamed(found.items, instances, selection.Filter != nil)
}

// nameScopes returns the names of the chosen scopes, and fails when the caller cannot see one of them.
func nameScopes(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	scopes []uuid.UUID,
) ([]string, error) {
	statement := `
		SELECT s.name FROM scopes s WHERE s.workspace_id = $1 AND s.id = ANY ($3) AND ` + access.ScopedNameable(ctx, "s", 2) + `
		ORDER BY lower(s.name), s.id`

	if len(scopes) == 0 {
		return []string{}, nil
	}

	rows, err := source.Query(ctx, statement, workspace, access.Subject(ctx), scopes)

	if err != nil {
		return nil, fmt.Errorf("read chosen scopes: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		return nil, fmt.Errorf("read chosen scopes: %w", err)
	}

	if len(names) != len(scopes) {
		return nil, fault.Missing("scope")
	}

	return names, nil
}

// checkNamed fails when an instance that was named is not a target. A filter leaves some out on purpose.
func checkNamed(items []target, instances []uuid.UUID, filtered bool) error {
	if filtered || len(instances) == 0 {
		return nil
	}

	present := make(map[uuid.UUID]bool, len(items))

	for _, item := range items {
		present[item.instance] = true
	}

	for _, id := range instances {
		if !present[id] {
			return fault.Missing("instance")
		}
	}

	return nil
}

// digest identifies exactly these instances, in any order.
func digest(items []target) string {
	identifiers := make([]string, len(items))

	for index, item := range items {
		identifiers[index] = item.instance.String()
	}

	slices.Sort(identifiers)

	sum := sha256.Sum256([]byte(strings.Join(identifiers, "\n")))

	return hex.EncodeToString(sum[:])
}

// spread orders the targets so that a batch takes a few instances of every application and not one application whole.
func spread(items []target) []target {
	type place struct {
		application uuid.UUID

		environment uuid.UUID
	}

	turns := make(map[uuid.UUID]int, len(items))
	counts := map[place]int{}

	for _, item := range items {
		key := place{application: item.application, environment: item.environment}
		turns[item.instance] = counts[key]
		counts[key]++
	}

	ordered := slices.Clone(items)

	slices.SortStableFunc(ordered, func(first target, second target) int {
		return turns[first.instance] - turns[second.instance]
	})

	return ordered
}
