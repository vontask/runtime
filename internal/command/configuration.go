package command

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var entries = view[client.Entry]{
	titles: []string{"ID", "KIND", "PATH", "ENVIRONMENT ID", "REVISION", "DELETED"},
	row: func(item client.Entry) []string {
		return []string{
			item.ID.String(), string(item.Kind), item.Path, optional(item.EnvironmentID), number(item.Revision),
			fmt.Sprint(item.Deleted),
		}
	},
	name: func(item client.Entry) string { return item.ID.String() },
}

// copy writes raw content to standard output unchanged.
func (cli *console) copy(response *http.Response, err error) error {
	content, err := receive(response, err)

	if err != nil {
		return err
	}

	_, err = cli.streams.Output.Write(content)

	return err
}

func (cli *console) entries() *cobra.Command {
	var env, kind string
	var revision int64

	var list, get, content *cobra.Command

	list = listed(cli, "list <scope>", "List entries held at an application, group, or workspace.", 1, entries,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			scope, err := cli.scope(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			_, stage, err := cli.filters(ctx, space, "", env)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListEntriesParams{
					Limit:         limit,
					Cursor:        cursor,
					EnvironmentID: stage,
					Revision:      changed(list, "revision", &revision),
				}

				if kind != "" {
					chosen := client.EntryKind(kind)

					params.Kind = &chosen
				}

				return api.ListEntries(ctx, space, scope, params)
			}, nil
		})

	list.Flags().StringVar(&env, "env", "", "only entries for this environment")
	list.Flags().StringVar(&kind, "kind", "", "only this kind")
	list.Flags().Int64Var(&revision, "revision", 0, "revision to read (default latest)")

	get = shown(cli, "get <entry-id>", "Show an entry.", 1, entries,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := &client.GetEntryParams{Revision: changed(get, "revision", &revision)}

			return api.GetEntry(ctx, space, found, params)
		})

	get.Flags().Int64Var(&revision, "revision", 0, "revision to read (default latest)")

	content = leaf("content <entry-id>", "Write the bytes of a file entry.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			params := &client.ReadEntryParams{Revision: changed(content, "revision", &revision)}

			return cli.copy(api.ReadEntry(ctx, space, found, params))
		})

	content.Flags().Int64Var(&revision, "revision", 0, "revision to read (default latest)")

	return group("entry", "Read published configuration entries.", list, get, content)
}

func (cli *console) revisions() *cobra.Command {
	list := listed(cli, "list", "List revisions, newest first.", 0, revisions,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListRevisions(ctx, space, &client.ListRevisionsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	parse := func(reference string) (int64, error) {
		value, err := strconv.ParseInt(reference, 10, 64)

		if err != nil || value < 1 {
			return 0, usage("A revision is a positive number.")
		}

		return value, nil
	}

	get := shown(cli, "get <number>", "Show a revision.", 1, revisions,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			value, err := parse(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetRevision(ctx, space, value)
		})

	written := listed(cli, "entries <number>", "List what a revision wrote.", 1, entries,
		func(ctx context.Context, arguments []string) (pager, error) {
			value, err := parse(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.InspectRevisionParams{Limit: limit, Cursor: cursor}

				return api.InspectRevision(ctx, space, value, params)
			}, nil
		})

	return group("revision", "Read published revisions, and return to one.", list, get, written, cli.revert(parse))
}

func (cli *console) revert(parse func(string) (int64, error)) *cobra.Command {
	var undo bool
	var scope, env, title string

	cmd := leaf("revert <number>", "Draft the return to a revision, or undo one with --undo.", 1,
		func(ctx context.Context, arguments []string) error {
			value, err := parse(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.RevertRequest{Mode: client.RevertModeRestore}

			if undo {
				body.Mode = client.RevertModeUndo
			}

			if title != "" {
				body.Title = &title
			}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return err
				}

				body.ScopeID = &found
			}

			if env != "" {
				found, err := cli.environment(ctx, space, env)

				if err != nil {
					return err
				}

				body.EnvironmentID = &found
			}

			result, err := fetch[client.RevertResult](api.RevertRevision(ctx, space, value, body))

			if err != nil {
				return err
			}

			for _, skipped := range result.value.Skipped {
				line := fmt.Sprintf("Left out: %s on %s: %s", skipped.Path, skipped.ScopeID, skipped.Message)

				fmt.Fprintln(cli.streams.Errors, printable(line))
			}

			return show(cli, reverts, result)
		})

	flags := cmd.Flags()

	flags.BoolVar(&undo, "undo", false, "take back what this revision wrote, instead of returning to it")
	flags.StringVar(&scope, "scope", "", "only entries held at this application, group, or workspace or beneath it")
	flags.StringVar(&env, "env", "", "only entries limited to this environment")
	flags.StringVar(&title, "title", "", "title of the draft")

	return cmd
}

// selector holds the flags that choose which effective configuration to resolve.
type selector struct {
	env      string
	draft    string
	revision int64
}

func (cli *console) resolution(
	ctx context.Context, cmd *cobra.Command, app string, chosen *selector,
) (uuid.UUID, uuid.UUID, *client.GetEffectiveParams, error) {
	_, space, err := cli.scoped(ctx)

	if err != nil {
		return uuid.Nil, uuid.Nil, nil, err
	}

	scope, stage, err := cli.pair(ctx, space, app, chosen.env)

	if err != nil {
		return uuid.Nil, uuid.Nil, nil, err
	}

	params := &client.GetEffectiveParams{EnvironmentID: stage, Revision: changed(cmd, "revision", &chosen.revision)}

	if chosen.draft != "" {
		draft, err := cli.draft(ctx, space, chosen.draft)

		if err != nil {
			return uuid.Nil, uuid.Nil, nil, err
		}

		params.DraftID = &draft
	}

	return space, scope, params, nil
}

func (cli *console) effective() *cobra.Command {
	var chosen selector

	bind := func(cmd *cobra.Command) *cobra.Command {
		cmd.Flags().StringVar(&chosen.env, "env", "", "environment")
		cmd.Flags().StringVar(&chosen.draft, "draft", "", "apply this draft over the revision")
		cmd.Flags().Int64Var(&chosen.revision, "revision", 0, "revision to resolve (default latest)")

		return cmd
	}

	resolved := func(use, short string, count int,
		print func(cmd *cobra.Command, result record[client.Effective], arguments []string) error,
	) *cobra.Command {
		return bind(&cobra.Command{
			Use:   use,
			Short: short,
			Args:  accept(count),
			RunE: func(cmd *cobra.Command, arguments []string) error {
				ctx := cmd.Context()

				space, scope, params, err := cli.resolution(ctx, cmd, arguments[0], &chosen)

				if err != nil {
					return err
				}

				result, err := fetch[client.Effective](cli.api.GetEffective(ctx, space, scope, params))

				if err != nil {
					return err
				}

				return print(cmd, result, arguments)
			},
		})
	}

	get := resolved("show <application>", "Show an application's resolved configuration.", 1,
		func(_ *cobra.Command, result record[client.Effective], _ []string) error {
			return cli.configured(result)
		})

	files := resolved("files <application>", "List an application's resolved files.", 1,
		func(_ *cobra.Command, result record[client.Effective], _ []string) error {
			var response struct {
				Files []record[client.EffectiveFile]
			}

			for _, file := range result.value.Files {
				raw, err := encode(file)

				if err != nil {
					return err
				}

				response.Files = append(response.Files, record[client.EffectiveFile]{value: file, raw: raw})
			}

			shape := view[client.EffectiveFile]{
				titles: []string{"PATH", "SIZE", "DIGEST", "TEMPLATE"},
				row: func(item client.EffectiveFile) []string {
					return []string{item.Path, number(item.Size), item.Digest, fmt.Sprint(item.Template)}
				},
				name: func(item client.EffectiveFile) string { return item.Path },
			}

			return present(cli, shape, listing[client.EffectiveFile]{items: response.Files})
		})

	explain := resolved("explain <application> <path|variable|workload>", "Show where a value comes from.", 2,
		func(_ *cobra.Command, result record[client.Effective], arguments []string) error {
			return cli.explain(result.value, arguments[1])
		})

	content := bind(&cobra.Command{
		Use:   "content <application> <path>",
		Short: "Write one resolved file before variable substitution.",
		Args:  accept(2),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			ctx := cmd.Context()

			space, scope, params, err := cli.resolution(ctx, cmd, arguments[0], &chosen)

			if err != nil {
				return err
			}

			return cli.copy(cli.api.ReadEffective(ctx, space, scope, &client.ReadEffectiveParams{
				EnvironmentID: params.EnvironmentID,
				Path:          arguments[1],
				Revision:      params.Revision,
				DraftID:       params.DraftID,
			}))
		},
	})

	return group("effective", "Resolve what an application would receive.", get, files, content, explain)
}

func source(value client.VariableSource) string {
	if value.Secret != nil {
		return "secret " + first(optional(value.Secret.Name), value.Secret.ID.String())
	}

	return optional(value.Literal)
}

func (cli *console) configured(result record[client.Effective]) error {
	if done, err := cli.structured(result.raw); done {
		return err
	}

	var rows [][]string

	for _, file := range result.value.Files {
		rows = append(rows, []string{"file", file.Path, file.Digest})
	}

	for _, variable := range result.value.Variables {
		rows = append(rows, []string{"variable", variable.Name, converted(variable.Source, variable.Conversion)})
	}

	rows = append(rows, []string{"workload", "workload", string(result.value.Workload)})

	if cli.flags.format == formatName {
		for _, row := range rows {
			fmt.Fprintln(cli.streams.Output, printable(row[1]))
		}

		return nil
	}

	return cli.table(cli.streams.Output, []string{"KIND", "PATH", "VALUE"}, rows)
}

func (cli *console) explain(result client.Effective, target string) error {
	var subject any
	var layers []client.Provenance

	for _, file := range result.Files {
		if file.Path == target {
			subject, layers = file, file.Provenance
		}
	}

	for _, variable := range result.Variables {
		if subject == nil && variable.Name == target {
			subject, layers = variable, []client.Provenance{variable.Provenance}
		}
	}

	if subject == nil && target == string(client.EntryKindWorkload) {
		subject = map[string]any{"workload": result.Workload, "provenance": result.WorkloadProvenance}

		layers = result.WorkloadProvenance
	}

	if subject == nil {
		message := fmt.Sprintf("No file or variable named %q.", target)

		return &failure{Code: "not_found", Message: message, exit: exitMissing}
	}

	content, err := encode(subject)

	if err != nil {
		return err
	}

	if done, err := cli.structured(content); done {
		return err
	}

	rows := make([][]string, len(layers))

	for index, layer := range layers {
		origin := "draft"

		if layer.Revision != nil {
			origin = "revision " + number(*layer.Revision)
		}

		rows[index] = []string{
			first(layer.ScopePath, "."), string(layer.Kind), origin, optional(layer.EnvironmentID),
			fmt.Sprint(layer.Mandatory),
		}
	}

	titles := []string{"SCOPE", "KIND", "FROM", "ENVIRONMENT ID", "MANDATORY"}

	return cli.table(cli.streams.Output, titles, rows)
}
