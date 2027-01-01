package extension

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	maxResolutionReleases = 5_000
	maxResolutionRoots    = 1_000
	maxResolutionDeps     = 256
	maxResolutionPackages = 1_000
	maxResolutionSteps    = 100_000
)

// PackageRelease is one published version available to dependency resolution.
type PackageRelease struct {
	ID           string            `json:"id"`
	Version      string            `json:"version"`
	Dependencies map[string]string `json:"dependencies,omitempty"`
}

// Requirement asks for a package within a version range.
type Requirement struct {
	ID      string `json:"id"`
	Range   string `json:"range"`
	Source  string `json:"source,omitempty"`
	payload bool
}

// ResolvedPackage is one package version chosen by dependency resolution.
type ResolvedPackage struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// Resolution lists the chosen packages in package ID order.
type Resolution struct {
	Packages []ResolvedPackage `json:"packages"`
}

// ResolutionError describes why dependency resolution failed.
type ResolutionError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (failure *ResolutionError) Error() string {
	return failure.Message
}

type candidate struct {
	id      string
	version Version
	text    string
	deps    map[string]knownRange
}

type knownRange struct {
	rangeValue Range
	text       string
}

type constraintEntry struct {
	rangeValue Range
	text       string
	source     string
}

type resolver struct {
	releases map[string][]candidate
	steps    int
}

// Resolve chooses the highest deterministic set of package versions satisfying every requirement.
func Resolve(available []PackageRelease, requirements []Requirement) (*Resolution, error) {
	if len(available) > maxResolutionReleases {
		return nil, resolutionFailure("invalid", "too many release candidates: "+strconv.Itoa(len(available)))
	}

	if len(requirements) > maxResolutionRoots {
		return nil, resolutionFailure("invalid", "too many requirements: "+strconv.Itoa(len(requirements)))
	}

	releases := map[string][]candidate{}

	for index, release := range available {
		if !validPackageID(release.ID) {
			return nil, resolutionFailure("invalid", "release "+strconv.Itoa(index)+" has invalid package id "+strconv.Quote(release.ID))
		}

		version, err := ParseVersion(release.Version)

		if err != nil {
			return nil, resolutionFailure("invalid", "release "+release.ID+" has an invalid version: "+err.Error())
		}

		if len(release.Dependencies) > maxResolutionDeps {
			return nil, resolutionFailure("invalid", "release "+release.ID+"@"+release.Version+" has too many dependencies")
		}

		dependencies := make(map[string]knownRange, len(release.Dependencies))
		names := mapKeys(release.Dependencies)

		for _, name := range names {
			if !validPackageID(name) {
				return nil, resolutionFailure("invalid", "release "+release.ID+"@"+release.Version+" has invalid dependency id "+strconv.Quote(name))
			}

			text := release.Dependencies[name]
			rangeValue, err := ParseRange(text)

			if err != nil {
				return nil, resolutionFailure("invalid", "release "+release.ID+"@"+release.Version+" dependency "+name+": "+err.Error())
			}

			dependencies[name] = knownRange{rangeValue: rangeValue, text: text}
		}

		for _, existing := range releases[release.ID] {
			if existing.version.Compare(version) == 0 {
				return nil, resolutionFailure("invalid", "package "+release.ID+" lists version "+release.Version+" more than once")
			}
		}

		releases[release.ID] = append(releases[release.ID], candidate{
			id: release.ID, version: version, text: release.Version, deps: dependencies,
		})
	}

	for id, candidates := range releases {
		slices.SortFunc(candidates, func(left, right candidate) int {
			return -left.version.Compare(right.version)
		})

		releases[id] = candidates
	}

	roots := map[string][]constraintEntry{}

	for index, requirement := range requirements {
		if !validPackageID(requirement.ID) {
			return nil, resolutionFailure("invalid", "requirement "+strconv.Itoa(index)+" has invalid package id "+strconv.Quote(requirement.ID))
		}

		rangeValue, err := ParseRange(requirement.Range)

		if err != nil {
			return nil, resolutionFailure("invalid", "requirement for "+requirement.ID+": "+err.Error())
		}

		source := requirement.Source

		if source == "" {
			source = "the installation"
		}

		roots[requirement.ID] = append(roots[requirement.ID], constraintEntry{
			rangeValue: rangeValue, text: requirement.Range, source: source,
		})
	}

	solver := &resolver{releases: releases}
	selected, err := solver.solve(map[string]candidate{}, roots)

	if err != nil {
		return nil, err
	}

	if len(selected) > maxResolutionPackages {
		return nil, resolutionFailure("complexity", "the dependency graph needs more than "+strconv.Itoa(maxResolutionPackages)+" packages")
	}

	result := &Resolution{Packages: make([]ResolvedPackage, 0, len(selected))}

	for _, id := range sortedCandidateKeys(selected) {
		result.Packages = append(result.Packages, ResolvedPackage{ID: id, Version: selected[id].text})
	}

	return result, nil
}

func (solver *resolver) solve(
	selected map[string]candidate,
	requirements map[string][]constraintEntry,
) (map[string]candidate, *ResolutionError) {
	solver.steps++

	if solver.steps > maxResolutionSteps {
		return nil, resolutionFailure("complexity", "dependency resolution exceeded "+strconv.Itoa(maxResolutionSteps)+" steps")
	}

	if len(selected) > maxResolutionPackages {
		return nil, resolutionFailure("complexity", "the dependency graph needs more than "+strconv.Itoa(maxResolutionPackages)+" packages")
	}

	pending := ""

	for _, id := range sortedRequirementKeys(requirements) {
		if _, exists := selected[id]; !exists {
			pending = id

			break
		}
	}

	if pending == "" {
		return selected, nil
	}

	constraints := requirements[pending]
	candidates := solver.releases[pending]

	if len(candidates) == 0 {
		return nil, resolutionFailure("missing", describeMissing(pending, constraints))
	}

	var reasons []string
	matched := 0
	missingChild := true
	childMatched := 0

	for _, choice := range candidates {
		if !satisfiesAll(choice.version, constraints) {
			continue
		}

		matched++

		if cycle := cycleWith(selected, choice); len(cycle) > 0 {
			reasons = append(reasons, fmt.Sprintf("%s@%s creates a cycle: %s", choice.id, choice.text, strings.Join(cycle, " -> ")))

			continue
		}

		nextSelected := cloneSelected(selected)
		nextSelected[choice.id] = choice
		nextRequirements := cloneRequirements(requirements)
		blocked := ""

		for _, name := range sortedKnownRangeKeys(choice.deps) {
			dependency := choice.deps[name]
			source := choice.id + "@" + choice.text
			nextRequirements[name] = append(nextRequirements[name], constraintEntry{
				rangeValue: dependency.rangeValue, text: dependency.text, source: source,
			})

			if chosen, exists := nextSelected[name]; exists && !dependency.rangeValue.Matches(chosen.version) {
				blocked = fmt.Sprintf("%s@%s requires %s %s, but %s@%s is selected",
					choice.id, choice.text, name, dependency.text, chosen.id, chosen.text)

				break
			}
		}

		if blocked != "" {
			reasons = append(reasons, blocked)

			continue
		}

		result, err := solver.solve(nextSelected, nextRequirements)

		if err == nil {
			return result, nil
		}

		if err.Code == "complexity" {
			return nil, err
		}

		childMatched++

		if err.Code != "missing" {
			missingChild = false
		}

		reasons = append(reasons, fmt.Sprintf("with %s@%s chosen: %s", choice.id, choice.text, err.Message))
	}

	if matched == 0 {
		return nil, resolutionFailure("conflict", describeConflict(pending, constraints, candidates))
	}

	if len(reasons) == 0 {
		return nil, resolutionFailure("conflict", describeConflict(pending, constraints, candidates))
	}

	code := "conflict"

	if childMatched > 0 && missingChild {
		code = "missing"
	}

	return nil, resolutionFailure(code, "no version of "+pending+" works: "+strings.Join(reasons, "; "))
}

func describeMissing(id string, constraints []constraintEntry) string {
	parts := make([]string, len(constraints))

	for index, constraint := range constraints {
		parts[index] = constraint.source + " requires " + constraint.text
	}

	return "missing package " + id + ": " + strings.Join(parts, ", ") + "; no version is available"
}

func describeConflict(id string, constraints []constraintEntry, candidates []candidate) string {
	parts := make([]string, len(constraints))

	for index, constraint := range constraints {
		parts[index] = constraint.source + " requires " + constraint.text
	}

	versions := make([]string, len(candidates))

	for index, choice := range candidates {
		versions[index] = choice.text
	}

	return "conflict for package " + id + ": " + strings.Join(parts, ", ") +
		"; available versions: " + strings.Join(versions, ", ")
}

func satisfiesAll(version Version, constraints []constraintEntry) bool {
	for _, constraint := range constraints {
		if !constraint.rangeValue.Matches(version) {
			return false
		}
	}

	return true
}

func cycleWith(selected map[string]candidate, choice candidate) []string {
	graph := make(map[string][]string, len(selected)+1)

	for id, existing := range selected {
		for dependency := range existing.deps {
			graph[id] = append(graph[id], dependency)
		}

		slices.Sort(graph[id])
	}

	for dependency := range choice.deps {
		graph[choice.id] = append(graph[choice.id], dependency)
	}

	slices.Sort(graph[choice.id])

	visiting := map[string]bool{}
	visited := map[string]bool{}
	stack := []string{}

	var walk func(string) []string

	walk = func(id string) []string {
		if visiting[id] {
			index := slices.Index(stack, id)

			return append(slices.Clone(stack[index:]), id)
		}

		if visited[id] {
			return nil
		}

		visiting[id] = true
		stack = append(stack, id)

		for _, dependency := range graph[id] {
			if _, exists := selected[dependency]; !exists && dependency != choice.id {
				continue
			}

			if cycle := walk(dependency); len(cycle) > 0 {
				return cycle
			}
		}

		stack = stack[:len(stack)-1]
		visiting[id] = false
		visited[id] = true

		return nil
	}

	return walk(choice.id)
}

func resolutionFailure(code, message string) *ResolutionError {
	return &ResolutionError{Code: code, Message: message}
}

func mapKeys[V any](mapping map[string]V) []string {
	keys := make([]string, 0, len(mapping))

	for key := range mapping {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	return keys
}

func sortedRequirementKeys(requirements map[string][]constraintEntry) []string {
	return mapKeys(requirements)
}

func sortedKnownRangeKeys(ranges map[string]knownRange) []string {
	return mapKeys(ranges)
}

func sortedCandidateKeys(selected map[string]candidate) []string {
	return mapKeys(selected)
}

func cloneSelected(selected map[string]candidate) map[string]candidate {
	clone := make(map[string]candidate, len(selected)+1)

	for id, choice := range selected {
		clone[id] = choice
	}

	return clone
}

func cloneRequirements(requirements map[string][]constraintEntry) map[string][]constraintEntry {
	clone := make(map[string][]constraintEntry, len(requirements))

	for id, entries := range requirements {
		clone[id] = slices.Clone(entries)
	}

	return clone
}
