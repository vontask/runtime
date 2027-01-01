package governance

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

// Detection is what the policies of one place add to the built-in recognition of credentials.
type Detection struct {
	// Rules are ordered. The last one that matches decides.
	Rules []protocol.DetectionRule

	Intake generated.DetectionIntake
}

// ResolveDetection combines the detection policies of every place with a constant number of queries. The application
// may be any scope. Without an environment, a place takes only policies that cover every environment. An instance makes
// no difference, because no detection policy can be limited to one.
func ResolveDetection(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	places []LoopPlace,
) (map[LoopPlace]Detection, error) {
	scopes := make([]uuid.UUID, len(places))

	for index, place := range places {
		scopes[index] = place.Application
	}

	slices.SortFunc(scopes, func(left uuid.UUID, right uuid.UUID) int {
		return slices.Compare(left[:], right[:])
	})

	book, err := loadRules(ctx, source, workspace, slices.Compact(scopes), generated.PolicyDetection)

	if err != nil {
		return nil, err
	}

	shared := map[LoopPlace]Detection{}
	resolved := make(map[LoopPlace]Detection, len(places))

	for _, place := range places {
		common := LoopPlace{Application: place.Application, Environment: place.Environment}
		detection, known := shared[common]

		if !known {
			policies := book.coverPlace(
				generated.PolicyDetection, common.Application, optionalValue(common.Environment), nil,
			)

			detection = Detection{Rules: deriveRules(policies), Intake: chooseIntake(policies)}
			shared[common] = detection
		}

		resolved[place] = detection
	}

	return resolved, nil
}

// placedRule is a detection rule with the force of the policy that holds it.
type placedRule struct {
	generated.DetectionRule

	mandatory bool
}

// collectDetection adds up the rules of policies that are ordered from the most specific. A secret rule of a mandatory
// policy moves to the end, where no other rule can undo it.
func collectDetection(policies []policy) []placedRule {
	var rules, final []placedRule

	for _, policy := range slices.Backward(policies) {
		for _, rule := range *policy.settings.Detection.Rules {
			placed := placedRule{DetectionRule: rule, mandatory: policy.settings.Mandatory}

			if placed.mandatory && rule.Treatment == generated.TreatmentSecret {
				final = append(final, placed)
			} else {
				rules = append(rules, placed)
			}
		}
	}

	return append(rules, final...)
}

func deriveRules(policies []policy) []protocol.DetectionRule {
	var derived []protocol.DetectionRule

	for _, rule := range collectDetection(policies) {
		added := protocol.DetectionRule{
			Pattern:   rule.Pattern,
			Ordinary:  rule.Treatment == generated.TreatmentOrdinary,
			Mandatory: rule.mandatory,
		}

		if rule.Key != nil {
			added.Key = *rule.Key
		}

		if rule.Variable != nil {
			added.Variable = *rule.Variable
		}

		derived = append(derived, added)
	}

	return derived
}

// chooseIntake takes the choice of the most specific policy that has one, unless a mandatory policy protects.
func chooseIntake(policies []policy) generated.DetectionIntake {
	var chosen *generated.DetectionIntake

	for _, policy := range policies {
		intake := policy.settings.Detection.Intake

		if intake == nil {
			continue
		}

		if policy.settings.Mandatory && *intake == generated.IntakeProtect {
			return generated.IntakeProtect
		}

		if chosen == nil {
			chosen = intake
		}
	}

	if chosen == nil {
		return generated.IntakeProtect
	}

	return *chosen
}

// combineDetection describes the result for a response, and returns nil without policies.
func combineDetection(policies []policy) *generated.DetectionSettings {
	if len(policies) == 0 {
		return nil
	}

	intake, rules := chooseIntake(policies), []generated.DetectionRule{}

	for _, rule := range collectDetection(policies) {
		rules = append(rules, rule.DetectionRule)
	}

	return &generated.DetectionSettings{Rules: &rules, Intake: &intake}
}

// completeDetection checks the rules. An intake that was left out stays absent, because a policy above may decide it.
func completeDetection(given generated.DetectionSettings) (generated.DetectionSettings, error) {
	complete := given

	fillValue(&complete.Rules, []generated.DetectionRule{})

	if len(*complete.Rules) == 0 && complete.Intake == nil {
		return given, fault.Invalid("A detection policy needs at least one rule or an intake.")
	}

	for _, rule := range *complete.Rules {
		if !protocol.ValidPattern(rule.Pattern) {
			return given, fault.Invalid(fmt.Sprintf("The detection pattern %q is not valid.", rule.Pattern))
		}

		if strings.TrimSpace(rule.Reason) == "" {
			return given, fault.Invalid(fmt.Sprintf("The detection rule for %q needs a reason.", rule.Pattern))
		}

		if rule.Variable == nil {
			continue
		}

		if rule.Treatment != generated.TreatmentSecret {
			return given, fault.Invalid("Only a secret rule can name a variable.")
		}

		reserved := slices.Contains(resolve.ReservedVariableNames(), *rule.Variable)

		if reserved || !resolve.ValidVariableName(*rule.Variable) {
			return given, fault.Invalid(fmt.Sprintf("The variable name %q cannot be used.", *rule.Variable))
		}
	}

	return complete, nil
}

// checkIntake refuses to weaken the protection of a mandatory policy, which would prevail anyway.
func checkIntake(floors []policy, chosen generated.DetectionSettings) error {
	if chosen.Intake == nil || *chosen.Intake != generated.IntakeWarn {
		return nil
	}

	for _, floor := range floors {
		if intake := floor.settings.Detection.Intake; intake != nil && *intake == generated.IntakeProtect {
			return refuseFixed(floor, []string{"intake"}, "A mandatory policy that covers this place fixes %s to protect.")
		}
	}

	return nil
}

// admitDetection checks what a detection policy needs besides policy.manage. An exception lets everyone who reads the
// configuration read the value, so nobody may grant that without being allowed to read it.
func admitDetection(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, changed policy) error {
	chosen := changed.settings.Detection

	if chosen == nil {
		return nil
	}

	exempting := slices.ContainsFunc(*chosen.Rules, func(rule generated.DetectionRule) bool {
		return rule.Treatment == generated.TreatmentOrdinary
	})

	if !exempting {
		return nil
	}

	return access.Require(ctx, tx, access.Request{
		Workspace:   workspace,
		Permission:  access.SecretDeclassify,
		Scope:       changed.scope,
		Environment: changed.environment,
	})
}
