package governance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

// LoopPlace is an application in an environment, or one instance of it when Instance is not zero.
type LoopPlace struct {
	Application uuid.UUID

	Environment uuid.UUID

	Instance uuid.UUID
}

// LoopRule is one policy as it applies to matching paths. Its settings are complete, with those that a mandatory policy
// fixes already in place. Rules may share settings, so treat them as read-only.
type LoopRule struct {
	ID uuid.UUID

	Version int

	Pattern string

	// Within must match as well unless it is empty, as in protocol.LoopRule.
	Within string

	// Mandatory is true when a mandatory policy fixes the mode and drift action.
	Mandatory bool

	// Settings leave out discovery, which LoopPolicy combines for all paths.
	Settings generated.LoopSettings
}

// LoopPolicy decides every path of one place. It has no rules where no loop policy applies.
type LoopPolicy struct {
	// Rules are ordered. The first one that covers a path decides it. Settings that concern a whole instance are the
	// same in all of them.
	Rules []LoopRule

	// Discovery holds the rules of every policy, ordered from the workspace to the instance and followed by the
	// exclusions of mandatory policies. The last one that matches a path decides it.
	Discovery []protocol.DiscoveryRule
}

// Match returns the rule that decides a path, or false when Loop leaves the path alone.
func (policy LoopPolicy) Match(path string) (LoopRule, bool) {
	index := slices.IndexFunc(policy.Rules, func(rule LoopRule) bool {
		return protocol.MatchPath(rule.Pattern, path) && protocol.MatchPath(rule.Within, path)
	})

	if index < 0 {
		return LoopRule{}, false
	}

	return policy.Rules[index], true
}

// ResolveLoop combines the loop policies of every place. The number of queries does not depend on that of the places,
// and an application that does not exist is an error.
func ResolveLoop(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	places []LoopPlace,
) (map[LoopPlace]LoopPolicy, error) {
	scopes := make(map[uuid.UUID]struct{}, len(places))
	resolved := make(map[LoopPlace]LoopPolicy, len(places))

	for _, place := range places {
		scopes[place.Application] = struct{}{}
	}

	applications := make([]uuid.UUID, 0, len(scopes))

	for scope := range scopes {
		applications = append(applications, scope)
	}

	book, err := loadRules(ctx, source, workspace, applications, generated.PolicyLoop)

	if err != nil {
		return nil, err
	}

	exceptions := map[uuid.UUID]struct{}{}

	for _, policy := range book.policies {
		if policy.instance != nil {
			exceptions[*policy.instance] = struct{}{}
		}
	}

	// Instances without a policy of their own share the result of their application and environment.
	shared := map[LoopPlace]LoopPolicy{}

	for _, place := range places {
		common := place

		if _, exceptional := exceptions[place.Instance]; !exceptional {
			common.Instance = uuid.Nil
		}

		policy, known := shared[common]

		if !known {
			policy = combineLoop(book.coverPlace(
				generated.PolicyLoop, common.Application, &common.Environment, optionalValue(common.Instance),
			))
			shared[common] = policy
		}

		resolved[place] = policy
	}

	return resolved, nil
}

// combineLoop turns the policies of a place, most specific first, into rules that need no knowledge of each other. For
// any path, the most specific policy decides and the outermost mandatory one fixes some of its settings. Where a
// mandatory policy covers only a part of another policy's paths, that part becomes a rule of its own before the rest.
func combineLoop(policies []policy) LoopPolicy {
	if len(policies) == 0 {
		return LoopPolicy{}
	}

	var mandatory []policy
	var combined LoopPolicy

	for _, policy := range slices.Backward(policies) {
		if policy.settings.Mandatory {
			mandatory = append(mandatory, policy)
		}
	}

	combined.Discovery = collectDiscovery(policies)

	whole := chooseWhole(policies, mandatory)

	for _, policy := range policies {
		settled := false

		for _, fixed := range mandatory {
			rule := blendRule(policy, &fixed, whole)
			settled = fixed.path == "" || fixed.path == policy.path

			if !settled && policy.path == "" {
				rule.Pattern = fixed.path
			} else if !settled {
				rule.Within = fixed.path
			}

			combined.Rules = append(combined.Rules, rule)

			if settled {
				break
			}
		}

		if !settled {
			combined.Rules = append(combined.Rules, blendRule(policy, nil, whole))
		}

		// Nothing is left for a less specific policy.
		if policy.path == "" {
			break
		}
	}

	return combined
}

// collectDiscovery adds up the discovery rules of policies that are ordered from the most specific. An exclusion of a
// mandatory policy moves to the end, where no other rule can undo it.
func collectDiscovery(policies []policy) []protocol.DiscoveryRule {
	var rules, final []protocol.DiscoveryRule

	for _, policy := range slices.Backward(policies) {
		discovery := policy.settings.Loop.Discovery

		if discovery == nil {
			continue
		}

		for _, rule := range discovery.Rules {
			added := protocol.DiscoveryRule{Pattern: rule.Pattern, Exclude: *rule.Exclude, Content: *rule.Content, Adopt: *rule.Adopt}

			if added.Exclude && policy.settings.Mandatory {
				final = append(final, added)
			} else {
				rules = append(rules, added)
			}
		}
	}

	return append(rules, final...)
}

// describeDiscovery is the reverse of collectDiscovery for a response, and nil without rules.
func describeDiscovery(rules []protocol.DiscoveryRule) *generated.LoopDiscovery {
	if len(rules) == 0 {
		return nil
	}

	described := generated.LoopDiscovery{Rules: make([]generated.LoopDiscoveryRule, len(rules))}

	for index, rule := range rules {
		described.Rules[index] = generated.LoopDiscoveryRule{
			Pattern: rule.Pattern, Exclude: &rule.Exclude, Content: &rule.Content, Adopt: &rule.Adopt,
		}
	}

	return &described
}

// chooseWhole returns the settings that concern a whole instance. They come from the most specific policy without a
// path, because a policy for a few files says nothing about the rest. Every mandatory policy limits them.
func chooseWhole(policies []policy, mandatory []policy) generated.LoopSettings {
	index := max(0, slices.IndexFunc(policies, func(policy policy) bool {
		return policy.path == ""
	}))

	whole := *policies[index].settings.Loop

	for _, floor := range mandatory {
		limits := floor.settings.Loop

		if *limits.FreshnessHours < *whole.FreshnessHours {
			whole.FreshnessHours = limits.FreshnessHours
		}

		if weakerResponse(*whole.Noncompliance, *limits.Noncompliance) {
			whole.Noncompliance = limits.Noncompliance
		}
	}

	return whole
}

func blendRule(chosen policy, fixed *policy, whole generated.LoopSettings) LoopRule {
	rule := LoopRule{ID: chosen.id, Version: chosen.version, Pattern: chosen.path, Settings: *chosen.settings.Loop}

	settings := &rule.Settings

	settings.Loss = whole.Loss
	settings.FreshnessHours = whole.FreshnessHours
	settings.Noncompliance = whole.Noncompliance
	settings.Discovery = nil

	if fixed != nil {
		imposed := fixed.settings.Loop

		rule.Mandatory = true

		settings.Mode = imposed.Mode
		settings.Drift = imposed.Drift
		settings.ToleranceMinutes = imposed.ToleranceMinutes
		settings.FollowUp = imposed.FollowUp
	}

	return rule
}

// responses lists the actions for noncompliance from the weakest to the strongest.
var responses = []generated.LoopResponse{
	generated.NoncomplianceContinue, generated.NoncomplianceEscalate, generated.NoncomplianceQuarantine,
	generated.NoncomplianceShutdown,
}

// weakerResponse reports whether one response to noncompliance is weaker than another, or as strong but later.
func weakerResponse(left generated.LoopNoncompliance, right generated.LoopNoncompliance) bool {
	weaker, stronger := slices.Index(responses, left.Action), slices.Index(responses, right.Action)

	if weaker != stronger || left.AfterMinutes == nil || right.AfterMinutes == nil {
		return weaker < stronger
	}

	return *left.AfterMinutes > *right.AfterMinutes
}

// checkFixed refuses settings that the mandatory policies above, most specific first, would replace.
func checkFixed(floors []policy, chosen generated.LoopSettings) error {
	if len(floors) == 0 {
		return nil
	}

	outermost := floors[len(floors)-1]
	imposed := outermost.settings.Loop

	var fields []string

	for _, setting := range []struct {
		name string
		same bool
	}{
		{"mode", *chosen.Mode == *imposed.Mode},
		{"drift", *chosen.Drift == *imposed.Drift},
		{"toleranceMinutes", equalValues(chosen.ToleranceMinutes, imposed.ToleranceMinutes)},
		{"followUp", *chosen.FollowUp == *imposed.FollowUp},
	} {
		if !setting.same {
			fields = append(fields, setting.name)
		}
	}

	if len(fields) > 0 {
		return refuseFixed(outermost, fields, "A mandatory policy that covers this place fixes other values for %s.")
	}

	for _, floor := range floors {
		limits := floor.settings.Loop

		if *chosen.FreshnessHours > *limits.FreshnessHours {
			fields = append(fields, "freshnessHours")
		}

		if weakerResponse(*chosen.Noncompliance, *limits.Noncompliance) {
			fields = append(fields, "noncompliance")
		}

		if len(fields) > 0 {
			return refuseFixed(floor, fields, "A mandatory policy that covers this place is stricter about %s.")
		}
	}

	return nil
}

func refuseFixed(floor policy, fields []string, message string) error {
	return fault.Conflict("mandatory_policy", fmt.Sprintf(message, strings.Join(fields, ", "))).
		Detailed(map[string]any{"policyId": floor.id, "version": floor.version, "fields": fields})
}

func equalValues[Value comparable](left *Value, right *Value) bool {
	if left == nil || right == nil {
		return left == right
	}

	return *left == *right
}

// completeLoop checks the settings of a request against each other and fills in the defaults. The API contract has
// already checked their ranges.
func completeLoop(given generated.LoopSettings) (generated.LoopSettings, error) {
	complete := given

	fillValue(&complete.Mode, generated.LoopObserve)

	if *complete.Mode == generated.LoopAuthoritative {
		fillValue(&complete.Drift, generated.DriftRestore)
	}

	fillValue(&complete.Drift, generated.DriftTolerate)

	if err := checkDrift(complete); err != nil {
		return given, err
	}

	fillValue(&complete.FollowUp, generated.FollowEscalate)
	fillValue(&complete.Destination, generated.DestinationEnvironment)
	fillValue(&complete.Apply, generated.ApplyManual)
	fillValue(&complete.SettleSeconds, 3)
	fillValue(&complete.Representation, generated.RepresentationPatch)
	fillValue(&complete.Credentials, generated.CredentialsProtect)
	fillValue(&complete.Assets, false)
	fillValue(&complete.Volatile, []generated.LoopVolatile{})
	fillValue(&complete.Churn, generated.LoopChurn{Changes: 5, WindowMinutes: 60, QuietMinutes: 30})
	fillValue(&complete.Loss, generated.LoopLoss{Files: 5, Percent: 50})
	fillValue(&complete.FreshnessHours, 24)
	fillValue(&complete.Noncompliance, generated.LoopNoncompliance{Action: generated.NoncomplianceContinue})

	if err := checkVolatile(*complete.Volatile); err != nil {
		return given, err
	}

	response := *complete.Noncompliance

	if response.Action == generated.NoncomplianceContinue {
		response.AfterMinutes = nil
	} else if response.AfterMinutes == nil {
		return given, fault.Invalid("The noncompliance action needs a grace period in afterMinutes.")
	}

	complete.Noncompliance = &response

	if complete.Discovery == nil || len(complete.Discovery.Rules) == 0 {
		complete.Discovery = nil

		return complete, nil
	}

	rules := slices.Clone(complete.Discovery.Rules)

	for index := range rules {
		rule := &rules[index]

		fillValue(&rule.Exclude, false)
		fillValue(&rule.Content, false)
		fillValue(&rule.Adopt, false)

		if !protocol.ValidPattern(rule.Pattern) {
			return given, fault.Invalid(fmt.Sprintf("The discovery pattern %q is not valid.", rule.Pattern))
		}

		if *rule.Exclude && (*rule.Content || *rule.Adopt) {
			return given, fault.Invalid(
				fmt.Sprintf("The discovery rule for %q cannot collect or adopt files that it leaves out.", rule.Pattern),
			)
		}
	}

	complete.Discovery = &generated.LoopDiscovery{Rules: rules}

	return complete, nil
}

func fillValue[Value any](target **Value, value Value) {
	if *target == nil {
		*target = &value
	}
}

func checkDrift(chosen generated.LoopSettings) error {
	mode, drift := *chosen.Mode, *chosen.Drift

	switch {
	case mode == generated.LoopAuthoritative && drift != generated.DriftRestore:
		return fault.Invalid("The authoritative mode always restores. Set the change action to restore, or leave it out.")
	case mode == generated.LoopDisabled && drift != generated.DriftTolerate:
		return fault.Invalid("The disabled mode detects nothing, so the change action can only be tolerate.")
	case chosen.ToleranceMinutes == nil:
		return nil
	case mode == generated.LoopDisabled:
		return fault.Invalid("The disabled mode detects nothing, so it cannot have toleranceMinutes.")
	case drift != generated.DriftTolerate:
		return fault.Invalid("Only the tolerate change action can have a limit in toleranceMinutes.")
	case chosen.FollowUp == nil:
		return fault.Invalid("A limit in toleranceMinutes needs a followUp, which is restore or escalate.")
	default:
		return nil
	}
}

func checkVolatile(rules []generated.LoopVolatile) error {
	for _, rule := range rules {
		if !protocol.ValidPattern(rule.Path) {
			return fault.Invalid(fmt.Sprintf("The volatile path pattern %q is not valid.", rule.Path))
		}

		if strings.TrimSpace(rule.Reason) == "" {
			return fault.Invalid(fmt.Sprintf("The volatile key %q needs a reason.", strings.Join(rule.Key, ".")))
		}

		named := slices.ContainsFunc(rule.Key, func(field string) bool {
			return field != "*"
		})

		if !named {
			return fault.Invalid("A volatile key must name at least one field, because * alone would exclude whole files.")
		}
	}

	return nil
}

func adoptsFiles(settings generated.LoopSettings) bool {
	return settings.Discovery != nil && slices.ContainsFunc(
		settings.Discovery.Rules, func(rule generated.LoopDiscoveryRule) bool { return *rule.Adopt },
	)
}

// adoptsCredentials also accepts a version from before the setting existed.
func adoptsCredentials(settings *generated.LoopSettings) bool {
	return settings != nil && settings.Credentials != nil && *settings.Credentials == generated.CredentialsAdopt
}

// publishesAlone reports whether complete settings can lead to a publication without a person. Adoption counts by
// itself, because the mode that covers an adopted file may come from another policy.
func publishesAlone(settings *generated.LoopSettings) bool {
	return settings != nil && (*settings.Mode == generated.LoopDirect || adoptsFiles(*settings))
}

// locateInstance fills in the environment of the instance that the place is limited to. It reports false when the
// application has no such instance in the environment, and the caller answers only after authorising.
func locateInstance(ctx context.Context, source database.Source, workspace uuid.UUID, place *policy) (bool, error) {
	const find = `
		SELECT environment_id FROM instances
		WHERE workspace_id = $1 AND id = $2 AND application_id = $3 AND removed_at IS NULL
			AND ($4::uuid IS NULL OR environment_id = $4)`

	var environment uuid.UUID

	err := source.QueryRow(ctx, find, workspace, place.instance, place.scope, place.environment).Scan(&environment)

	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read policy instance: %w", err)
	}

	place.environment = &environment

	return true, nil
}

// admitLoop checks what a loop policy needs besides policy.manage. The previous settings are nil for a new policy.
func admitLoop(
	ctx context.Context,
	tx pgx.Tx,
	workspace uuid.UUID,
	changed policy,
	previous *generated.LoopSettings,
) error {
	// An unassigned instance has no agent yet that could say what it supports.
	const find = `
		SELECT EXISTS (
			SELECT 1 FROM instances i
			JOIN scopes s ON s.id = i.application_id
			JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
			WHERE i.workspace_id = $1 AND i.removed_at IS NULL AND $2 = ANY (s.lineage)
				AND ($3::uuid IS NULL OR i.environment_id = $3) AND ($4::uuid IS NULL OR i.id = $4)
				AND NOT p.capabilities @> $5::text[])`

	chosen := changed.settings.Loop

	if chosen == nil {
		return nil
	}

	if chosen.Discovery != nil && changed.path != "" {
		return fault.Invalid(
			"A policy limited to a path cannot have discovery rules. Add them to a policy without a path.",
		)
	}

	if adoptsFiles(*chosen) && changed.environment == nil {
		return fault.Invalid("Only a policy limited to an environment or an instance can adopt files.")
	}

	if adoptsCredentials(chosen) && changed.environment == nil {
		return fault.Invalid("Only a policy limited to an environment or an instance can adopt credentials.")
	}

	// Such a policy lets Loop publish or store secrets, so nobody may hand out an authority that they lack.
	for _, demand := range []struct {
		permission access.Permission
		needed     bool
	}{
		{access.ConfigPublish, publishesAlone(chosen) || publishesAlone(previous)},
		{access.SecretWrite, adoptsCredentials(chosen) || adoptsCredentials(previous)},
	} {
		if !demand.needed {
			continue
		}

		err := access.Require(ctx, tx, access.Request{
			Workspace:   workspace,
			Permission:  demand.permission,
			Scope:       changed.scope,
			Environment: changed.environment,
		})

		if err != nil {
			return err
		}
	}

	needed := enforcementNeeds(chosen.Noncompliance.Action)

	if len(needed) == 0 {
		return nil
	}

	// An instance placed at the same time then either waits for this policy or is seen here.
	if err := fleet.LockPlacement(ctx, tx, workspace); err != nil {
		return err
	}

	var unable bool

	err := tx.QueryRow(ctx, find, workspace, changed.scope, changed.environment, changed.instance, needed).Scan(&unable)

	if err != nil {
		return fmt.Errorf("read provider capabilities: %w", err)
	}

	if unable {
		return fault.Unprocessable(
			"noncompliance_unsupported", "What an instance that this policy covers runs with cannot enforce that action.",
		)
	}

	return nil
}

// enforcementNeeds lists what a provider must be able to do for the action.
func enforcementNeeds(action generated.LoopResponse) []protocol.Capability {
	switch action {
	case generated.NoncomplianceShutdown:
		return []protocol.Capability{protocol.CapabilityLifecycle}
	case generated.NoncomplianceQuarantine:
		return []protocol.Capability{protocol.CapabilityLifecycle, protocol.CapabilityPorts}
	default:
		return nil
	}
}

// ResolveObligations implements fleet.Obligations.
func ResolveObligations(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	positions []fleet.Position,
) (map[uuid.UUID]fleet.Obligation, error) {
	places := make([]LoopPlace, len(positions))

	for index, position := range positions {
		places[index] = LoopPlace{
			Application: position.Application, Environment: position.Environment, Instance: position.Instance,
		}
	}

	policies, err := ResolveLoop(ctx, source, workspace, places)

	if err != nil {
		return nil, err
	}

	owed := map[uuid.UUID]fleet.Obligation{}

	for place, policy := range policies {
		if len(policy.Rules) == 0 {
			continue
		}

		// Every rule of a place has the same action.
		action := policy.Rules[0].Settings.Noncompliance.Action

		if needs := enforcementNeeds(action); len(needs) > 0 {
			owed[place.Instance] = fleet.Obligation{Action: action, Needs: needs}
		}
	}

	return owed, nil
}
