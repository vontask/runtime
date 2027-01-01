package governance

import (
	"context"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
)

// Intake gives the domains that accept content the detection policies of the places that receive it.
type Intake struct{}

var _ intake.Policies = Intake{}

func (Intake) ResolveIntake(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	locations []intake.Location,
) (map[intake.Location]intake.Policy, error) {
	places := make([]LoopPlace, len(locations))

	for index, location := range locations {
		places[index] = LoopPlace{Application: location.Scope, Environment: location.Environment}
	}

	detections, err := ResolveDetection(ctx, source, workspace, places)

	if err != nil {
		return nil, protectReading(err)
	}

	policies := make(map[intake.Location]intake.Policy, len(locations))

	for index, location := range locations {
		found := detections[places[index]]
		policies[location] = intake.Policy{Rules: found.Rules, Warn: found.Intake == generated.IntakeWarn}
	}

	return policies, nil
}
