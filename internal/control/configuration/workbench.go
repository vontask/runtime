package configuration

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/resolve"
)

// Workbench tries changes to one application on one snapshot without a draft. It authorises nothing.
type Workbench struct {
	snapshot *snapshot

	target target

	environments []uuid.UUID

	before resolution
}

// SourceFile is a resolved file with its references.
type SourceFile struct {
	Content []byte

	Digest string

	Executable bool

	Template bool

	// Asset is true for a binary, whose content is left out.
	Asset bool

	// Revision is the latest one that contributed to the file.
	Revision int64
}

// OwnedEntry is the file, patch, or exclusion that the application itself has for a path.
type OwnedEntry struct {
	Kind generated.EntryKind

	Mandatory bool

	Executable bool

	Template bool

	Content []byte

	Patch []byte

	Include []uuid.UUID

	Exclude []uuid.UUID

	Revision int64
}

// Trial is what the application would be with some changes.
type Trial struct {
	snapshot *snapshot

	after resolution

	// Violations are those that the changes introduce, in any environment.
	Violations []generated.Violation
}

// OpenWorkbench reads the latest configuration of an application. Give it a transaction that reads one snapshot.
func OpenWorkbench(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	application uuid.UUID,
	environment uuid.UUID,
) (*Workbench, error) {
	revision, err := chooseRevision(ctx, source, workspace, nil)

	if err != nil {
		return nil, err
	}

	tree, err := loadTree(ctx, source, workspace, revision, region{places: []uuid.UUID{application}})

	if err != nil {
		return nil, err
	}

	bench := &Workbench{target: target{scope: application, environment: environment}}

	bench.environments, err = listEnvironments(ctx, source, workspace)

	if err != nil {
		return nil, err
	}

	if !slices.Contains(bench.environments, environment) {
		bench.environments = append(bench.environments, environment)
	}

	bench.snapshot, err = loadSnapshot(ctx, source, workspace, revision, tree, bench.environments)

	if err != nil {
		return nil, err
	}

	targets := []target{bench.target}

	err = bench.snapshot.resolveTargets(ctx, source, targets, func(_ int, before resolution, _ resolution) {
		bench.before = before
	})

	return bench, err
}

// Revision returns the revision that the workbench read.
func (bench *Workbench) Revision() int64 {
	return bench.snapshot.revision
}

// ReadFile returns the published file at a path.
func (bench *Workbench) ReadFile(path string) (SourceFile, bool) {
	return bench.snapshot.readFile(bench.before.result, path)
}

// ReadFile returns the file that the changes lead to.
func (trial Trial) ReadFile(path string) (SourceFile, bool) {
	return trial.snapshot.readFile(trial.after.result, path)
}

func (snapshot *snapshot) readFile(result resolve.Result, path string) (SourceFile, bool) {
	for _, file := range result.Manifest.Files {
		if file.Path != path {
			continue
		}

		found := SourceFile{
			Content: result.Content[file.Digest], Digest: file.Digest, Executable: file.Executable,
			Template: file.Template, Asset: file.Asset,
		}

		for _, origin := range result.Files[path] {
			if revision := snapshot.origins[origin.EntryID].revision; revision != nil {
				found.Revision = max(found.Revision, *revision)
			}
		}

		return found, true
	}

	return SourceFile{}, false
}

// ReadEntry returns what the application itself has at a path, for one environment or for all of them.
func (bench *Workbench) ReadEntry(
	ctx context.Context,
	source database.Source,
	environment *uuid.UUID,
	path string,
) (*OwnedEntry, error) {
	key := record{scope: bench.target.scope, environment: environment, kind: generated.EntryKindFile, path: path}
	found, exists := bench.snapshot.findPublished(key)

	if !exists {
		return nil, nil
	}

	owned := &OwnedEntry{
		Kind:       found.kind,
		Mandatory:  found.mandatory,
		Executable: found.executable,
		Template:   found.template,
		Patch:      found.patch,
		Include:    found.include,
		Exclude:    found.exclude,
		Revision:   *found.revision,
	}

	if found.digest == nil {
		return owned, nil
	}

	content, err := ReadBlob(ctx, source, bench.snapshot.workspace, *found.digest)
	owned.Content = content

	return owned, err
}

// TryChanges resolves the application in every environment with the changes applied.
func (bench *Workbench) TryChanges(
	ctx context.Context,
	source database.Source,
	changes []generated.ChangePut,
) (Trial, error) {
	drafted := *bench.snapshot

	drafted.origins = maps.Clone(bench.snapshot.origins)
	drafted.supplied = map[string][]byte{}

	records := make([]record, len(changes))

	for index, change := range changes {
		parsed, content, err := parseChange(change)

		if err != nil {
			return Trial{}, err
		}

		parsed.change = new(uuid.New())

		if parsed.digest != nil {
			parsed.size = new(int64(len(content)))
			drafted.supplied[*parsed.digest] = content
		}

		records[index] = parsed
	}

	drafted.applyDraft(records)

	targets := make([]target, len(bench.environments))
	problems := make([][]generated.Violation, len(targets))
	trial := Trial{snapshot: &drafted}

	for index, environment := range bench.environments {
		targets[index] = target{scope: bench.target.scope, environment: environment}
	}

	err := drafted.resolveTargets(ctx, source, targets, func(index int, before resolution, after resolution) {
		problems[index] = drafted.describeViolations(targets[index], after.violations, before.violations)

		// Each index is visited once, and only one of them is the target.
		if targets[index] == bench.target {
			trial.after = after
		}
	})

	if err != nil {
		return Trial{}, fmt.Errorf("resolve changes: %w", err)
	}

	for _, violation := range slices.Concat(problems...) {
		// The change exists only here, so its ID would lead nowhere.
		violation.ChangeID = nil

		if violation.Introduced {
			trial.Violations = append(trial.Violations, violation)
		}
	}

	return trial, nil
}
