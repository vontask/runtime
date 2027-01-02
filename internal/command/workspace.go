package command

import (
	"context"
	"net/http"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var workspaces = view[client.Workspace]{
	titles: []string{"SLUG", "NAME", "REVISION", "ID"},
	row: func(item client.Workspace) []string {
		return []string{item.Slug, item.Name, number(item.Revision), item.ID.String()}
	},
	name: func(item client.Workspace) string { return item.Slug },
}

var environments = view[client.Environment]{
	titles: []string{"SLUG", "NAME", "ARCHIVED", "ID"},
	row: func(item client.Environment) []string {
		return []string{item.Slug, item.Name, elapsed(item.ArchivedAt), item.ID.String()}
	},
	name: func(item client.Environment) string { return item.Slug },
}

var scopes = view[client.Scope]{
	titles: []string{"PATH", "KIND", "NAME", "STATE", "ID"},
	row: func(item client.Scope) []string {
		return []string{first(item.Path, "."), string(item.Kind), item.Name, standing(item), item.ID.String()}
	},
	name: func(item client.Scope) string { return first(item.Path, ".") },
}

func standing(item client.Scope) string {
	switch {
	case item.DeletedAt != nil:
		return "deleted"
	case item.ArchivedAt != nil:
		return "archived"
	default:
		return "active"
	}
}

func (cli *console) workspaces() *cobra.Command {
	var name, slug string

	open := func(ctx context.Context, _ []string) (pager, error) {
		api, err := cli.connect()

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListWorkspaces(ctx, &client.ListWorkspacesParams{Limit: limit, Cursor: cursor})
		}, nil
	}

	list := listed(cli, "list", "List workspaces.", 0, workspaces, open)

	get := shown(cli, "get", "Show the selected workspace.", 0, workspaces,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetWorkspace(ctx, space)
		})

	create := shown(cli, "create <slug>", "Create a workspace.", 1, workspaces,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			body := client.WorkspaceCreate{Slug: arguments[0], Name: first(name, arguments[0])}

			return api.CreateWorkspace(ctx, body)
		})

	create.Flags().StringVar(&name, "name", "", "display name (default the slug)")

	var update *cobra.Command

	update = shown(cli, "update", "Rename the selected workspace.", 0, workspaces,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.UpdateWorkspace(ctx, space, client.WorkspaceUpdate{
				Name: changed(update, "name", &name),
				Slug: changed(update, "slug", &slug),
			})
		})

	update.Flags().StringVar(&name, "name", "", "new display name")
	update.Flags().StringVar(&slug, "slug", "", "new slug")

	return group("workspace", "Manage workspaces.", list, get, create, update)
}

func (cli *console) environments() *cobra.Command {
	var name, slug string
	var archived, archive, restore bool

	open := func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListEnvironmentsParams{Limit: limit, Cursor: cursor, Archived: &archived}

			return api.ListEnvironments(ctx, space, params)
		}, nil
	}

	list := listed(cli, "list", "List environments.", 0, environments, open)

	list.Flags().BoolVar(&archived, "archived", false, "include archived environments")

	create := shown(cli, "create <slug>", "Create an environment.", 1, environments,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.EnvironmentCreate{Slug: arguments[0], Name: first(name, arguments[0])}

			return api.CreateEnvironment(ctx, space, body)
		})

	create.Flags().StringVar(&name, "name", "", "display name (default the slug)")

	var update *cobra.Command

	update = shown(cli, "update <environment>", "Rename, archive, or restore an environment.", 1, environments,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if archive && restore {
				return nil, usage("--archive and --restore cannot be combined")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			// Archived environments can only be restored if the lookup sees them.
			found, err := lookup("environment", arguments[0], func(limit *int, cursor *string) (*http.Response, error) {
				include := true

				params := &client.ListEnvironmentsParams{Limit: limit, Cursor: cursor, Archived: &include}

				return api.ListEnvironments(ctx, space, params)
			},
				func(item client.Environment) uuid.UUID { return item.ID },
				func(item client.Environment) string { return item.Slug },
				func(item client.Environment) string { return item.Name })

			if err != nil {
				return nil, err
			}

			body := client.EnvironmentUpdate{Name: changed(update, "name", &name), Slug: changed(update, "slug", &slug)}

			if archive || restore {
				body.Archived = &archive
			}

			return api.UpdateEnvironment(ctx, space, found, body)
		})

	update.Flags().StringVar(&name, "name", "", "new display name")
	update.Flags().StringVar(&slug, "slug", "", "new slug")
	update.Flags().BoolVar(&archive, "archive", false, "archive the environment")
	update.Flags().BoolVar(&restore, "restore", false, "restore an archived environment")

	return group("environment", "Manage environments.", list, create, update)
}

func (cli *console) scopeListing(kind client.ScopeKind) *cobra.Command {
	var tree, archived, deleted bool
	var limit int

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List applications, groups, and workspaces.",
		Args:  accept(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 0 {
				return usage("--limit must not be negative")
			}

			ctx := cmd.Context()

			_, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			items, err := cli.branches(ctx, space, deleted)

			if err != nil {
				return err
			}

			var result listing[client.Scope]

			for _, item := range items {
				hidden := item.value.ArchivedAt != nil && !archived && !deleted

				if !hidden && (kind == "" || item.value.Kind == kind) {
					result.items = append(result.items, item)
				}
			}

			if limit > 0 && len(result.items) > limit {
				result.items = result.items[:limit]

				cli.note("More results exist; raise --limit to see them.")
			}

			shape := scopes

			if tree {
				shape.row = func(item client.Scope) []string {
					depth := 0

					if item.Path != "" {
						depth = strings.Count(item.Path, "/") + 1
					}

					label := strings.Repeat("  ", depth) + first(item.Slug, ".")

					return []string{label, string(item.Kind), item.Name, standing(item), item.ID.String()}
				}
			}

			return present(cli, shape, result)
		},
	}

	cmd.Flags().IntVar(&limit, "limit", 0, "most items to print (default all)")
	cmd.Flags().BoolVar(&archived, "archived", false, "include archived applications, groups, and workspaces")
	cmd.Flags().BoolVar(&deleted, "deleted", false, "include archived and deleted applications, groups, and workspaces")

	if kind == "" {
		cmd.Flags().BoolVar(&tree, "tree", false, "indent applications and groups beneath their parents")
	}

	return cmd
}

func (cli *console) scopeCreation(kind client.ScopeCreateKind) *cobra.Command {
	var name, category string

	cmd := shown(cli, "create <path>", "Create a scope at a path whose parent exists.", 1, scopes,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			chosen := first(string(kind), category)

			if chosen != string(client.ScopeCreateKindGroup) && chosen != string(client.ScopeCreateKindApplication) {
				return nil, usage("--kind must be group or application")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			route := strings.Trim(arguments[0], "/")

			parent, err := cli.scope(ctx, space, first(strings.TrimPrefix(path.Dir(route), "."), "."))

			if err != nil {
				return nil, err
			}

			slug := path.Base(route)

			return api.CreateScope(ctx, space, client.ScopeCreate{
				ParentID: parent,
				Kind:     client.ScopeCreateKind(chosen),
				Slug:     slug,
				Name:     first(name, slug),
			})
		})

	cmd.Flags().StringVar(&name, "name", "", "display name (default the slug)")

	if kind == "" {
		cmd.Flags().StringVar(&category, "kind", "", "group or application")
	}

	cmd.Example = "  runtime " + first(string(kind), "scope") + " create bukkit/practice/lobby --name Lobby"

	return cmd
}

func (cli *console) scopeReading() *cobra.Command {
	return shown(cli, "get <scope>", "Show an application, group, or workspace.", 1, scopes,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.scope(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetScope(ctx, space, found)
		})
}

func (cli *console) scopes() *cobra.Command {
	var name, slug, parent string

	var update *cobra.Command

	update = shown(cli, "update <scope>", "Rename or move an application or group.", 1, scopes,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.scope(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.ScopeUpdate{Name: changed(update, "name", &name), Slug: changed(update, "slug", &slug)}

			if parent != "" {
				target, err := cli.scope(ctx, space, parent)

				if err != nil {
					return nil, err
				}

				body.ParentID = &target
			}

			return api.UpdateScope(ctx, space, found, body)
		})

	update.Flags().StringVar(&name, "name", "", "new display name")
	update.Flags().StringVar(&slug, "slug", "", "new slug")
	update.Flags().StringVar(&parent, "parent", "", "new group or workspace to live in and take settings from")

	list, create := cli.scopeListing(""), cli.scopeCreation("")

	return group("scope", "Manage the tree of workspaces, groups, and applications.", list, cli.scopeReading(), create, update, cli.scopeMove(),
		cli.scopeGroups(), cli.movePreview(), cli.moveComparison(), cli.scopeArchival(), cli.scopeRestoration(),
		cli.scopeDeletion())
}

func (cli *console) movePreview() *cobra.Command {
	var parent string

	cmd := leaf("preview <scope>", "Show the applications that moving an application or group would affect.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, target, err := cli.relocation(ctx, arguments[0], parent)

			if err != nil {
				return err
			}

			result, err := cli.review(func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.PreviewMoveParams{ParentID: target, Limit: limit, Cursor: cursor}

				return api.PreviewMove(ctx, space, found, params)
			})

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			return cli.summarise(result, false)
		})

	cmd.Flags().StringVar(&parent, "parent", "", "new parent group or workspace")

	cmd.Example = "  runtime scope preview practice/lobby --parent events"

	return cmd
}

func (cli *console) moveComparison() *cobra.Command {
	var parent, app, env string

	cmd := leaf("diff <scope>", "Compare an application's configuration before and after moving an application or group.", 1,
		func(ctx context.Context, arguments []string) error {
			if app == "" {
				return usage("--app and --env are required.")
			}

			api, space, found, target, err := cli.relocation(ctx, arguments[0], parent)

			if err != nil {
				return err
			}

			scope, stage, err := cli.pair(ctx, space, app, env)

			if err != nil {
				return err
			}

			params := &client.DiffMoveParams{ParentID: target, ApplicationID: scope, EnvironmentID: stage}

			result, err := fetch[client.Diff](api.DiffMove(ctx, space, found, params))

			if err != nil {
				return err
			}

			return cli.difference(result)
		})

	cmd.Flags().StringVar(&parent, "parent", "", "new parent group or workspace")
	cmd.Flags().StringVar(&app, "app", "", "application path or ID")
	cmd.Flags().StringVar(&env, "env", "", "environment")

	return cmd
}

// relocation resolves the scope to move and its new parent.
func (cli *console) relocation(
	ctx context.Context,
	name, parent string,
) (api *client.Client, space, scope, target uuid.UUID, err error) {
	if parent == "" {
		return nil, space, scope, target, usage("--parent is required.")
	}

	api, space, err = cli.scoped(ctx)

	if err != nil {
		return nil, space, scope, target, err
	}

	scope, err = cli.scope(ctx, space, name)

	if err != nil {
		return nil, space, scope, target, err
	}

	target, err = cli.scope(ctx, space, parent)

	return api, space, scope, target, err
}

func (cli *console) applications() *cobra.Command {
	list := cli.scopeListing(client.ScopeKindApplication)

	list.Short = "List applications."

	create := cli.scopeCreation(client.ScopeCreateKindApplication)

	create.Short = "Create an application at a path whose parent exists."

	return group("application", "List and create applications.", list, cli.scopeReading(), create)
}
