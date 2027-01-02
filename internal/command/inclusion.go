package command

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// filling completes a change to the contents of a group.
type filling func(space uuid.UUID, body *client.GroupUpdate) error

// revise changes a group from the version it has now, or only shows what the change would do.
func (cli *console) revise(ctx context.Context, reference string, preview bool, fill filling) error {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return err
	}

	found, err := cli.scope(ctx, space, reference)

	if err != nil {
		return err
	}

	current, err := fetch[client.GroupContents](api.GetGroupContents(ctx, space, found))

	if err != nil {
		return err
	}

	body := client.GroupUpdate{Version: current.value.Version}

	if err := fill(space, &body); err != nil {
		return err
	}

	if preview {
		return cli.forecast(api.PreviewGroupContents(ctx, space, found, body))
	}

	item, err := fetch[client.GroupContents](api.UpdateGroupContents(ctx, space, found, body))

	if err != nil {
		return err
	}

	return show(cli, contents, item)
}

func (cli *console) forecast(response *http.Response, err error) error {
	item, err := fetch[client.GroupPreview](response, err)

	if err != nil {
		return err
	}

	return show(cli, effects, item)
}

func (cli *console) inclusion() *cobra.Command {
	var preview bool
	var envs, scopes, instances []string
	var approved choice

	cmd := leaf("include <group>", "Include groups, applications, or instances. Their settings stay as they are.", 1,
		func(ctx context.Context, arguments []string) error {
			if len(scopes) == 0 && len(instances) == 0 {
				return usage("Name what to include with --scope or --instance.")
			}

			if len(envs) != 0 && len(scopes) == 0 {
				return usage("--env limits an application, so it needs --scope.")
			}

			return cli.revise(ctx, arguments[0], preview, func(space uuid.UUID, body *client.GroupUpdate) error {
				places, err := cli.places(ctx, space, scopes)

				if err != nil {
					return err
				}

				stages, err := cli.stages(ctx, space, envs)

				if err != nil {
					return err
				}

				if places != nil {
					added := make([]client.ScopeInclusion, len(*places))

					for index, place := range *places {
						added[index] = client.ScopeInclusion{ScopeID: place, EnvironmentIds: stages}
					}

					body.IncludeScopes = &added
				}

				if body.IncludeInstanceIds, err = cli.selected(ctx, space, instances); err != nil {
					return err
				}

				body.Approved, err = cli.chosen(ctx, space, approved)

				return err
			})
		})

	cmd.Flags().StringSliceVar(&scopes, "scope", nil, "group or application to include, repeatable")
	cmd.Flags().StringSliceVar(&envs, "env", nil, "include applications only in this environment, repeatable")
	cmd.Flags().StringSliceVar(&instances, "instance", nil, "instance to include, repeatable")

	bindChoice(cmd, &approved)
	bindPreview(cmd, &preview)

	cmd.Example = "  runtime group include asia --scope practice/lobby --env production --preview"

	return cmd
}

func (cli *console) exclusion() *cobra.Command {
	var preview bool
	var scopes, instances []string

	cmd := leaf("remove <group>", "Remove members that the group also contains. To take out what lives in the group, use scope move.", 1,
		func(ctx context.Context, arguments []string) error {
			if len(scopes) == 0 && len(instances) == 0 {
				return usage("Name what to remove with --scope or --instance.")
			}

			return cli.revise(ctx, arguments[0], preview, func(space uuid.UUID, body *client.GroupUpdate) error {
				var err error

				if body.RemoveScopeIds, err = cli.places(ctx, space, scopes); err != nil {
					return err
				}

				body.RemoveInstanceIds, err = cli.selected(ctx, space, instances)

				return err
			})
		})

	cmd.Flags().StringSliceVar(&scopes, "scope", nil, "group or application the group also contains, repeatable")
	cmd.Flags().StringSliceVar(&instances, "instance", nil, "instance the group also contains, repeatable")

	bindPreview(cmd, &preview)

	return cmd
}

func (cli *console) ruling() *cobra.Command {
	var preview, unset bool
	var apps, envs, providers []string
	var labels map[string]string
	var approved choice

	cmd := leaf("rule <group>", "Replace the rule that includes matching instances, or remove it.", 1,
		func(ctx context.Context, arguments []string) error {
			if unset == (len(apps)+len(envs)+len(providers)+len(labels) != 0) {
				return usage("Give the whole rule with --app, --env, --provider, or --label, or use --clear.")
			}

			return cli.revise(ctx, arguments[0], preview, func(space uuid.UUID, body *client.GroupUpdate) error {
				if unset {
					body.ClearRule = &unset

					return nil
				}

				var rule client.GroupRule
				var err error

				if rule.ApplicationIds, err = cli.places(ctx, space, apps); err != nil {
					return err
				}

				if rule.EnvironmentIds, err = cli.stages(ctx, space, envs); err != nil {
					return err
				}

				if len(providers) != 0 {
					rule.Providers = &providers
				}

				if len(labels) != 0 {
					rule.Labels = new(client.Labels(labels))
				}

				body.Rule = &rule

				body.Approved, err = cli.chosen(ctx, space, approved)

				return err
			})
		})

	cmd.Flags().StringSliceVar(&apps, "app", nil, "one of these applications, repeatable")
	cmd.Flags().StringSliceVar(&envs, "env", nil, "one of these environments, repeatable")
	cmd.Flags().StringSliceVar(&providers, "provider", nil, "instances that run with one of these, repeatable")
	cmd.Flags().StringToStringVar(&labels, "label", nil, "labels that an instance must all have")
	cmd.Flags().BoolVar(&unset, "clear", false, "remove the rule")

	bindChoice(cmd, &approved)
	bindPreview(cmd, &preview)

	cmd.Example = "  runtime group rule asia --label region=asia --preview"

	return cmd
}

func bindChoice(cmd *cobra.Command, approved *choice) {
	cmd.Flags().StringSliceVar(&approved.apps, "approve-app", nil,
		"cover this new application in access that would let it wait, repeatable")
	cmd.Flags().StringSliceVar(&approved.instances, "approve-instance", nil,
		"cover this new instance in access that would let it wait, repeatable")
}

func bindPreview(cmd *cobra.Command, preview *bool) {
	cmd.Flags().BoolVar(preview, "preview", false, "show the instances and access affected, and change nothing")
}

func (cli *console) scopeGroups() *cobra.Command {
	return listed(cli, "groups <scope>", "List the groups that a group or application is also in, besides where it lives.", 1,
		including, func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListIncludingGroupsParams{Limit: limit, Cursor: cursor}

				return api.ListIncludingGroups(ctx, space, found, params)
			}, nil
		})
}

func (cli *console) scopeMove() *cobra.Command {
	var preview bool

	cmd := leaf("move <scope> <home>", "Move a group or application to live elsewhere and use the settings there.", 2,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return err
			}

			home, err := cli.scope(ctx, space, arguments[1])

			if err != nil {
				return err
			}

			if preview {
				return cli.forecast(api.PreviewMoveAccess(ctx, space, found, &client.PreviewMoveAccessParams{ParentID: home}))
			}

			item, err := fetch[client.Scope](api.UpdateScope(ctx, space, found, client.ScopeUpdate{ParentID: &home}))

			if err != nil {
				return err
			}

			return show(cli, scopes, item)
		})

	bindPreview(cmd, &preview)

	cmd.Example = "  runtime scope move practice/lobby minigames --preview"

	return cmd
}
