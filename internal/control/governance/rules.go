package governance

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/protocol"
)

// policy is the current version of one policy. An empty path covers every path.
type policy struct {
	id uuid.UUID

	version int

	kind generated.PolicyKind

	scope uuid.UUID

	environment *uuid.UUID

	// instance limits a loop policy to one instance, whose application and environment are the policy's own.
	instance *uuid.UUID

	// volume says where a protected policy applies. Every other kind applies everywhere.
	volume string

	path string

	note *string

	settings settings
}

// settings are what a policy asks for. No reviewers means that everyone allowed to review counts.
type settings struct {
	Mandatory bool `json:"mandatory"`

	Approvals int `json:"approvals"`

	Reviewers []uuid.UUID `json:"reviewers"`

	Authors bool `json:"separateAuthors"`

	Publisher bool `json:"separatePublisher"`

	// Loop is complete for a loop policy and nil for every other kind.
	Loop *generated.LoopSettings `json:"loop,omitempty"`

	// Detection is set in the same way for a detection policy.
	Detection *generated.DetectionSettings `json:"detection,omitempty"`
}

// rulebook holds the policies of a workspace with the parts of its structure that decide where they apply.
type rulebook struct {
	policies []policy

	lineages map[uuid.UUID][]uuid.UUID

	environments []stage
}

type stage struct {
	id uuid.UUID

	archived bool
}

// source says why a policy does or does not decide a change at one place.
type source struct {
	policy policy

	reason generated.PolicyReason
}

// loadRules reads the policies of the kinds, or of every kind when none is named. A workspace without policies costs
// one indexed query.
func loadRules(
	ctx context.Context,
	reader database.Source,
	workspace uuid.UUID,
	scopes []uuid.UUID,
	kinds ...generated.PolicyKind,
) (rulebook, error) {
	const find = `
		SELECT p.id, p.version, p.kind, p.scope_id, p.environment_id, p.instance_id, p.volume, p.path, v.mandatory,
			v.approvals, v.reviewers, v.separate_authors, v.separate_publisher, v.loop, v.detection
		FROM policies p JOIN policy_versions v ON v.policy_id = p.id AND v.version = p.version
		WHERE p.workspace_id = $1 AND p.deleted_at IS NULL AND (cardinality($2::text[]) = 0 OR p.kind = ANY ($2))
		ORDER BY p.id`

	const place = "SELECT id, lineage FROM scopes WHERE workspace_id = $1 AND id = ANY ($2)"

	const list = "SELECT id, archived_at IS NOT NULL FROM environments WHERE workspace_id = $1 ORDER BY id"

	names := []string{}

	for _, kind := range kinds {
		names = append(names, string(kind))
	}

	rows, err := reader.Query(ctx, find, workspace, names)

	if err != nil {
		return rulebook{}, fmt.Errorf("read policies: %w", err)
	}

	book := rulebook{lineages: map[uuid.UUID][]uuid.UUID{}}

	book.policies, err = pgx.CollectRows(rows, scanRule)

	if err != nil {
		return rulebook{}, fmt.Errorf("read policies: %w", err)
	}

	if len(book.policies) == 0 {
		return book, nil
	}

	needed := slices.Clone(scopes)

	for _, policy := range book.policies {
		needed = append(needed, policy.scope)
	}

	rows, err = reader.Query(ctx, place, workspace, needed)

	if err != nil {
		return rulebook{}, fmt.Errorf("read policy scopes: %w", err)
	}

	var id uuid.UUID
	var lineage []uuid.UUID

	_, err = pgx.ForEachRow(rows, []any{&id, &lineage}, func() error {
		book.lineages[id] = slices.Clone(lineage)

		return nil
	})

	if err != nil {
		return rulebook{}, fmt.Errorf("read policy scopes: %w", err)
	}

	for _, scope := range needed {
		if book.lineages[scope] == nil {
			return rulebook{}, fmt.Errorf("scope %s has no lineage", scope)
		}
	}

	rows, err = reader.Query(ctx, list, workspace)

	if err != nil {
		return rulebook{}, fmt.Errorf("read policy environments: %w", err)
	}

	book.environments, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (item stage, err error) {
		err = row.Scan(&item.id, &item.archived)

		return item, err
	})

	if err != nil {
		return rulebook{}, fmt.Errorf("read policy environments: %w", err)
	}

	return book, nil
}

func scanRule(row pgx.CollectableRow) (policy, error) {
	var found policy

	err := row.Scan(
		&found.id,
		&found.version,
		&found.kind,
		&found.scope,
		&found.environment,
		&found.instance,
		&found.volume,
		&found.path,
		&found.settings.Mandatory,
		&found.settings.Approvals,
		&found.settings.Reviewers,
		&found.settings.Authors,
		&found.settings.Publisher,
		&found.settings.Loop,
		&found.settings.Detection,
	)

	return found, err
}

// explainPlace lists the policies that cover a place, most specific first. No environment means every environment, so
// a policy then applies when it does in any of them.
func (book rulebook) explainPlace(
	kind generated.PolicyKind,
	scope uuid.UUID,
	environment *uuid.UUID,
	instance *uuid.UUID,
	name string,
) []source {
	covered := []*uuid.UUID{environment}

	if environment == nil {
		for _, stage := range book.environments {
			covered = append(covered, &stage.id)
		}
	}

	var sources []source

	for _, chosen := range covered {
		for _, found := range book.rankPolicies(kind, scope, chosen, instance, name) {
			index := slices.IndexFunc(sources, func(known source) bool {
				return known.policy.id == found.policy.id
			})

			switch {
			case index < 0:
				sources = append(sources, found)
			case sources[index].reason == generated.ReasonReplaced:
				sources[index].reason = found.reason
			}
		}
	}

	return sources
}

// rankPolicies returns the policies that cover the name, most specific first. The first one applies, and so does every
// mandatory one, because a floor stays whatever a more specific policy says.
func (book rulebook) rankPolicies(
	kind generated.PolicyKind,
	scope uuid.UUID,
	environment *uuid.UUID,
	instance *uuid.UUID,
	name string,
) []source {
	var sources []source

	for _, policy := range book.coverPlace(kind, scope, environment, instance) {
		if kind == generated.PolicyProtected {
			if !policy.protects(name) {
				continue
			}
		} else if !protocol.MatchPath(policy.path, name) {
			continue
		}

		reason := generated.ReasonReplaced

		if kind == generated.PolicyDetection {
			reason = generated.ReasonAdded
		}

		if policy.settings.Mandatory {
			reason = generated.ReasonMandatory
		}

		if len(sources) == 0 {
			reason = generated.ReasonMostSpecific
		}

		sources = append(sources, source{policy: policy, reason: reason})
	}

	return sources
}

// coverPlace orders the policies of a place, whatever their paths, by scope depth, then instance, environment, and path.
func (book rulebook) coverPlace(
	kind generated.PolicyKind,
	scope uuid.UUID,
	environment *uuid.UUID,
	instance *uuid.UUID,
) []policy {
	lineage := book.lineages[scope]

	var matching []policy

	for _, policy := range book.policies {
		if policy.kind != kind || !slices.Contains(lineage, policy.scope) {
			continue
		}

		if coversValue(policy.environment, environment) && coversValue(policy.instance, instance) {
			matching = append(matching, policy)
		}
	}

	slices.SortFunc(matching, func(left policy, right policy) int {
		return cmp.Or(
			cmp.Compare(slices.Index(lineage, right.scope), slices.Index(lineage, left.scope)),
			compareFlags(left.instance != nil, right.instance != nil),
			compareFlags(left.environment != nil, right.environment != nil),
			cmp.Compare(len(right.path), len(left.path)),
			strings.Compare(left.path, right.path),
		)
	})

	return matching
}

// coversValue reports whether a policy with this limit covers the value. No limit covers everything.
func coversValue(limit *uuid.UUID, value *uuid.UUID) bool {
	return limit == nil || (value != nil && *limit == *value)
}

func compareFlags(left bool, right bool) int {
	switch {
	case left == right:
		return 0
	case left:
		return -1
	default:
		return 1
	}
}

// collection gathers the policies that decide one change. Every one of them must be met, so combining places needs no
// merging of their settings.
type collection map[uuid.UUID]policy

func (found collection) addPlace(book rulebook, kind generated.PolicyKind, place access.Place, name string) {
	for _, source := range book.explainPlace(kind, place.Scope, place.Environment, nil, name) {
		if source.reason != generated.ReasonReplaced {
			found[source.policy.id] = source.policy
		}
	}
}

// addBranch also covers every scope beneath the place that has a policy of its own.
func (found collection) addBranch(book rulebook, kind generated.PolicyKind, place access.Place, name string) {
	found.addPlace(book, kind, place, name)

	for _, policy := range book.policies {
		if policy.scope != place.Scope && slices.Contains(book.lineages[policy.scope], place.Scope) {
			found.addPlace(book, kind, access.Place{Scope: policy.scope, Environment: place.Environment}, name)
		}
	}
}

// listPolicies returns the collected policies in a stable order.
func (found collection) listPolicies() []policy {
	return slices.SortedFunc(maps.Values(found), func(left policy, right policy) int {
		return slices.Compare(left.id[:], right.id[:])
	})
}

// demandsApproval reports whether any policy needs somebody's approval.
func demandsApproval(policies []policy) bool {
	return slices.ContainsFunc(policies, func(policy policy) bool {
		return policy.settings.Approvals > 0
	})
}

// describePolicies returns what the audit log keeps about the policy versions that decided.
func describePolicies(policies []policy) []map[string]any {
	described := make([]map[string]any, len(policies))

	for index, policy := range policies {
		described[index] = map[string]any{"policyId": policy.id, "version": policy.version}
	}

	return described
}

func checkPattern(pattern string) error {
	if !protocol.ValidPattern(pattern) {
		return fault.Invalid("The path pattern is not valid. Use a relative path, in which * and ** stand for names.")
	}

	return nil
}

// protects reports whether a protected policy covers the path in some place of an instance. An empty name asks for
// every policy.
func (policy policy) protects(name string) bool {
	if name == "" {
		return true
	}

	set, err := protection.New([]protection.Rule{{Volume: protection.Everywhere, Path: policy.path}})

	if err != nil {
		return false
	}

	_, found := set.Match("", name)

	return found
}
