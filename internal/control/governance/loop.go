package governance

import (
	"context"
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// This file stands in for loop policies, which another change adds to this package with the same declarations. Until
// then no policy of that kind can exist, so no place has one.

// LoopPlace is where Loop policy applies. Instance is zero for the application as a whole.
type LoopPlace struct {
	Application uuid.UUID

	Environment uuid.UUID

	Instance uuid.UUID
}

// LoopRule is one policy as it applies to matching paths. Every setting is filled in.
type LoopRule struct {
	ID uuid.UUID

	Version int

	Pattern string

	Mandatory bool

	Settings generated.LoopSettings
}

// LoopPolicy holds the rules of one place, most specific first, with mandatory settings already applied.
type LoopPolicy struct {
	Rules []LoopRule
}

// Match returns the rule that decides a path.
func (policy LoopPolicy) Match(path string) (LoopRule, bool) {
	for _, rule := range policy.Rules {
		if rule.Pattern == "" || matchPath(rule.Pattern, path) {
			return rule, true
		}
	}

	return LoopRule{}, false
}

// LoopStandIn answers instead of stored policies until there are any. Only tests set it.
var LoopStandIn atomic.Pointer[func(place LoopPlace) LoopPolicy]

// ResolveLoop returns the policy that is in effect at each place now.
func ResolveLoop(
	_ context.Context,
	_ database.Source,
	_ uuid.UUID,
	places []LoopPlace,
) (map[LoopPlace]LoopPolicy, error) {
	policies := make(map[LoopPlace]LoopPolicy, len(places))

	for _, place := range places {
		policies[place] = LoopPolicy{}

		if stand := LoopStandIn.Load(); stand != nil {
			policies[place] = (*stand)(place)
		}
	}

	return policies, nil
}
