package governance

// This file stands in for the loop policies of this package and is replaced by them. It keeps only what other code
// calls, and no place has a rule until then.

import (
	"context"
	"path"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
)

// LoopPlace is an application in an environment, or one instance of it when Instance is not zero.
type LoopPlace struct {
	Application uuid.UUID

	Environment uuid.UUID

	Instance uuid.UUID
}

// LoopRule is one policy as it applies to matching paths.
type LoopRule struct {
	ID uuid.UUID

	Version int

	Pattern string

	Mandatory bool

	Settings LoopSettings
}

// LoopSettings are the settings of a rule that code outside this file reads.
type LoopSettings struct {
	Mode string

	Apply string
}

// LoopPolicy decides every path of one place. It has no rules where no loop policy applies.
type LoopPolicy struct {
	Rules []LoopRule
}

// Match returns the rule that decides a path, or false when Loop leaves the path alone.
func (policy LoopPolicy) Match(name string) (LoopRule, bool) {
	for _, rule := range policy.Rules {
		if matched, _ := path.Match(rule.Pattern, name); matched || rule.Pattern == "" {
			return rule, true
		}
	}

	return LoopRule{}, false
}

// ResolveLoop returns the policy of every place that has one.
func ResolveLoop(
	context.Context,
	database.Source,
	uuid.UUID,
	[]LoopPlace,
) (map[LoopPlace]LoopPolicy, error) {
	return map[LoopPlace]LoopPolicy{}, nil
}
