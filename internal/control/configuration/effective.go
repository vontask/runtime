package configuration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	// textLimit bounds one side of one file in a diff, and diffLimit all text in the response.
	textLimit = 256 << 10

	diffLimit = 4 << 20
)

// focus is one application resolved in one environment, with and without a draft or move.
type focus struct {
	snapshot *snapshot

	target target

	before resolution

	after resolution
}

// Resolution is a releasable result.
type Resolution struct {
	Revision int64

	Result resolve.Result
}

// ResolveRevision resolves an application for a release. It authorises nothing. A nil revision means the latest. The
// error lists every violation when the configuration cannot be released.
func ResolveRevision(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
	requested *int64,
) (Resolution, error) {
	revision, err := chooseRevision(ctx, source, workspace, requested)

	if err != nil {
		return Resolution{}, err
	}

	if revision == 0 {
		return Resolution{}, fault.Conflict("nothing_published", "This workspace has no published revision.")
	}

	chosen := target{scope: application, environment: environment}
	focused, err := focusTarget(ctx, source, workspace, chosen, revision, nil)

	if err != nil {
		return Resolution{}, err
	}

	providers, err := loadProviders(ctx, source, workspace, []target{chosen})

	if err != nil {
		return Resolution{}, err
	}

	// Only a release needs a workload that can run. Views of the configuration still show an incomplete one.
	incomplete := resolve.CheckImage(focused.after.result.Manifest.Workload, providers[chosen])
	focused.after.violations = append(focused.after.violations, incomplete...)

	if err := focused.rejectViolations(); err != nil {
		return Resolution{}, err
	}

	return Resolution{Revision: revision, Result: focused.after.result}, nil
}

// ResolveProtected returns the paths that the template of an application protects in the published configuration. Other
// violations do not change them, but a template that cannot be read is an error.
func ResolveProtected(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
) ([]protection.Rule, error) {
	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil || revision == 0 {
		return nil, err
	}

	chosen := target{scope: application, environment: environment}
	focused, err := focusTarget(ctx, source, workspace, chosen, revision, nil)

	if err != nil {
		return nil, err
	}

	focused.after.violations = slices.DeleteFunc(focused.after.violations, func(violation resolve.Violation) bool {
		return violation.Code != resolve.CodeTemplate
	})

	if err := focused.rejectViolations(); err != nil {
		return nil, err
	}

	return focused.after.result.Protected, nil
}

func (handler *Handler) GetEffective(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	application generated.ScopeID,
	params generated.GetEffectiveParams,
) {
	chosen := target{scope: application, environment: params.EnvironmentID}
	focused, err := handler.focusRequest(r.Context(), workspace, chosen, params.Revision, params.DraftID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if err := focused.rejectViolations(); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	effective, err := focused.publicEffective()

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	effective.DraftID = params.DraftID

	httpapi.Respond(w, r, http.StatusOK, effective)
}

func (handler *Handler) ReadEffective(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	application generated.ScopeID,
	params generated.ReadEffectiveParams,
) {
	chosen := target{scope: application, environment: params.EnvironmentID}
	focused, err := handler.focusRequest(r.Context(), workspace, chosen, params.Revision, params.DraftID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// A fault elsewhere in the configuration does not make this file's content uncertain.
	focused.after.violations = slices.DeleteFunc(focused.after.violations, func(violation resolve.Violation) bool {
		return violation.Path != params.Path
	})

	if err := focused.rejectViolations(); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	for _, file := range focused.after.result.Manifest.Files {
		if file.Path == params.Path && file.Asset {
			httpapi.Fail(w, r, StoredElsewhere())

			return
		}

		if file.Path == params.Path {
			WriteContent(w, file.Digest, focused.after.result.Content[file.Digest])

			return
		}
	}

	httpapi.Fail(w, r, fault.Missing("file"))
}

func (handler *Handler) DiffDraft(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	draft generated.DraftPath,
	params generated.DiffDraftParams,
) {
	chosen := target{scope: params.ApplicationID, environment: params.EnvironmentID}
	focused, err := handler.focusRequest(r.Context(), workspace, chosen, nil, &draft)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	difference, err := focused.publicDiff()

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, difference)
}

// focusRequest authorises the application, the environment, and the draft before resolving.
func (handler *Handler) focusRequest(
	ctx context.Context,
	workspace uuid.UUID,
	target target,
	requested *int64,
	draft *uuid.UUID,
) (focus, error) {
	var focused focus

	err := ReadSnapshot(ctx, handler.pool, func(tx pgx.Tx) error {
		err := RequireApplication(ctx, tx, access.Request{
			Workspace:   workspace,
			Permission:  access.ConfigRead,
			Scope:       target.scope,
			Environment: &target.environment,
		})

		if err != nil {
			return err
		}

		var changes []record

		if draft != nil {
			changes, err = openChanges(ctx, tx, workspace, *draft)

			if err != nil {
				return err
			}
		}

		revision, err := chooseRevision(ctx, tx, workspace, requested)

		if err != nil {
			return err
		}

		focused, err = focusTarget(ctx, tx, workspace, target, revision, changes)

		return err
	})

	return focused, err
}

func focusTarget(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	chosen target,
	revision int64,
	changes []record,
) (focus, error) {
	tree, err := loadTree(ctx, source, workspace, revision, region{places: []uuid.UUID{chosen.scope}})

	if err != nil {
		return focus{}, err
	}

	loaded, err := loadSnapshot(ctx, source, workspace, revision, tree, []uuid.UUID{chosen.environment})

	if err != nil {
		return focus{}, err
	}

	loaded.applyDraft(changes)

	focused := focus{snapshot: loaded, target: chosen}

	err = loaded.resolveTargets(ctx, source, []target{chosen}, func(_ int, before resolution, after resolution) {
		focused.before = before
		focused.after = after
	})

	return focused, err
}

func (focus focus) rejectViolations() error {
	return refuseViolations(focus.snapshot.describeViolations(focus.target, focus.after.violations, nil))
}

func (focus focus) publicEffective() (generated.Effective, error) {
	result := focus.after.result

	workload, err := json.Marshal(result.Manifest.Workload)

	if err != nil {
		return generated.Effective{}, fmt.Errorf("encode workload: %w", err)
	}

	_, digest, err := release.EncodeManifest(result.Manifest)

	if err != nil {
		return generated.Effective{}, err
	}

	effective := generated.Effective{
		ApplicationID:      focus.target.scope,
		EnvironmentID:      focus.target.environment,
		Revision:           focus.snapshot.revision,
		Digest:             digest,
		Files:              make([]generated.EffectiveFile, 0, len(result.Manifest.Files)),
		Variables:          make([]generated.EffectiveVariable, 0, len(result.Variables)),
		Workload:           workload,
		WorkloadProvenance: focus.snapshot.publicOrigins(result.Workload),
	}

	for _, file := range result.Manifest.Files {
		effective.Files = append(effective.Files, generated.EffectiveFile{
			Path:       file.Path,
			Digest:     file.Digest,
			Size:       file.Size,
			Executable: file.Executable,
			Template:   file.Template,
			Asset:      optionalFlag(file.Asset),
			Provenance: focus.snapshot.publicOrigins(result.Files[file.Path]),
		})
	}

	for _, name := range slices.Sorted(maps.Keys(result.Variables)) {
		definition := result.Variables[name]

		effective.Variables = append(effective.Variables, generated.EffectiveVariable{
			Name:       name,
			Source:     *focus.snapshot.definedSource(definition),
			Conversion: focus.snapshot.origins[definition.Origin.EntryID].conversion,
			Provenance: focus.snapshot.publicOrigins([]resolve.Origin{definition.Origin})[0],
		})
	}

	return effective, nil
}

func (snapshot *snapshot) publicOrigins(origins []resolve.Origin) []generated.Provenance {
	provenance := make([]generated.Provenance, 0, len(origins))

	for _, origin := range origins {
		source := snapshot.origins[origin.EntryID]

		provenance = append(provenance, generated.Provenance{
			EntryID:       source.entry,
			ChangeID:      source.change,
			ScopeID:       source.scope,
			ScopePath:     origin.ScopePath,
			EnvironmentID: source.environment,
			Kind:          source.kind,
			Mandatory:     source.mandatory,
			Revision:      source.revision,
		})
	}

	return provenance
}

func (focus focus) publicDiff() (generated.Diff, error) {
	before, after := focus.before.result, focus.after.result

	difference := generated.Diff{
		ApplicationID: focus.target.scope,
		EnvironmentID: focus.target.environment,
		Files:         []generated.DiffFile{},
		Variables:     []generated.DiffVariable{},
		Violations: focus.snapshot.describeViolations(
			focus.target, focus.after.violations, focus.before.violations,
		),
	}

	remaining := diffLimit

	for _, pair := range compareFiles(before.Manifest.Files, after.Manifest.Files) {
		difference.Files = append(difference.Files, describeFile(pair, before.Content, after.Content, &remaining))
	}

	for _, name := range changedVariables(before.Variables, after.Variables) {
		variable := generated.DiffVariable{Name: name, Status: generated.DiffStatusChanged}

		if definition, ok := before.Variables[name]; ok {
			variable.Before = focus.snapshot.definedSource(definition)
		} else {
			variable.Status = generated.DiffStatusAdded
		}

		if definition, ok := after.Variables[name]; ok {
			variable.After = focus.snapshot.definedSource(definition)
			variable.Conversion = focus.snapshot.origins[definition.Origin.EntryID].conversion
		} else {
			variable.Status = generated.DiffStatusRemoved
		}

		difference.Variables = append(difference.Variables, variable)
	}

	first, err := json.Marshal(before.Manifest.Workload)

	if err != nil {
		return generated.Diff{}, fmt.Errorf("encode workload: %w", err)
	}

	second, err := json.Marshal(after.Manifest.Workload)

	if err != nil {
		return generated.Diff{}, fmt.Errorf("encode workload: %w", err)
	}

	if !bytes.Equal(first, second) {
		difference.WorkloadChanged = true
		difference.BeforeWorkload = optionalDocument(first)
		difference.AfterWorkload = optionalDocument(second)
	}

	return difference, nil
}

// filePair holds both versions of a changed file. A nil side does not exist.
type filePair struct {
	before *release.File

	after *release.File
}

// compareFiles returns the files that differ, in path order. Both lists are already sorted by path.
func compareFiles(before []release.File, after []release.File) []filePair {
	pairs := []filePair{}

	for len(before) > 0 || len(after) > 0 {
		order := 0

		switch {
		case len(before) == 0:
			order = 1
		case len(after) == 0:
			order = -1
		default:
			order = strings.Compare(before[0].Path, after[0].Path)
		}

		var pair filePair

		if order <= 0 {
			pair.before = &before[0]
			before = before[1:]
		}

		if order >= 0 {
			pair.after = &after[0]
			after = after[1:]
		}

		if order != 0 || *pair.before != *pair.after {
			pairs = append(pairs, pair)
		}
	}

	return pairs
}

func changedVariables(before map[string]resolve.Definition, after map[string]resolve.Definition) []string {
	names := []string{}

	for name, definition := range after {
		if previous, ok := before[name]; !ok || !sameDefinition(previous, definition) {
			names = append(names, name)
		}
	}

	for name := range before {
		if _, ok := after[name]; !ok {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

func sameDefinition(left resolve.Definition, right resolve.Definition) bool {
	return equalOptional(left.Literal, right.Literal) && equalOptional(left.Secret, right.Secret)
}

func equalOptional[Value comparable](left *Value, right *Value) bool {
	if left == nil || right == nil {
		return left == right
	}

	return *left == *right
}

func describeFile(
	pair filePair,
	before map[string][]byte,
	after map[string][]byte,
	remaining *int,
) generated.DiffFile {
	described := generated.DiffFile{Status: generated.DiffStatusChanged}

	var first, second []byte

	if pair.before == nil {
		described.Status = generated.DiffStatusAdded
	} else {
		first = before[pair.before.Digest]
		described.Path = pair.before.Path
		described.Before = publicFile(*pair.before)
	}

	if pair.after == nil {
		described.Status = generated.DiffStatusRemoved
	} else {
		second = after[pair.after.Digest]
		described.Path = pair.after.Path
		described.After = publicFile(*pair.after)
	}

	stored := (pair.before != nil && pair.before.Asset) || (pair.after != nil && pair.after.Asset)

	described.Binary = stored || isBinary(first) || isBinary(second)

	if described.Binary {
		return described
	}

	if len(first) > textLimit || len(second) > textLimit || len(first)+len(second) > *remaining {
		described.Truncated = true

		return described
	}

	*remaining -= len(first) + len(second)

	if pair.before != nil {
		text := string(first)
		described.BeforeText = &text
	}

	if pair.after != nil {
		text := string(second)
		described.AfterText = &text
	}

	return described
}

func isBinary(content []byte) bool {
	return bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content)
}

func publicFile(file release.File) *generated.FileContent {
	return &generated.FileContent{
		Digest:     file.Digest,
		Size:       file.Size,
		Executable: file.Executable,
		Template:   file.Template,
		Asset:      optionalFlag(file.Asset),
	}
}

// optionalFlag omits a false flag, as the manifest does.
func optionalFlag(set bool) *bool {
	if !set {
		return nil
	}

	return &set
}
