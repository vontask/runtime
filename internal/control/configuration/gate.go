package configuration

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

// Origin records what started a publication. It never relaxes a check.
type Origin string

const (
	OriginUser Origin = "user"

	OriginLoop Origin = "loop"

	OriginGit Origin = "git"

	OriginSystem Origin = "system"
)

// Request asks for one draft to be published.
type Request struct {
	Workspace uuid.UUID

	Draft uuid.UUID

	Origin Origin

	// Message defaults to the draft's title.
	Message *string

	// Proposal is the proposal that a submitted draft belongs to. The gate checks that it does.
	Proposal uuid.UUID
}

// Gate decides whether a valid publication may proceed. It runs inside the publication transaction while the workspace
// is locked, after permissions, conflicts, and violations have been checked. An error cancels the publication. The
// result describes the policy versions that decided, for the audit record.
type Gate interface {
	AdmitPublication(ctx context.Context, tx pgx.Tx, publication Publication) ([]map[string]any, error)
}

// Publication describes what is about to be published.
type Publication struct {
	Request

	Places []Place

	Outcomes []Outcome

	// Content changes whenever the draft's changes do. Impact changes whenever their outcome does.
	Content string

	Impact string
}

// Place is where one change applies. Family is content, variable, or workload.
type Place struct {
	Scope uuid.UUID `json:"scope"`

	Environment *uuid.UUID `json:"environment"`

	Family string `json:"family"`

	Path string `json:"path"`
}

// Outcome is something the draft alters in one application and environment. The digest is empty when the draft removes
// it.
type Outcome struct {
	Application uuid.UUID `json:"application"`

	Environment uuid.UUID `json:"environment"`

	Family string `json:"family"`

	Path string `json:"path"`

	Digest string `json:"digest"`
}

// imprint is the canonical form of a change. It leaves out row IDs and times, which do not affect what is published.
type imprint struct {
	Place

	Kind generated.EntryKind `json:"kind"`

	Deleted bool `json:"deleted"`

	Mandatory bool `json:"mandatory"`

	Include []uuid.UUID `json:"include"`

	Exclude []uuid.UUID `json:"exclude"`

	Digest *string `json:"digest"`

	Executable bool `json:"executable"`

	Template bool `json:"template"`

	Patch []byte `json:"patch"`

	Literal *string `json:"literal"`

	Secret *uuid.UUID `json:"secret"`

	Version *int `json:"version"`

	Workload []byte `json:"workload"`

	// What follows is left out where it does not apply, so approvals given before it existed still match.
	Asset *uuid.UUID `json:"asset,omitempty"`

	AssetVersion *int `json:"assetVersion,omitempty"`

	// Stage is the staged value that becomes a version of the secret.
	Stage      *uuid.UUID                  `json:"stage,omitempty"`
	Conversion *generated.ConversionTarget `json:"conversion,omitempty"`
}

func (proposal proposal) describePublication(request Request) (Publication, error) {
	publication := Publication{Request: request, Outcomes: proposal.impact.outcomes}

	for _, change := range proposal.changes {
		publication.Places = append(publication.Places, change.changedPlace())
	}

	slices.SortFunc(publication.Places, comparePlaces)

	var err error

	publication.Content, err = digestContent(proposal.changes)

	if err != nil {
		return Publication{}, err
	}

	publication.Impact, err = digestImpact(publication.Outcomes)

	return publication, err
}

func (record record) changedPlace() Place {
	return Place{
		Scope:       record.scope,
		Environment: record.environment,
		Family:      record.keyFamily(),
		Path:        record.path,
	}
}

func comparePlaces(left Place, right Place) int {
	var first, second uuid.UUID

	if left.Environment != nil {
		first = *left.Environment
	}

	if right.Environment != nil {
		second = *right.Environment
	}

	return cmp.Or(
		slices.Compare(left.Scope[:], right.Scope[:]),
		slices.Compare(first[:], second[:]),
		strings.Compare(left.Family, right.Family),
		strings.Compare(left.Path, right.Path),
	)
}

// digestContent identifies a set of changes, in any order, by everything that publishing them would store.
func digestContent(changes []record) (string, error) {
	contents := make([]imprint, len(changes))

	for index, change := range changes {
		contents[index] = imprint{
			Place:      change.changedPlace(),
			Kind:       change.kind,
			Deleted:    change.deleted,
			Mandatory:  change.mandatory,
			Include:    sortIDs(change.include),
			Exclude:    sortIDs(change.exclude),
			Digest:     change.digest,
			Executable: change.executable,
			Template:   change.template,
			Patch:      change.patch,
			Literal:    change.literal,
			Secret:     change.secret,
			Version:    change.version,
			Workload:   change.workload,

			Asset:        change.asset.id,
			AssetVersion: change.asset.version,
			Stage:        change.stage,
			Conversion:   change.conversion,
		}
	}

	slices.SortFunc(contents, func(left imprint, right imprint) int {
		return comparePlaces(left.Place, right.Place)
	})

	return hashDocument(contents)
}

// digestImpact identifies a set of outcomes in any order.
func digestImpact(outcomes []Outcome) (string, error) {
	sorted := append([]Outcome{}, outcomes...)

	slices.SortFunc(sorted, func(left Outcome, right Outcome) int {
		return cmp.Or(
			slices.Compare(left.Application[:], right.Application[:]),
			slices.Compare(left.Environment[:], right.Environment[:]),
			strings.Compare(left.Family, right.Family),
			strings.Compare(left.Path, right.Path),
		)
	})

	return hashDocument(sorted)
}

func sortIDs(ids []uuid.UUID) []uuid.UUID {
	sorted := append([]uuid.UUID{}, ids...)

	slices.SortFunc(sorted, func(left uuid.UUID, right uuid.UUID) int {
		return slices.Compare(left[:], right[:])
	})

	return sorted
}

func hashDocument(document any) (string, error) {
	encoded, err := json.Marshal(document)

	if err != nil {
		return "", fmt.Errorf("encode digest input: %w", err)
	}

	return release.HashContent(encoded), nil
}

// compareOutcomes lists what differs between two results of one target. A template also differs when a variable it uses
// does, because the application receives other content.
func (snapshot *snapshot) compareOutcomes(target target, before resolve.Result, after resolve.Result) []Outcome {
	if target.partial {
		return nil
	}

	outcomes := []Outcome{}

	compare := func(family string, previous map[string]string, current map[string]string) {
		for path, digest := range current {
			if previous[path] != digest {
				outcomes = append(outcomes, Outcome{target.scope, target.environment, family, path, digest})
			}
		}

		for path := range previous {
			if _, ok := current[path]; !ok {
				outcomes = append(outcomes, Outcome{target.scope, target.environment, family, path, ""})
			}
		}
	}

	earlier, later := snapshot.digestVariables(before), snapshot.digestVariables(after)

	compare("content", digestFiles(before, earlier), digestFiles(after, later))
	compare("variable", earlier, later)
	compare("workload", digestWorkload(before, earlier), digestWorkload(after, later))

	return outcomes
}

// digestVariables leaves out the version of a secret whose entry follows the newest one. Rotating it is not a
// configuration change. A conversion is identified by what it does, because its reviewers never see the value.
func (snapshot *snapshot) digestVariables(result resolve.Result) map[string]string {
	digests := make(map[string]string, len(result.Variables))

	for name, definition := range result.Variables {
		origin := snapshot.origins[definition.Origin.EntryID]

		if origin.conversion != nil {
			digests[name] = release.HashContent([]byte(origin.describeConversion()))

			continue
		}

		if definition.Literal != nil {
			digests[name] = release.HashContent([]byte("literal\n" + *definition.Literal))

			continue
		}

		reference := "secret\n" + definition.Secret.ID

		if version := origin.version; version != nil {
			reference = fmt.Sprintf("%s\n%d", reference, *version)
		}

		digests[name] = release.HashContent([]byte(reference))
	}

	return digests
}

func digestFiles(result resolve.Result, variables map[string]string) map[string]string {
	digests := make(map[string]string, len(result.Manifest.Files))

	for _, file := range result.Manifest.Files {
		parts := []string{file.Digest, fmt.Sprint(file.Executable, file.Template)}

		if file.Template {
			parts = append(parts, digestReferences(variables, result.Content[file.Digest])...)
		}

		if file.Asset {
			parts = append(parts, "asset")
		}

		digests[file.Path] = release.HashContent([]byte(strings.Join(parts, "\n")))
	}

	return digests
}

func digestWorkload(result resolve.Result, variables map[string]string) map[string]string {
	// The workload holds only text, numbers, and flags, which always encode.
	encoded, _ := json.Marshal(result.Manifest.Workload)

	values := [][]byte{}

	for _, value := range result.Manifest.Workload.Environment {
		values = append(values, []byte(value))
	}

	parts := append([]string{string(encoded)}, digestReferences(variables, values...)...)

	return map[string]string{resolve.WorkloadPath: release.HashContent([]byte(strings.Join(parts, "\n")))}
}

// digestReferences lists each referenced variable once with its digest. Names supplied by the agent have none.
func digestReferences(variables map[string]string, templates ...[]byte) []string {
	names := map[string]bool{}

	for _, template := range templates {
		for _, reference := range resolve.Scan(template) {
			names[reference.Name] = true
		}
	}

	references := make([]string, 0, len(names))

	for _, name := range slices.Sorted(maps.Keys(names)) {
		references = append(references, name+"="+variables[name])
	}

	return references
}
