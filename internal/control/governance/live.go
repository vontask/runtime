package governance

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Subscriptions tells the fleet where loop policies apply published configuration. Like Gate, it keeps no state.
type Subscriptions struct{}

var _ fleet.Subscriptions = Subscriptions{}

// List implements fleet.Subscriptions.
func (subscriptions Subscriptions) List(ctx context.Context, source database.Source) ([]uuid.UUID, error) {
	const statement = `
		SELECT DISTINCT workspace_id FROM policies WHERE kind = 'loop' AND deleted_at IS NULL ORDER BY workspace_id`

	rows, err := source.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("list workspaces with loop policies: %w", err)
	}

	workspaces, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return nil, fmt.Errorf("list workspaces with loop policies: %w", err)
	}

	return workspaces, nil
}

// Select implements fleet.Subscriptions. A deployment reaches every instance of an application, so a policy that covers
// only one instance does not decide here.
func (subscriptions Subscriptions) Select(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	places []fleet.Place,
) (map[fleet.Place]fleet.Selector, error) {
	if len(places) == 0 {
		return nil, nil
	}

	wanted := make([]LoopPlace, len(places))

	for index, place := range places {
		wanted[index] = LoopPlace{Application: place.Application, Environment: place.Environment}
	}

	policies, err := ResolveLoop(ctx, source, workspace, wanted)

	if err != nil {
		return nil, err
	}

	selected := map[fleet.Place]fleet.Selector{}

	for index, place := range places {
		policy := policies[wanted[index]]

		if !slices.ContainsFunc(policy.Rules, LoopRule.applies) {
			continue
		}

		selected[place] = func(path string) bool {
			rule, found := policy.Match(path)

			return found && rule.applies()
		}
	}

	return selected, nil
}

// applies reports whether published changes of the rule's paths are deployed without a request.
func (rule LoopRule) applies() bool {
	return *rule.Settings.Apply == generated.ApplyLive && *rule.Settings.Mode != generated.LoopDisabled
}
