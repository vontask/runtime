package loop

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/discovery"
)

// Actions of a ruling.
const (
	tolerate = "tolerate"

	restore = "restore"
)

// target is one application and environment, whose instances share configuration.
type target struct {
	workspace uuid.UUID

	application uuid.UUID

	environment uuid.UUID
}

func (target target) place(instance uuid.UUID) governance.LoopPlace {
	return governance.LoopPlace{
		Application: target.application, Environment: target.environment, Instance: instance,
	}
}

// rule holds the settings that decide one path, with every default filled in.
type rule struct {
	policy *uuid.UUID

	version *int

	mode generated.LoopMode

	drift generated.LoopDrift

	followUp generated.LoopFollowUp

	destination generated.LoopDestination

	apply generated.LoopApply

	representation generated.LoopRepresentation

	settle int

	freshness int

	churn generated.LoopChurn

	// adopt lets credentials become secrets without a person.
	adopt bool

	// assets lets changed binaries become versions of assets.
	assets bool

	loss generated.LoopLoss
}

// chooseRule returns what policy says about a path. Without a policy, nothing is detected.
func chooseRule(policy governance.LoopPolicy, path string) rule {
	found, ok := policy.Match(path)

	if !ok {
		return describeRule(governance.LoopRule{}, generated.LoopDisabled)
	}

	return describeRule(found, generated.LoopObserve)
}

// weighRule returns the rule of a change. The name that replaces a path needs permission as well.
func weighRule(policy governance.LoopPolicy, change change) rule {
	chosen := chooseRule(policy, change.Path)

	if change.Successor != nil {
		latter := chooseRule(policy, change.Successor.Path)

		chosen.mode = stricterMode(chosen.mode, latter.mode)
		chosen.assets = chosen.assets && latter.assets
	}

	return chosen
}

// overallRule returns the settings that concern an instance as a whole. They come from the first policy that covers
// every path, or else from the first one of any kind.
func overallRule(policy governance.LoopPolicy) rule {
	for _, found := range policy.Rules {
		if found.Pattern == "" {
			return describeRule(found, generated.LoopObserve)
		}
	}

	if len(policy.Rules) > 0 {
		return describeRule(policy.Rules[0], generated.LoopObserve)
	}

	return describeRule(governance.LoopRule{}, generated.LoopDisabled)
}

func describeRule(found governance.LoopRule, mode generated.LoopMode) rule {
	settings := found.Settings

	described := rule{
		mode:           fill(settings.Mode, mode),
		drift:          fill(settings.Drift, generated.DriftTolerate),
		followUp:       fill(settings.FollowUp, generated.FollowEscalate),
		destination:    fill(settings.Destination, generated.DestinationEnvironment),
		apply:          fill(settings.Apply, generated.ApplyManual),
		representation: fill(settings.Representation, generated.RepresentationPatch),
		settle:         fill(settings.SettleSeconds, 3),
		freshness:      fill(settings.FreshnessHours, 24),
		adopt:          fill(settings.Credentials, generated.CredentialsProtect) == generated.CredentialsAdopt,
		assets:         fill(settings.Assets, false),

		churn: fill(settings.Churn, generated.LoopChurn{Changes: 5, WindowMinutes: 60, QuietMinutes: 30}),
		loss:  fill(settings.Loss, generated.LoopLoss{Files: 5, Percent: 50}),
	}

	if found.ID != uuid.Nil {
		described.policy = &found.ID
		described.version = &found.Version
	}

	return described
}

func fill[Value any](value *Value, fallback Value) Value {
	if value == nil {
		return fallback
	}

	return *value
}

// eligible reports whether Loop may turn the change into configuration by itself.
func (rule rule) eligible() bool {
	return rule.mode == generated.LoopDirect || rule.mode == generated.LoopProposal
}

// accepts reports whether that holds for a particular change. Binaries need permission of their own.
func (rule rule) accepts(change change) bool {
	return rule.eligible() && (rule.assets || !change.binary())
}

func (rule rule) adopts() bool {
	return rule.adopt && rule.eligible()
}

// mandate is Loop's authority over one target. It allows exactly what current policy says at the instances that a
// change came from.
type mandate struct {
	handler *Handler

	target target

	// instances holds the contributors by path.
	instances map[string][]uuid.UUID

	// variables holds the path whose credential each variable gives to a secret.
	variables map[string]string

	// files holds the paths of discovered files, which need a rule that adopts them as well.
	files map[string]bool
}

func (mandate mandate) Target() (uuid.UUID, uuid.UUID) {
	return mandate.target.application, mandate.target.environment
}

func (mandate mandate) AdmitPlaces(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	permission access.Permission,
	places []configuration.Place,
) error {
	const suspended = `
		SELECT coalesce((SELECT suspended_at IS NOT NULL FROM loop_targets
			WHERE application_id = $1 AND environment_id = $2), false)`

	var stopped bool

	target := mandate.target
	row := source.QueryRow(ctx, suspended, target.application, target.environment)

	if err := row.Scan(&stopped); err != nil {
		return fmt.Errorf("read suspension: %w", err)
	}

	if stopped {
		return fault.Conflict("loop_suspended", "Live changes are suspended for this application and environment.")
	}

	requests := make([]reach, 0, len(places))

	for _, place := range places {
		path := place.Path

		if place.Family == "variable" {
			path = mandate.variables[place.Path]
		}

		contributors := mandate.instances[path]
		elsewhere := place.Environment != nil && *place.Environment != target.environment

		if place.Scope != target.application || elsewhere || place.Family == "workload" || len(contributors) == 0 {
			return fault.Forbidden("Runtime may change only what the live change policy covers.")
		}

		requests = append(requests, reach{
			path: path, instances: contributors, everywhere: place.Environment == nil, adopts: mandate.files[path],
		})
	}

	modes, err := mandate.handler.weighModes(ctx, source, target, requests)

	if err != nil {
		return err
	}

	for _, mode := range modes {
		allowed := mode == generated.LoopDirect
		allowed = allowed || (permission == access.ConfigWrite && mode == generated.LoopProposal)

		if !allowed {
			return fault.Conflict("loop_policy_changed", "The policy no longer lets Runtime make this change by itself.")
		}
	}

	return nil
}

// reach names everything that a change to one path concerns.
type reach struct {
	path string

	instances []uuid.UUID

	// everywhere is true when the change is written for every environment.
	everywhere bool

	// adopts is true for a file that only a discovery rule lets Loop use.
	adopts bool
}

// weighModes returns the strictest mode that covers each request.
func (handler *Handler) weighModes(
	ctx context.Context,
	source database.Source,
	target target,
	requests []reach,
) ([]generated.LoopMode, error) {
	const statement = "SELECT id FROM environments WHERE workspace_id = $1 AND archived_at IS NULL"

	var environments []uuid.UUID

	if slices.ContainsFunc(requests, func(request reach) bool { return request.everywhere }) {
		rows, err := source.Query(ctx, statement, target.workspace)

		if err != nil {
			return nil, fmt.Errorf("read environments: %w", err)
		}

		environments, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

		if err != nil {
			return nil, fmt.Errorf("read environments: %w", err)
		}
	}

	covered := make([][]governance.LoopPlace, len(requests))
	places := []governance.LoopPlace{}
	known := map[governance.LoopPlace]bool{}

	for index, request := range requests {
		for _, instance := range request.instances {
			covered[index] = append(covered[index], target.place(instance))
		}

		if request.everywhere {
			for _, environment := range environments {
				covered[index] = append(covered[index], governance.LoopPlace{
					Application: target.application, Environment: environment,
				})
			}
		}

		for _, place := range covered[index] {
			if !known[place] {
				known[place] = true
				places = append(places, place)
			}
		}
	}

	policies, err := handler.resolve(ctx, source, target.workspace, places)

	if err != nil {
		return nil, err
	}

	modes := make([]generated.LoopMode, len(requests))

	for index, request := range requests {
		modes[index] = generated.LoopDirect

		for _, place := range covered[index] {
			modes[index] = stricterMode(modes[index], chooseRule(policies[place], request.path).mode)

			// The other environments do not hold the file, so only their mode counts.
			if request.adopts && place.Instance != uuid.Nil &&
				!discovery.ParseRules(policies[place].Discovery).Decide(request.path).Adopt {
				modes[index] = generated.LoopDisabled
			}
		}
	}

	return modes, nil
}

var strictness = []generated.LoopMode{
	generated.LoopDirect, generated.LoopProposal, generated.LoopObserve,
	generated.LoopAuthoritative, generated.LoopDisabled,
}

func stricterMode(left generated.LoopMode, right generated.LoopMode) generated.LoopMode {
	if slices.Index(strictness, right) > slices.Index(strictness, left) {
		return right
	}

	return left
}

// listPlaces returns the place of every instance among some changes once.
func listPlaces(target target, changes []change) []governance.LoopPlace {
	places := []governance.LoopPlace{}

	for _, change := range changes {
		places = appendNew(places, target.place(change.Instance))
	}

	return places
}
