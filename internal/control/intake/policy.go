package intake

import (
	"context"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/protocol"
)

// Location is where the policy for some content is looked up. Content without an environment applies to all of them.
type Location struct {
	Scope uuid.UUID

	Environment uuid.UUID
}

// Locate returns the location of an entry, whose environment may be nil.
func Locate(scope uuid.UUID, environment *uuid.UUID) Location {
	if environment == nil {
		return Location{Scope: scope}
	}

	return Location{Scope: scope, Environment: *environment}
}

// Policy is what applies at one location. The zero value stands for no policy: built-in detection that needs decisions.
type Policy struct {
	Rules []protocol.DetectionRule

	// Warn turns every finding into a warning.
	Warn bool
}

// Policies finds the detection policies of locations, with inheritance and mandatory settings already applied.
type Policies interface {
	ResolveIntake(
		ctx context.Context,
		source database.Source,
		workspace uuid.UUID,
		locations []Location,
	) (map[Location]Policy, error)
}

// Resolve returns the policy of one location. Without policies, built-in detection is in force everywhere.
func Resolve(
	ctx context.Context,
	policies Policies,
	source database.Source,
	workspace uuid.UUID,
	location Location,
) (Policy, error) {
	if policies == nil {
		return Policy{}, nil
	}

	found, err := policies.ResolveIntake(ctx, source, workspace, []Location{location})

	return found[location], err
}
