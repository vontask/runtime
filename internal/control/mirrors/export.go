package mirrors

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/intake"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/template"
)

// build stores the tree of a snapshot and lists what it leaves out. The policies must be resolved.
func (builder *builder) build(
	ctx context.Context,
	source database.Source,
	loaded *snapshot,
) (plumbing.Hash, []generated.MirrorOmission, error) {
	root := newFolder()
	omissions := []generated.MirrorOmission{}

	if err := builder.place(root, fileReadme, []byte(readme)); err != nil {
		return plumbing.ZeroHash, nil, err
	}

	if err := builder.place(root, fileAttributes, []byte(attributes)); err != nil {
		return plumbing.ZeroHash, nil, err
	}

	for _, file := range []struct {
		name string

		value any
	}{
		{fileMirror, loaded.Header},
		{fileEnvironments, loaded.Environments},
		{fileSecrets, loaded.Secrets},
		{fileAssets, loaded.Assets},
		{fileDatastores, loaded.Datastores},
	} {
		if err := builder.write(root, file.name, file.value); err != nil {
			return plumbing.ZeroHash, nil, err
		}
	}

	taken := map[string]bool{}

	for _, found := range loaded.Templates {
		into := root.enter(folderTemplates, distinguish(taken, slugify(found.Name), found.ID))
		left, err := builder.addTemplate(ctx, source, into, found)

		if err != nil {
			return plumbing.ZeroHash, nil, err
		}

		omissions = append(omissions, left...)
	}

	homes, err := builder.addScopes(root, loaded.Scopes)

	if err != nil {
		return plumbing.ZeroHash, nil, err
	}

	left, err := builder.addEntries(ctx, source, homes, loaded)

	if err != nil {
		return plumbing.ZeroHash, nil, err
	}

	tree, err := builder.plant(root)

	return tree, append(omissions, left...), err
}

func (builder *builder) addScopes(root *folder, scopes []scopeRow) (map[uuid.UUID]*folder, error) {
	homes := map[uuid.UUID]*folder{}
	taken := map[uuid.UUID]map[string]bool{}

	// Parents come before their children.
	for _, scope := range scopes {
		home := root.enter(folderScopes)
		taken[scope.ID] = map[string]bool{}

		// The slugs of today can be equal for two scopes that only an older revision places side by side.
		if scope.Parent != nil {
			name := distinguish(taken[*scope.Parent], scope.Slug, scope.ID)
			home = homes[*scope.Parent].enter(folderChildren, name)
		}

		homes[scope.ID] = home

		if err := builder.write(home, fileScope, scope.scopeFile); err != nil {
			return nil, err
		}
	}

	return homes, nil
}

func (builder *builder) addTemplate(
	ctx context.Context,
	source database.Source,
	into *folder,
	found templateRow,
) ([]generated.MirrorOmission, error) {
	const statement = "SELECT definition::text FROM template_versions WHERE template_id = $1 AND version = $2"

	var omissions []generated.MirrorOmission

	location := intake.Location{Scope: found.Scope}

	for _, version := range found.Stored {
		var definition string

		key := strings.Join([]string{"template", found.ID.String(), strconv.Itoa(version.Version)}, "/")
		findings, examined := builder.findings[key]
		stored, kept := builder.contents[key]

		// A version never changes, so its content is read once for each connection to the repository.
		if !examined {
			if err := source.QueryRow(ctx, statement, found.ID, version.Version).Scan(&definition); err != nil {
				return nil, fmt.Errorf("read template version: %w", err)
			}

			subjects, err := dissect([]byte(definition))

			if err != nil {
				return nil, err
			}

			for _, subject := range subjects {
				findings = append(findings, builder.examine(location, subject)...)
			}

			builder.findings[key] = findings
		}

		public := templateVersion{Version: version.Version, Note: version.Note}
		public.Withheld, public.Allowed = builder.judge(findings, version.Allowed)

		if public.Withheld != "" {
			omissions = append(omissions, generated.MirrorOmission{
				TemplateID: &found.ID, Version: new(version.Version), ScopeID: found.Scope,
				Kind: generated.MirrorOmissionTemplate, Path: found.Name,
				Reason: generated.MirrorOmissionReason(public.Withheld),
			})
			found.Versions = append(found.Versions, public)

			continue
		}

		if !kept {
			content, err := indent([]byte(definition))

			if err != nil {
				return nil, err
			}

			if stored, err = builder.store(content); err != nil {
				return nil, err
			}

			builder.contents[key] = stored
		}

		public.Digest = stored.digest
		found.Versions = append(found.Versions, public)

		into.put(strconv.Itoa(version.Version)+".json", stored.hash, false)
	}

	return omissions, builder.write(into, fileTemplate, found.templateFile)
}

// dissect lists everything in a template that people enter, as the intake of templates does.
func dissect(content []byte) ([]intake.Subject, error) {
	definition, err := template.Parse(content)

	if err != nil {
		return nil, fmt.Errorf("read template: %w", err)
	}

	var subjects []intake.Subject

	for _, file := range definition.Files {
		content, err := file.Content()

		if err != nil {
			return nil, fmt.Errorf("read template file: %w", err)
		}

		subjects = append(subjects, intake.Subject{
			Kind: intake.KindFile, Path: file.Path, Content: content, Template: file.Template,
		})
	}

	for _, variable := range definition.Variables {
		if variable.Default == nil {
			continue
		}

		subjects = append(subjects, intake.Subject{
			Kind: intake.KindVariable, Path: variable.Name, Content: []byte(*variable.Default),
		})
	}

	if len(definition.Workload) > 0 {
		subjects = append(subjects, intake.Subject{
			Kind: intake.KindWorkload, Path: string(intake.KindWorkload), Content: definition.Workload,
		})
	}

	return subjects, nil
}

// layer collects the entries of one scope, for one environment or for all of them.
type layer struct {
	location intake.Location

	folder *folder

	entries []entryFile

	variables map[string]variableFile
}

// choose returns the path, or a place by ID where the path would need a file and a directory of the same name.
func (layer *layer) choose(path string, id uuid.UUID) string {
	if layer.folder.admits(path) {
		return path
	}

	return folderMoved + "/" + id.String()
}

func (builder *builder) addEntries(
	ctx context.Context,
	source database.Source,
	homes map[uuid.UUID]*folder,
	loaded *snapshot,
) ([]generated.MirrorOmission, error) {
	slugs := map[uuid.UUID]string{}
	names := map[uuid.UUID]string{}
	layers := map[intake.Location]*layer{}

	var omissions []generated.MirrorOmission

	for _, environment := range loaded.Environments {
		slugs[environment.ID] = environment.Slug
	}

	for _, secret := range loaded.Secrets {
		names[secret.ID] = secret.Name
	}

	for _, entry := range loaded.Entries {
		home, reached := homes[entry.Scope]

		// A deleted scope keeps its entries, and appears in no commit.
		if !reached {
			continue
		}

		location := intake.Locate(entry.Scope, entry.Environment)
		current := layers[location]

		if current == nil {
			path := []string{folderGeneral}

			if entry.Environment != nil {
				path = []string{folderEnvironments, slugs[*entry.Environment]}
			}

			current = &layer{location: location, folder: home.enter(path...), variables: map[string]variableFile{}}
			layers[location] = current
		}

		public, err := builder.addEntry(ctx, source, current, entry, names)

		if err != nil {
			return nil, err
		}

		current.entries = append(current.entries, public)

		if public.Withheld != "" {
			omissions = append(omissions, generated.MirrorOmission{
				EntryID: &public.ID, ScopeID: entry.Scope, EnvironmentID: entry.Environment,
				Kind: generated.MirrorOmissionKind(entry.Kind), Path: entry.Path,
				Reason: generated.MirrorOmissionReason(public.Withheld),
			})
		}
	}

	for _, current := range layers {
		slices.SortFunc(current.entries, func(first entryFile, second entryFile) int {
			return strings.Compare(first.Kind+"/"+first.Path, second.Kind+"/"+second.Path)
		})

		if err := builder.write(current.folder, fileEntries, current.entries); err != nil {
			return nil, err
		}

		if len(current.variables) == 0 {
			continue
		}

		if err := builder.write(current.folder, fileVariables, current.variables); err != nil {
			return nil, err
		}
	}

	return omissions, nil
}

func (builder *builder) addEntry(
	ctx context.Context,
	source database.Source,
	into *layer,
	entry entryRow,
	names map[uuid.UUID]string,
) (entryFile, error) {
	switch generated.EntryKind(entry.Kind) {
	case generated.EntryKindExclusion, generated.EntryKindAsset:
		return entry.entryFile, nil
	case generated.EntryKindVariable:
		return builder.addVariable(into, entry, names), nil
	case generated.EntryKindFile:
		return builder.addFile(ctx, source, into, entry)
	default:
		return builder.addDocument(into, entry)
	}
}

func (builder *builder) addVariable(into *layer, entry entryRow, names map[uuid.UUID]string) entryFile {
	public := entry.entryFile

	if entry.Secret != nil {
		public.File = fileVariables
		into.variables[entry.Path] = variableFile{Secret: &secretUse{
			ID: *entry.Secret, Name: names[*entry.Secret], Version: entry.SecretVersion,
		}}

		return public
	}

	content := []byte(*entry.Literal)
	findings := builder.examine(into.location, intake.Subject{
		Kind: intake.KindVariable, Path: entry.Path, Content: content,
	})
	public.Withheld, public.Allowed = builder.judge(findings, entry.Permitted)

	if public.Withheld != "" {
		return public
	}

	public.File = fileVariables
	public.Digest = release.HashContent(content)
	into.variables[entry.Path] = variableFile{Literal: entry.Literal}

	return public
}

// addDocument adds a patch or a workload, whose content came with the snapshot.
func (builder *builder) addDocument(into *layer, entry entryRow) (entryFile, error) {
	public := entry.entryFile
	subject := intake.Subject{Kind: intake.KindPatch, Path: entry.Path, Content: entry.Patch, Template: entry.Template}
	path := folderPatches + "/" + escapePath(entry.Path) + ".json"

	if entry.Kind == string(generated.EntryKindWorkload) {
		subject = intake.Subject{Kind: intake.KindWorkload, Path: entry.Path, Content: entry.Workload}
		path = fileWorkload
	}

	public.Withheld, public.Allowed = builder.judge(builder.examine(into.location, subject), entry.Permitted)

	if public.Withheld != "" {
		return public, nil
	}

	content, err := indent(subject.Content)

	if err != nil {
		return public, err
	}

	stored, err := builder.store(content)

	if err != nil {
		return public, err
	}

	public.Digest = stored.digest
	public.File = into.choose(path, entry.ID)

	into.folder.put(public.File, stored.hash, false)

	return public, nil
}

func (builder *builder) addFile(
	ctx context.Context,
	source database.Source,
	into *layer,
	entry entryRow,
) (entryFile, error) {
	public := entry.entryFile
	rules, err := json.Marshal(builder.rules[into.location])

	if err != nil {
		return public, fmt.Errorf("encode policy: %w", err)
	}

	key := strings.Join([]string{entry.Content, entry.Path, strconv.FormatBool(entry.Template), string(rules)}, "\x00")
	findings, examined := builder.findings[key]
	stored, kept := builder.contents[entry.Content]

	var content []byte

	if !examined || !kept {
		content, err = configuration.ReadBlob(ctx, source, builder.workspace, entry.Content)

		if err != nil {
			return public, err
		}
	}

	if !examined {
		findings = builder.examine(into.location, intake.Subject{
			Kind: intake.KindFile, Path: entry.Path, Content: content, Template: entry.Template,
		})
		builder.findings[key] = findings
	}

	public.Withheld, public.Allowed = builder.judge(findings, entry.Permitted)

	if public.Withheld != "" {
		public.Size = nil

		return public, nil
	}

	if !kept {
		if stored, err = builder.store(content); err != nil {
			return public, err
		}

		builder.contents[entry.Content] = stored
	}

	public.Digest = stored.digest
	public.File = into.choose(folderFiles+"/"+escapePath(entry.Path), entry.ID)

	into.folder.put(public.File, stored.hash, entry.Executable)

	return public, nil
}
