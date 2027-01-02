// Package resolve turns the configuration entries that apply to one application and environment into a release
// manifest. It is pure: the same input always produces the same manifest digest.
package resolve

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protection"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/template"
)

// Version changes when the same input could resolve to a different result. Key any cached result by it.
const Version = 1

// Kind is the type of a configuration entry.
type Kind string

const (
	KindFile Kind = "file"

	KindPatch Kind = "patch"

	KindExclusion Kind = "exclusion"

	KindVariable Kind = "variable"

	KindWorkload Kind = "workload"

	KindAsset Kind = "asset"
)

// WorkloadPath is the only path a workload entry may use.
const WorkloadPath = "workload"

// A patch that fails to apply reports the code of its patch.Error instead of one of these.
const (
	CodeInput = "invalid_input"

	CodeEntry = "invalid_entry"

	CodePath = "invalid_path"

	CodeDuplicate = "duplicate_entry"

	CodeCollision = "path_conflict"

	CodeMandatory = "mandatory_override"

	CodeBase = "patch_without_base"

	CodeUndefined = "variable_undefined"

	CodeReserved = "variable_reserved"

	CodeWorkload = "invalid_workload"

	CodeAsset = "patch_on_asset"

	CodeTemplate = "template_unavailable"

	CodeRequired = "variable_required"

	CodeValue = "variable_invalid"

	CodeSecret = "secret_in_setting"

	CodeIncomplete = "workload_incomplete"
)

// Input describes one target. Resolution does not modify it.
type Input struct {
	// Chain lists the scope IDs from the workspace root to the application.
	Chain []string

	// Layers follow Chain. At each scope the general layer precedes the environment layer. Empty layers may be omitted.
	Layers []Layer

	// Templates holds every template version that a workload entry of the layers pins.
	Templates map[template.Reference]template.Definition
}

// Layer holds the entries of one scope, either general or for the target's environment.
type Layer struct {
	ScopeID string

	ScopePath string

	// Environment is true when the entries are limited to the target's environment.
	Environment bool

	// Entries may be in any order.
	Entries []Entry
}

// Entry is one published or drafted version. Fields that its kind does not use are ignored.
type Entry struct {
	ID string

	Revision int64

	Kind Kind

	// Path is a file path, a variable name, or WorkloadPath.
	Path string

	// Digest is the SHA-256 of Content. An empty digest skips the integrity check.
	Digest string

	// Verified is the SHA-256 of Content if the caller has already checked it. It saves hashing a shared file again for
	// every target, and an empty one is calculated.
	Verified string

	// Content is a file's bytes, an encoded patch, or a workload object.
	Content []byte

	Executable bool

	Template bool

	// Literal or Secret defines a variable.
	Literal *string

	Secret *release.Secret

	// Exposed marks a secret that becomes a literal when its draft is published, so a setting may already refer to it.
	Exposed bool

	// Asset supplies a file from asset storage.
	Asset *Asset

	// Include and Exclude hold scope IDs. Each ID covers its subtree, and only one of the lists may be used.
	Include []string

	Exclude []string

	Mandatory bool
}

// Asset is one exact version of a stored asset. Its bytes are never needed to resolve a configuration.
type Asset struct {
	ID string

	Version int

	Digest string

	Size int64
}

// Origin identifies an entry that contributed to a result.
type Origin struct {
	EntryID string

	Revision int64

	Kind Kind

	ScopeID string

	ScopePath string

	Environment bool

	Mandatory bool
}

// Result is complete only when resolution reports no violations. Otherwise it holds what could be resolved, for
// display, and must never become a release.
type Result struct {
	Manifest release.Manifest

	// Content maps each manifest file's digest to its bytes, including files produced by patches. It leaves out assets.
	Content map[string][]byte

	// Assets maps the path of each file that is an asset to its version.
	Assets map[string]Asset

	// Files maps each path to its contributing entries in order. The first supplied the base content.
	Files map[string][]Origin

	// Variables maps every defined name to its winning entry, including names the manifest omits as unused.
	Variables map[string]Definition

	// Workload lists the entries that were merged, in order.
	Workload []Origin

	// Protected lists paths that the effective template protects from delegated file access. It is not part of the
	// manifest digest, because protection changes nothing the application receives.
	Protected []protection.Rule
}

// Definition is a variable's effective source. Exactly one of Literal and Secret is set.
type Definition struct {
	Origin Origin

	Literal *string

	Secret *release.Secret

	// Exposed is copied from the entry.
	Exposed bool
}

// Violation is one reason the configuration cannot be released. It never contains a configured value.
type Violation struct {
	Code string

	// Path is the affected file path, variable name, or WorkloadPath.
	Path string

	// Paths lists every place involved when there can be several.
	Paths []string

	// Origin is the entry at fault. It is nil when the fault lies in a combination of entries.
	Origin *Origin

	Message string
}

// file is the state of one path while layers apply.
type file struct {
	content []byte

	// digest is empty when the content has not been hashed.
	digest string

	// asset replaces content when it is set.
	asset *Asset

	executable bool

	template bool

	origins []Origin

	// failed is set when a patch fails, so that later patches do not report consequences of the same cause.
	failed bool
}

type resolver struct {
	chain []string

	files map[string]*file

	variables map[string]Definition

	workload jsontext.Value

	origins []Origin

	// declared lists the variables of the pinned template.
	declared []template.Variable

	// protected holds the rules of the pinned template.
	protected []protection.Rule

	// guards maps each protected key to the first mandatory entry that protects it.
	guards map[string]Origin

	violations []Violation
}

// Resolve applies every layer and returns all violations in a stable order.
func Resolve(input Input) (Result, []Violation) {
	resolver := newResolver(input.Chain)
	previous := -1

	resolver.found(input)

	for _, layer := range input.Layers {
		position := 2 * slices.Index(input.Chain, layer.ScopeID)

		if layer.Environment {
			position++
		}

		if position <= previous || !slices.Contains(input.Chain, layer.ScopeID) {
			resolver.report(Violation{
				Code:    CodeInput,
				Path:    layer.ScopePath,
				Message: "Entries must follow the deployment target's workspace, groups, and applications, with general entries before environment entries.",
			})

			continue
		}

		previous = position

		resolver.apply(layer)
	}

	result := resolver.finish()

	slices.SortStableFunc(resolver.violations, compareViolationOrder)

	return result, resolver.violations
}

func newResolver(chain []string) *resolver {
	return &resolver{
		chain:     chain,
		files:     map[string]*file{},
		variables: map[string]Definition{},
		workload:  jsontext.Value("{}"),
		guards:    map[string]Origin{},
	}
}

func compareViolationOrder(left Violation, right Violation) int {
	return cmp.Or(cmp.Compare(left.Path, right.Path), cmp.Compare(left.Code, right.Code))
}

func compareEntryOrder(left Entry, right Entry) int {
	return cmp.Or(
		cmp.Compare(left.Path, right.Path),
		cmp.Compare(left.Kind, right.Kind),
		cmp.Compare(left.ID, right.ID),
		cmp.Compare(left.Revision, right.Revision),
	)
}

func (resolver *resolver) report(violation Violation) {
	resolver.violations = append(resolver.violations, violation)
}

func (resolver *resolver) apply(layer Layer) {
	claimed := map[string]bool{}

	for _, entry := range slices.SortedFunc(slices.Values(layer.Entries), compareEntryOrder) {
		origin := Origin{
			EntryID:     entry.ID,
			Revision:    entry.Revision,
			Kind:        entry.Kind,
			ScopeID:     layer.ScopeID,
			ScopePath:   layer.ScopePath,
			Environment: layer.Environment,
			Mandatory:   entry.Mandatory,
		}

		fail := func(code string, message string) {
			resolver.report(Violation{Code: code, Path: entry.Path, Origin: &origin, Message: message})
		}

		if len(entry.Include) > 0 && len(entry.Exclude) > 0 {
			fail(CodeEntry, "An entry cannot both include and exclude applications and groups.")

			continue
		}

		if !resolver.selects(entry) {
			continue
		}

		if code, message := checkEntryShape(entry); code != "" {
			fail(code, message)

			continue
		}

		key := deriveEntryKey(entry)

		if claimed[key] {
			fail(CodeDuplicate, "Another entry for the same application, group, or workspace and environment already defines this path.")

			continue
		}

		claimed[key] = true

		// Folding stops a more specific scope from shadowing a mandatory file with a path that differs only by case.
		protected := foldPathCase(key)
		guard, guarded := resolver.guards[protected]

		if guarded && guard.ScopeID != layer.ScopeID {
			fail(CodeMandatory, fmt.Sprintf("The mandatory entry at %q cannot be overridden.", guard.ScopePath))

			continue
		}

		if entry.Mandatory && !guarded {
			resolver.guards[protected] = origin
		}

		if code, message := resolver.place(entry, origin); code != "" {
			fail(code, message)
		}
	}
}

func (resolver *resolver) selects(entry Entry) bool {
	covers := func(scope string) bool {
		return slices.Contains(resolver.chain, scope)
	}

	if len(entry.Include) > 0 {
		return slices.ContainsFunc(entry.Include, covers)
	}

	return !slices.ContainsFunc(entry.Exclude, covers)
}

// deriveEntryKey gives files, assets, patches, and exclusions one key, because only one of them may claim a path in a layer.
func deriveEntryKey(entry Entry) string {
	switch entry.Kind {
	case KindVariable, KindWorkload:
		return string(entry.Kind) + ":" + entry.Path
	}

	return "file:" + entry.Path
}

// foldPathCase maps through upper case first, because some letters share only an upper-case form.
func foldPathCase(path string) string {
	return strings.ToLower(strings.ToUpper(path))
}

// checkEntryShape returns an empty code for a valid entry.
func checkEntryShape(entry Entry) (string, string) {
	switch entry.Kind {
	case KindFile, KindPatch, KindExclusion, KindAsset:
		if release.CheckPath(entry.Path) != nil {
			return CodePath, "The path cannot be written safely on every supported system."
		}
	case KindVariable:
		return checkVariableShape(entry)
	case KindWorkload:
		if entry.Path != WorkloadPath {
			return CodeEntry, "A workload entry must use the path workload."
		}
	default:
		return CodeEntry, "The entry has an unknown kind."
	}

	if entry.Kind == KindAsset && (entry.Asset == nil || entry.Asset.Version < 1 || entry.Asset.Digest == "") {
		return CodeEntry, "An asset reference needs an exact version."
	}

	if entry.Digest != "" && entry.Digest != release.HashContent(entry.Content) {
		return CodeEntry, "The content does not match its digest."
	}

	return "", ""
}

func checkVariableShape(entry Entry) (string, string) {
	if !ValidVariableName(entry.Path) {
		return CodeEntry, "A variable name uses lowercase letters, digits, and hyphens in segments joined by dots."
	}

	if strings.HasPrefix(entry.Path, Prefix) {
		return CodeReserved, "Names that begin with runtime. are reserved."
	}

	if (entry.Literal == nil) == (entry.Secret == nil) {
		return CodeEntry, "A variable needs either a literal or a secret."
	}

	if entry.Secret != nil && (entry.Secret.ID == "" || entry.Secret.Version < 1) {
		return CodeEntry, "A secret reference needs an exact version."
	}

	return "", ""
}

// place returns an empty code when the entry took effect.
func (resolver *resolver) place(entry Entry, origin Origin) (string, string) {
	switch entry.Kind {
	case KindFile:
		content := entry.Content
		digest := entry.Verified

		if _, err := patch.DetectFormat(entry.Path); err == nil {
			content = patch.TrimMark(content)
		}

		if len(content) != len(entry.Content) {
			digest = ""
		}

		resolver.files[entry.Path] = &file{
			content:    content,
			digest:     digest,
			executable: entry.Executable,
			template:   entry.Template,
			origins:    []Origin{origin},
		}
	case KindAsset:
		resolver.files[entry.Path] = &file{asset: entry.Asset, executable: entry.Executable, origins: []Origin{origin}}
	case KindExclusion:
		delete(resolver.files, entry.Path)
	case KindPatch:
		return resolver.modify(entry, origin)
	case KindVariable:
		resolver.variables[entry.Path] = Definition{
			Origin: origin, Literal: entry.Literal, Secret: entry.Secret, Exposed: entry.Exposed,
		}
	case KindWorkload:
		merged, err := mergeWorkloadLayer(resolver.workload, entry.Content, 0)

		if err != nil {
			return CodeWorkload, "A workload must be a JSON object with unique names and limited nesting."
		}

		resolver.workload = merged
		resolver.origins = append(resolver.origins, origin)
	}

	return "", ""
}

func (resolver *resolver) modify(entry Entry, origin Origin) (string, string) {
	target, ok := resolver.files[entry.Path]

	if !ok {
		return CodeBase, "No inherited file exists for this override."
	}

	if target.failed {
		return "", ""
	}

	if target.asset != nil {
		target.failed = true

		return CodeAsset, "The inherited file is an asset, which cannot be overridden."
	}

	// A patch that brings references makes a template of the file. Its other text must stay what it was.
	if entry.Template && !target.template {
		target.content = Escape(target.content)
		target.template = true
	}

	content, err := applyEntryPatch(entry, target.content)

	if err == nil {
		target.content = content
		target.digest = ""
		target.origins = append(target.origins, origin)

		return "", ""
	}

	target.failed = true

	var failure *patch.Error

	if errors.As(err, &failure) {
		return string(failure.Code), describePatchFailure(failure)
	}

	return CodeEntry, "The override cannot be applied."
}

func applyEntryPatch(entry Entry, base []byte) ([]byte, error) {
	format, err := patch.DetectFormat(entry.Path)

	if err != nil {
		return nil, err
	}

	operations, err := patch.ParsePatch(entry.Content)

	if err != nil {
		return nil, err
	}

	return patch.ApplyPatch(format, base, operations)
}

func describePatchFailure(failure *patch.Error) string {
	message := "The override cannot be applied"

	if failure.Path != "" {
		message += " at " + failure.Path
	}

	if failure.Line > 0 {
		message += fmt.Sprintf(" on line %d", failure.Line)
	}

	return message + ": " + failure.Reason + "."
}

func (resolver *resolver) finish() Result {
	paths := slices.Sorted(maps.Keys(resolver.files))

	resolver.compare(paths)
	resolver.verify()
	resolver.strip()

	result := Result{
		Manifest: release.Manifest{
			Format:   release.Format,
			Files:    make([]release.File, 0, len(paths)),
			Workload: resolver.validate(),
		},
		Content:   make(map[string][]byte, len(paths)),
		Assets:    map[string]Asset{},
		Files:     make(map[string][]Origin, len(paths)),
		Variables: resolver.variables,
		Workload:  resolver.origins,
		Protected: protection.Combined(resolver.protected),
	}

	var templates []Template

	for _, path := range paths {
		file := resolver.files[path]

		if asset := file.asset; asset != nil {
			result.Assets[path] = *asset
			result.Files[path] = file.origins
			result.Manifest.Format = release.FormatAssets

			result.Manifest.Files = append(result.Manifest.Files, release.File{
				Path: path, Digest: asset.Digest, Size: asset.Size, Executable: file.executable, Asset: true,
			})

			continue
		}

		digest := file.digest

		if digest == "" {
			digest = release.HashContent(file.content)
		}

		result.Content[digest] = file.content
		result.Files[path] = file.origins

		result.Manifest.Files = append(result.Manifest.Files, release.File{
			Path:       path,
			Digest:     digest,
			Size:       int64(len(file.content)),
			Executable: file.executable,
			Template:   file.template,
		})

		if file.template {
			templates = append(templates, Template{Path: path, Content: file.content})
		}
	}

	workload := result.Manifest.Workload
	references := collectReferencePaths(templates, workload.Environment)

	if workload.Hooks != (release.Hooks{}) {
		result.Manifest.Format = release.FormatHooks

		collectHookReferences(references, workload.Hooks)
	}

	if workload.UsesNative() {
		result.Manifest.Format = release.FormatNative
	}

	if workload.UsesOperating() {
		result.Manifest.Format = release.FormatOperating

		collectProcedureReferences(references, workload)
	}

	for _, setting := range workload.Settings {
		if release.IsGlobPath(setting.Path) {
			result.Manifest.Format = release.FormatPatterns

			break
		}
	}

	resolver.adjust(paths, workload, references)

	// An agent that does not supply this value would refuse the release only after its content was downloaded.
	if len(references[MemoryLimit]) > 0 {
		result.Manifest.Format = release.FormatOperating
	}

	if workload.UsesMetrics() {
		result.Manifest.Format = release.FormatMetrics
	}

	if workload.Hooks.Changes != nil {
		result.Manifest.Format = release.FormatChanges
	}

	if refersToPanel(references) {
		result.Manifest.Format = release.FormatPanel
	}

	if path, volume := result.Manifest.FindHidden(); path != "" {
		message := "The volume " + volume + " is mounted over this file, so the application could never see it."

		resolver.report(Violation{Code: CodeCollision, Path: path, Paths: []string{path}, Message: message})
	}

	result.Manifest.Variables = resolver.bind(references, workload)

	return result
}

// compare rejects trees that a case-insensitive filesystem would merge, and files used as directories.
func (resolver *resolver) compare(paths []string) {
	files := make(map[string]string, len(paths))
	directories := map[string]string{}
	reported := map[string]bool{}

	report := func(path string, other string, message string) {
		resolver.report(Violation{Code: CodeCollision, Path: path, Paths: []string{other, path}, Message: message})
	}

	for _, path := range paths {
		folded := foldPathCase(path)

		if other, ok := files[folded]; ok {
			report(path, other, "Two paths differ only by case.")

			continue
		}

		files[folded] = path
	}

	for _, path := range paths {
		for index := range len(path) {
			if path[index] != '/' {
				continue
			}

			directory := path[:index]
			folded := foldPathCase(directory)

			if other, ok := files[folded]; ok {
				report(path, other, "A file is also used as a directory.")

				break
			}

			other, ok := directories[folded]

			if !ok {
				directories[folded] = directory

				continue
			}

			if other != directory {
				if !reported[directory] {
					report(directory, other, "Two directories differ only by case.")
				}

				reported[directory] = true

				break
			}
		}
	}
}

func (resolver *resolver) validate() release.Workload {
	workload, problems := decodeWorkloadStrictly(resolver.workload)

	if containsNullItem(resolver.workload) {
		problems = append(problems, "a list must not contain null")
	}

	// Rules checked against a partly decoded workload would report consequences of the fields already named.
	if len(problems) == 0 {
		problems = checkWorkloadRules(workload)
	}

	for _, problem := range problems {
		message := "Invalid workload: " + problem + "."

		resolver.report(Violation{Code: CodeWorkload, Path: WorkloadPath, Message: message})
	}

	return addPanelVariables(workload)
}

// bind returns the referenced variables in name order and reports references that nothing defines. The agent supplies
// reserved names, so the manifest omits them.
func (resolver *resolver) bind(references map[string][]string, workload release.Workload) []release.Variable {
	defined := make(map[string]bool, len(resolver.variables))
	variables := []release.Variable{}

	for name := range resolver.variables {
		defined[name] = true
	}

	for _, port := range workload.Ports {
		defined[PortPrefix+port.Name] = true
	}

	if workload.MemoryLimit() > 0 {
		defined[MemoryLimit] = true
	}

	for _, missing := range selectUndefinedNames(references, defined) {
		message := "No entry defines this variable."

		if strings.HasPrefix(missing.Name, Prefix) {
			message = "Runtime supplies no variable with this reserved name."
		}

		if strings.HasPrefix(missing.Name, PortPrefix) {
			message = "The workload declares no port with this name."
		}

		if missing.Name == MemoryLimit {
			message = "The workload sets no memory limit."
		}

		resolver.report(Violation{Code: CodeUndefined, Path: missing.Name, Paths: missing.Paths, Message: message})
	}

	for _, name := range slices.Sorted(maps.Keys(references)) {
		if source, ok := resolver.variables[name]; ok {
			variables = append(variables, release.Variable{Name: name, Literal: source.Literal, Secret: source.Secret})
		}
	}

	return variables
}
