package intake

import (
	"errors"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/sensitive"
)

// CodeDetected refuses content whose credentials nobody has decided about.
const CodeDetected = "credentials_detected"

// Memory holds the values that an earlier decision allowed at one entry.
type Memory map[string]bool

// Recall adds what was allowed in an earlier version of the same entry. Allowed names places of that version.
func (memory Memory) Recall(detector *sensitive.Detector, earlier Subject, allowed []string) {
	if len(allowed) == 0 {
		return
	}

	known := make(map[string]bool, len(allowed))

	for _, id := range allowed {
		known[id] = true
	}

	for _, place := range earlier.Examine(detector) {
		if known[place.ID] {
			memory.Learn(place)
		}
	}
}

// Learn adds a value that somebody allowed.
func (memory Memory) Learn(place Place) {
	memory[place.identity()] = true
}

// Holds reports whether the value of a place was allowed at the same key.
func (memory Memory) Holds(place Place) bool {
	return memory[place.identity()]
}

// Choice holds the decisions of one request.
type Choice struct {
	common generated.CredentialAction

	single map[string]generated.CredentialAction
}

// NewChoice accepts nil, which decides nothing.
func NewChoice(decisions *generated.CredentialDecisions) Choice {
	choice := Choice{single: map[string]generated.CredentialAction{}}

	if decisions == nil {
		return choice
	}

	if decisions.All != nil {
		choice.common = *decisions.All
	}

	if decisions.Findings != nil {
		for _, decision := range *decisions.Findings {
			choice.single[decision.ID] = decision.Action
		}
	}

	return choice
}

// Decide returns the decision for a finding, which is empty without one.
func (choice Choice) Decide(id string) generated.CredentialAction {
	if action, single := choice.single[id]; single {
		return action
	}

	return choice.common
}

// Verdict is what becomes of each place.
type Verdict struct {
	// Kept lists the places whose value an earlier decision allowed.
	Kept []Place

	Allowed []Place

	Extracted []Place

	Warnings []Place

	Undecided []Place
}

// Settle applies the policy, earlier decisions, and those of the request, in the order of the places.
func (choice Choice) Settle(policy Policy, memory Memory, places []Place) (Verdict, error) {
	var verdict Verdict

	for _, place := range places {
		action, single := choice.single[place.ID]

		if single && action == generated.CredentialExtract && !place.Extractable {
			return Verdict{}, fault.Unprocessable(
				"credential_inseparable", "This value cannot be replaced by a reference. It can only be allowed.",
			).Detailed(map[string]any{"findings": []generated.CredentialFinding{place.Present()}})
		}

		if !single && place.Pressing() {
			action = choice.common
		}

		switch {
		case action == generated.CredentialExtract && place.Extractable:
			verdict.Extracted = append(verdict.Extracted, place)
		case memory.Holds(place):
			verdict.Kept = append(verdict.Kept, place)
		case action == generated.CredentialAllow:
			verdict.Allowed = append(verdict.Allowed, place)
		case policy.Warn || !place.Pressing():
			verdict.Warnings = append(verdict.Warnings, place)
		default:
			verdict.Undecided = append(verdict.Undecided, place)
		}
	}

	// Nothing of the content remains beside a secret that holds all of it.
	for _, place := range verdict.Extracted {
		if place.Whole {
			return Verdict{Extracted: []Place{place}}, nil
		}
	}

	return verdict, nil
}

// Refuse returns the error that lists what is undecided, or nil.
func (verdict Verdict) Refuse() error {
	return Refuse(Present(verdict.Undecided))
}

// Accept returns the IDs of the places that may keep their value, in the content that is stored. Extraction moves
// lines, so the places are found again there.
func (verdict Verdict) Accept(detector *sensitive.Detector, stored Subject) []string {
	accepted := []string{}
	whole := false
	memory := Memory{}

	for _, place := range slices.Concat(verdict.Kept, verdict.Allowed) {
		accepted = append(accepted, place.ID)

		memory.Learn(place)

		whole = whole || place.Whole
	}

	if len(verdict.Extracted) == 0 || len(accepted) == 0 {
		return accepted
	}

	accepted = accepted[:0]

	for _, place := range stored.Examine(detector) {
		if memory.Holds(place) || (whole && place.Whole) {
			accepted = append(accepted, place.ID)
		}
	}

	return accepted
}

// Describe names places for the audit log.
func Describe(places []Place) []map[string]any {
	const limit = 100

	described := make([]map[string]any, 0, min(len(places), limit))

	for _, place := range places[:min(len(places), limit)] {
		described = append(described, map[string]any{
			"path": place.Path, "key": place.Key, "line": place.Line, "kind": place.Kind,
			"confidence": place.Confidence,
		})
	}

	return described
}

// Detected returns the findings that an error lists for a decision.
func Detected(err error) ([]generated.CredentialFinding, bool) {
	var refused *fault.Error

	if !errors.As(err, &refused) || refused.Code != CodeDetected {
		return nil, false
	}

	findings, listed := refused.Details["findings"].([]generated.CredentialFinding)

	return findings, listed
}

// Refuse returns the error for findings that nobody has decided about, or nil without any.
func Refuse(findings []generated.CredentialFinding) error {
	if len(findings) == 0 {
		return nil
	}

	return fault.Unprocessable(
		CodeDetected,
		"This content seems to hold credentials. "+
			"Decide for each finding whether to store it as a secret or to keep it.",
	).Detailed(map[string]any{"findings": findings})
}

// Present returns the public form of a finding.
func (place Place) Present() generated.CredentialFinding {
	shown := generated.CredentialFinding{
		ID:          place.ID,
		Kind:        place.Kind,
		Confidence:  generated.CredentialFindingConfidence(place.Confidence),
		Path:        place.Path,
		Extractable: place.Extractable,
		Whole:       place.Whole && place.Extractable,
	}

	if len(place.Key) > 0 {
		shown.Key = &place.Key
	}

	if place.Line > 0 {
		shown.Line = &place.Line
	}

	if place.Extractable && place.Reference != "" {
		shown.Reference = &place.Reference
	}

	return shown
}

// Present returns the public form of findings.
func Present(places []Place) []generated.CredentialFinding {
	shown := make([]generated.CredentialFinding, len(places))

	for index, place := range places {
		shown[index] = place.Present()
	}

	return shown
}

// Attribute adds the change of a draft to findings.
func Attribute(findings []generated.CredentialFinding, change uuid.UUID) []generated.CredentialFinding {
	for index := range findings {
		findings[index].ChangeID = &change
	}

	return findings
}
