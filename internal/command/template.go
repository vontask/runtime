package command

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var templates = view[client.Template]{
	titles: []string{"NAME", "ID", "SCOPE ID", "VERSION", "UPDATED", "DESCRIPTION"},
	row: func(item client.Template) []string {
		return []string{
			item.Name, item.ID.String(), item.ScopeID.String(), number(item.LatestVersion), moment(item.UpdatedAt),
			item.Description,
		}
	},
	name: func(item client.Template) string { return item.ID.String() },
}

var templateVersions = view[client.TemplateVersion]{
	titles: []string{"VERSION", "TEMPLATE ID", "DIGEST", "ORIGIN", "NOTE", "AUTHOR", "CREATED"},
	row: func(item client.TemplateVersion) []string {
		return []string{
			number(item.Version), item.TemplateID.String(), item.Digest, optional(item.Origin), optional(item.Note),
			item.Author.Name, moment(item.CreatedAt),
		}
	},
	name: func(item client.TemplateVersion) string { return number(item.Version) },
}

var templateUses = view[client.TemplateUse]{
	titles: []string{"SCOPE", "SCOPE ID", "ENVIRONMENT ID", "VERSION"},
	row: func(item client.TemplateUse) []string {
		return []string{item.ScopePath, item.ScopeID.String(), optional(item.EnvironmentID), number(item.Version)}
	},
	name: func(item client.TemplateUse) string { return item.EntryID.String() },
}

// pattern resolves a template by ID or name, optionally among those of one scope.
func (cli *console) pattern(ctx context.Context, space uuid.UUID, reference string, scope *uuid.UUID) (uuid.UUID, error) {
	return lookup("template", reference, func(limit *int, cursor *string) (*http.Response, error) {
		params := &client.ListTemplatesParams{Limit: limit, Cursor: cursor, ScopeID: scope}

		return cli.api.ListTemplates(ctx, space, params)
	},
		func(item client.Template) uuid.UUID { return item.ID },
		func(item client.Template) string { return item.Name })
}

func (cli *console) templates() *cobra.Command {
	var scope, note, name, description string
	var archived bool

	holder := func(ctx context.Context, space uuid.UUID) (*uuid.UUID, error) {
		found, _, err := cli.filters(ctx, space, scope, "")

		return found, err
	}

	// named resolves the template argument shared by the commands that act on one template.
	named := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		within, err := holder(ctx, space)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.pattern(ctx, space, reference, within)

		return api, space, found, err
	}

	list := listed(cli, "list", "List templates.", 0, templates, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		within, err := holder(ctx, space)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListTemplatesParams{Limit: limit, Cursor: cursor, ScopeID: within, Archived: &archived}

			return api.ListTemplates(ctx, space, params)
		}, nil
	})

	list.Flags().BoolVar(&archived, "archived", false, "include archived templates")

	get := shown(cli, "get <template>", "Show a template.", 1, templates,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetTemplate(ctx, space, found)
		})

	history := listed(cli, "versions <template>", "List a template's versions, newest first.", 1, templateVersions,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListTemplateVersionsParams{Limit: limit, Cursor: cursor}

				return api.ListTemplateVersions(ctx, space, found, params)
			}, nil
		})

	version := shown(cli, "version <template> <version>", "Show a version. Use -o yaml for its definition.", 2,
		templateVersions, func(ctx context.Context, arguments []string) (*http.Response, error) {
			chosen, err := ordinal(arguments[1])

			if err != nil {
				return nil, err
			}

			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetTemplateVersion(ctx, space, found, chosen)
		})

	usages := listed(cli, "uses <template>", "List the applications, groups, and workspaces that pin a template, with the version.", 1, templateUses,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListTemplateUsesParams{Limit: limit, Cursor: cursor}

				return api.ListTemplateUses(ctx, space, found, params)
			}, nil
		})

	var update *cobra.Command

	update = shown(cli, "update <template>", "Change a template's name or description.", 1, templates,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.UpdateTemplate(ctx, space, found, client.TemplateUpdate{
				Name: changed(update, "name", &name), Description: changed(update, "description", &description),
			})
		})

	update.Flags().StringVar(&name, "name", "", "new name")
	update.Flags().StringVar(&description, "description", "", "new description")

	archive := removal("archive <template>", "Archive a template. Applications that pin it keep working.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.ArchiveTemplate(ctx, space, found)
		})

	restore := shown(cli, "restore <template>", "Restore an archived template.", 1, templates,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RestoreTemplate(ctx, space, found)
		})

	var file string
	var decided ruling

	add := submitted(cli, "add <template>", "Add a version from a definition.", 1, templateVersions,
		func(item client.TemplateVersion) *client.CredentialReport { return item.Credentials },
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			definition, err := cli.outline(file)

			if err != nil {
				return nil, err
			}

			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.TemplateVersionCreate{Definition: definition}

			if body.Credentials, err = decided.decisions(); err != nil {
				return nil, err
			}

			if note != "" {
				body.Note = &note
			}

			return api.CreateTemplateVersion(ctx, space, found, body)
		})

	add.Flags().StringVarP(&file, "file", "f", "", "definition in JSON or YAML, - for standard input")
	add.Flags().StringVar(&note, "note", "", "what changed")

	decided.bind(add)

	create, convert := cli.newTemplate(&scope), cli.importTemplate(&scope)

	for _, cmd := range []*cobra.Command{
		list, get, history, version, usages, update, archive, restore, add, create, convert,
	} {
		cmd.Flags().StringVar(&scope, "scope", "", "application, group, or workspace that holds the template")
	}

	return group("template", "Describe applications once and reuse them.",
		list, get, history, version, usages, create, add, update, convert, cli.useTemplate(), archive, restore)
}

func (cli *console) outline(path string) (client.TemplateDefinition, error) {
	content, err := cli.source(path)

	if err != nil {
		return nil, err
	}

	return document(content)
}

func (cli *console) newTemplate(scope *string) *cobra.Command {
	var file, note, description string
	var decided ruling

	cmd := submitted(cli, "create <name>", "Create a template from a definition.", 1, templates,
		func(item client.Template) *client.CredentialReport { return item.Credentials },
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			definition, err := cli.outline(file)

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.TemplateCreate{Name: arguments[0], Description: &description, Definition: definition}

			if body.Credentials, err = decided.decisions(); err != nil {
				return nil, err
			}

			if note != "" {
				body.Note = &note
			}

			if body.ScopeID, err = cli.scope(ctx, space, *scope); err != nil {
				return nil, err
			}

			return api.CreateTemplate(ctx, space, body)
		})

	cmd.Example = "  runtime template create \"Minecraft Paper\" --scope minecraft -f minecraft-paper.json"

	cmd.Flags().StringVarP(&file, "file", "f", "", "definition in JSON or YAML, - for standard input")
	cmd.Flags().StringVar(&note, "note", "", "what this version contains")
	cmd.Flags().StringVar(&description, "description", "", "what the template is for")

	decided.bind(cmd)

	return cmd
}

func (cli *console) importTemplate(scope *string) *cobra.Command {
	var name, description, note, target string
	var port int
	var rehearsal bool
	var decided ruling

	cmd := leaf("import <file>", "Convert a Pterodactyl or Pelican Egg into a template.", 1,
		func(ctx context.Context, arguments []string) error {
			content, err := cli.source(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.TemplateImport{Content: string(content), Preview: &rehearsal}

			if body.Credentials, err = decided.decisions(); err != nil {
				return err
			}

			if body.ScopeID, err = cli.scope(ctx, space, *scope); err != nil {
				return err
			}

			if name != "" {
				body.Name = &name
			}

			if description != "" {
				body.Description = &description
			}

			if note != "" {
				body.Note = &note
			}

			if port != 0 {
				body.Port = &port
			}

			if target != "" {
				found, err := cli.pattern(ctx, space, target, nil)

				if err != nil {
					return err
				}

				body.TemplateID = &found
			}

			result, err := fetch[client.TemplateConversion](api.ImportTemplate(ctx, space, body))

			if err != nil {
				return err
			}

			return cli.conversion(result)
		})

	cmd.Long = "Convert an exported Egg and report what was converted, what changed, and what has no equivalent.\n" +
		"None of the Egg's scripts run during the import."
	cmd.Example = "  runtime template import egg-paper.json --scope minecraft --preview"

	cmd.Flags().StringVar(&name, "name", "", "name of the new template (default the Egg's name)")
	cmd.Flags().StringVar(&description, "description", "", "description of the new template (default the Egg's description)")
	cmd.Flags().StringVar(&note, "note", "", "note stored with the imported version")
	cmd.Flags().StringVar(&target, "template", "", "add a version to this template instead of creating one")
	cmd.Flags().IntVar(&port, "port", 0, "port the application listens on (default 25565)")
	cmd.Flags().BoolVar(&rehearsal, "preview", false, "convert without storing anything")

	decided.bind(cmd)

	return cmd
}

// conversion prints the report of an import, or the whole result in a structured format.
func (cli *console) conversion(result record[client.TemplateConversion]) error {
	if done, err := cli.structured(result.raw); done {
		return err
	}

	stored := result.value.Template

	if cli.flags.format == formatName {
		if stored == nil {
			return nil
		}

		return show(cli, templates, record[client.Template]{value: *stored})
	}

	if stored == nil {
		cli.note("Nothing was stored.")

		if report := result.value.Credentials; report != nil && len(report.Warnings) > 0 {
			cli.note("The Egg seems to hold credentials. Decide about them with --credentials or --credential.")

			if err := cli.tabulate(cli.streams.Errors, report.Warnings); err != nil {
				return err
			}
		}
	} else {
		cli.note("Stored as version %d of template %s, %s.", stored.LatestVersion, stored.Name, stored.ID)
		cli.disclose(result.value.Credentials)
	}

	rows := make([][]string, len(result.value.Report))

	for index, finding := range result.value.Report {
		rows[index] = []string{string(finding.Outcome), finding.Field, finding.Message}
	}

	return cli.table(cli.streams.Output, []string{"OUTCOME", "FIELD", "RESULT"}, rows)
}

func (cli *console) useTemplate() *cobra.Command {
	var env string
	var version int
	var literals, secrets []string
	var decided ruling

	cmd := leaf("use <template> <draft> <scope>", "Pin a template version in a draft.", 3,
		func(ctx context.Context, arguments []string) error {
			api, space, draft, err := cli.selection(ctx, arguments[1])

			if err != nil {
				return err
			}

			var body client.TemplateApply

			if body.Credentials, err = decided.decisions(); err != nil {
				return err
			}

			if body.TemplateID, err = cli.pattern(ctx, space, arguments[0], nil); err != nil {
				return err
			}

			if body.ScopeID, err = cli.scope(ctx, space, arguments[2]); err != nil {
				return err
			}

			if env != "" {
				stage, err := cli.environment(ctx, space, env)

				if err != nil {
					return err
				}

				body.EnvironmentID = &stage
			}

			if version != 0 {
				body.Version = &version
			}

			values, err := cli.assign(ctx, space, literals, secrets)

			if err != nil {
				return err
			}

			body.Variables = &values

			written, err := fetch[client.ChangeList](api.ApplyTemplate(ctx, space, draft, body))

			if err != nil {
				return err
			}

			result := listing[client.Change]{}

			for _, change := range written.value.Items {
				content, err := encode(change)

				if err != nil {
					return err
				}

				result.items = append(result.items, record[client.Change]{value: change, raw: content})
			}

			if err := present(cli, changes, result); err != nil {
				return err
			}

			for _, change := range written.value.Items {
				cli.disclose(change.Credentials)
			}

			return nil
		})

	cmd.Long = "Pin a template version in a draft and set the variables it needs.\n" +
		"Preview the draft, or compare it with \"runtime draft diff\", before you publish it."
	cmd.Example = "  runtime template use \"Minecraft Paper\" \"New lobby\" bukkit/lobby --set minecraft-version=1.21.8"

	cmd.Flags().StringVar(&env, "env", "", "apply to one environment only")
	cmd.Flags().IntVar(&version, "version", 0, "version to pin (default the newest now)")
	cmd.Flags().StringArrayVar(&literals, "set", nil, "public value as name=value, repeatable")
	cmd.Flags().StringArrayVar(&secrets, "secret", nil, "stored secret as name=secret, repeatable")

	decided.bind(cmd)

	return cmd
}

// assign turns name=value flags into variable sources.
func (cli *console) assign(
	ctx context.Context, space uuid.UUID, literals, secrets []string,
) ([]client.TemplateValue, error) {
	values := []client.TemplateValue{}

	for _, assignment := range literals {
		name, value, found := strings.Cut(assignment, "=")

		if !found {
			return nil, usage("--set takes name=value.")
		}

		values = append(values, client.TemplateValue{Name: name, Source: client.VariableSource{Literal: &value}})
	}

	for _, assignment := range secrets {
		name, reference, found := strings.Cut(assignment, "=")

		if !found {
			return nil, usage("--secret takes name=secret, where secret is a name or ID.")
		}

		id, err := cli.vault(ctx, space, reference, nil)

		if err != nil {
			return nil, err
		}

		source := client.VariableSource{Secret: &client.SecretReference{ID: id}}

		values = append(values, client.TemplateValue{Name: name, Source: source})
	}

	return values, nil
}
