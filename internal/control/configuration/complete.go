package configuration

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/resolve"
)

// loadProviders returns the provider of every target among the given ones.
func loadProviders(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	targets []target,
) (map[target]string, error) {
	const statement = `
		SELECT application_id, environment_id, provider FROM targets
		WHERE workspace_id = $1 AND application_id = ANY($2)`

	applications := make([]uuid.UUID, len(targets))

	for index, item := range targets {
		applications[index] = item.scope
	}

	rows, err := source.Query(ctx, statement, workspace, applications)

	if err != nil {
		return nil, fmt.Errorf("read target providers: %w", err)
	}

	providers := map[target]string{}

	var chosen target
	var provider string

	_, err = pgx.ForEachRow(rows, []any{&chosen.scope, &chosen.environment, &provider}, func() error {
		providers[chosen] = provider

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read target providers: %w", err)
	}

	return providers, nil
}

// describeIncomplete reports an application whose target cannot run its workload. A change introduces the violation
// when it takes the image away, or when the application starts to declare a workload of its own without one. An
// application that already lacked an image is reported without blocking an unrelated publication.
func (snapshot *snapshot) describeIncomplete(
	target target,
	provider string,
	before resolution,
	after resolution,
) []generated.Violation {
	found := resolve.CheckImage(after.result.Manifest.Workload, provider)
	described := snapshot.describeViolations(target, found, nil)
	adopted := declaresWorkload(target, after) && !declaresWorkload(target, before)

	for index := range described {
		described[index].Introduced = before.result.Manifest.Workload.Image != "" || adopted
	}

	return described
}

// declaresWorkload reports whether the application itself contributes to its workload, beyond what it inherits.
func declaresWorkload(target target, resolved resolution) bool {
	return slices.ContainsFunc(resolved.result.Workload, func(origin resolve.Origin) bool {
		return origin.ScopeID == target.scope.String()
	})
}
