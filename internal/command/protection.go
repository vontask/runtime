package command

import (
	"context"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var protectedPaths = view[client.ProtectedPath]{
	titles: []string{"ID", "TARGET", "VOLUME", "PATH", "NOTE", "AUTHOR", "CREATED"},
	row: func(item client.ProtectedPath) []string {
		target := ""

		if item.ScopeID != nil {
			target = "scope " + item.ScopeID.String()
		}

		if item.InstanceID != nil {
			target = "instance " + item.InstanceID.String()
		}

		return []string{
			item.ID.String(), target, item.Volume, protectedText(item.Path), optional(item.Note), item.Author.Name,
			moment(item.CreatedAt),
		}
	},
	name: func(item client.ProtectedPath) string { return item.ID.String() },
}

var effectiveProtectedPaths = view[client.EffectiveProtectedPath]{
	titles: []string{"VOLUME", "PATH", "SOURCE"},
	row: func(item client.EffectiveProtectedPath) []string {
		return []string{item.Volume, protectedText(item.Path), item.Source}
	},
	name: func(item client.EffectiveProtectedPath) string { return item.Volume + ":" + item.Path },
}

func (cli *console) protections() *cobra.Command {
	var scope, instance, volume, note, createPath string
	var listScope, listInstance string

	list := listed(cli, "list", "List administrator-protected paths.", 0, protectedPaths,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListProtectedPathsParams{}

			if listScope != "" {
				found, err := cli.scope(ctx, space, listScope)

				if err != nil {
					return nil, err
				}

				params.ScopeID = &found
			}

			if listInstance != "" {
				found, err := cli.instance(ctx, space, listInstance, "", "")

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListProtectedPaths(ctx, space, &params)
			}, nil
		})

	list.Flags().StringVar(&listScope, "scope", "", "only rules at this scope")
	list.Flags().StringVar(&listInstance, "instance", "", "only rules at this instance")

	var createCommand *cobra.Command

	createCommand = leaf("create", "Protect a path from delegated file access.", 0,
		func(ctx context.Context, _ []string) error {
			if (scope == "") == (instance == "") {
				return usage("Choose a scope with --scope or one instance with --instance.")
			}

			if !createCommand.Flags().Changed("path") {
				return usage("--path is required; use an empty value to protect the whole place.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.ProtectedPathCreate{Path: createPath}

			if volume != "" {
				value := volume
				body.Volume = &value
			}

			if note != "" {
				value := note
				body.Note = &value
			}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return err
				}

				body.ScopeID = &found
			} else {
				found, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return err
				}

				body.InstanceID = &found
			}

			created, err := fetch[client.ProtectedPath](api.CreateProtectedPath(ctx, space, body))

			if err != nil {
				return err
			}

			return show(cli, protectedPaths, created)
		})

	createCommand.Flags().StringVar(&scope, "scope", "", "scope to protect: workspace root \".\", a group, or an application")
	createCommand.Flags().StringVar(&instance, "instance", "", "one instance to protect, by name or ID")
	createCommand.Flags().StringVar(&volume, "volume", "", "volume to protect: empty for live files, * for every place, or a name")
	createCommand.Flags().StringVar(&createPath, "path", "", "relative path pattern; * and ? match within one segment")
	createCommand.Flags().StringVar(&note, "note", "", "why the path is protected")

	remove := removal("delete <protected-path-id>", "Remove an administrator-protected path.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteProtectedPath(ctx, space, found)
		})

	effective := listed(cli, "effective <instance>", "List every protection that applies to an instance.", 1,
		effectiveProtectedPaths, func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.instance(ctx, space, arguments[0], "", "")

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListInstanceProtectedPaths(ctx, space, found)
			}, nil
		})

	group := group("protection", "Manage paths protected from delegated file access and inspect effective protections.",
		list, createCommand, remove, effective)
	group.Long = "Manage paths that templates and administrators protect from delegated file access.\n\n" +
		"Administrator rules need policy.manage at their target and can need approval through an administration policy.\n" +
		"Template rules come from the pinned template version and apply with the administrator rules."

	return group
}

func protectedText(value string) string {
	if value == "" {
		return "."
	}

	return value
}
