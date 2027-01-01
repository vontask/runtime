package command

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var pluginActivationView = view[client.ExtensionActivation]{
	titles: []string{"ID", "PACKAGE", "VERSION", "STATE", "SCOPE", "REVISION", "PENDING", "UPDATED"},
	row: func(item client.ExtensionActivation) []string {
		return []string{
			item.ID.String(), item.PackageID, item.Version, string(item.State), item.ScopeID.String(),
			number(item.Revision), number(item.PendingApprovals), moment(item.UpdatedAt),
		}
	},
	name: func(item client.ExtensionActivation) string { return item.ID.String() },
}

var pluginAvailableView = view[client.ExtensionAvailablePlugin]{
	titles: []string{"PACKAGE", "VERSION", "NAME", "COMPATIBLE", "DESCRIPTION"},
	row: func(item client.ExtensionAvailablePlugin) []string {
		return []string{item.PackageID, item.Version, item.Name, fmt.Sprint(item.Compatible), item.Description}
	},
	name: func(item client.ExtensionAvailablePlugin) string { return item.PackageID },
}

var pluginApprovalView = view[client.ExtensionApproval]{
	titles: []string{"ID", "KIND", "VALUE", "STATE", "VERSION", "REQUESTED"},
	row: func(item client.ExtensionApproval) []string {
		return []string{
			item.ID.String(), string(item.Kind), item.Value, string(item.State), item.RequestedVersion,
			moment(item.RequestedAt),
		}
	},
	name: func(item client.ExtensionApproval) string { return item.ID.String() },
}

var pluginLogView = view[client.ExtensionLog]{
	titles: []string{"ID", "LEVEL", "AT", "MESSAGE"},
	row: func(item client.ExtensionLog) []string {
		return []string{number(item.ID), string(item.Level), moment(item.At), item.Message}
	},
	name: func(item client.ExtensionLog) string { return number(item.ID) },
}

func (cli *console) plugins() *cobra.Command {
	command := group("plugin",
		"Activate and manage installed plugins in a workspace.",
		cli.pluginList(), cli.pluginAvailable(), cli.pluginActivate(), cli.pluginShow(), cli.pluginUpdate(),
		cli.pluginRollback(), cli.pluginApprove(), cli.pluginReject(), cli.pluginSettings(), cli.pluginRetry(),
		cli.pluginDeactivate(), cli.pluginRemove(), cli.pluginLogs(),
	)

	command.Aliases = []string{"plugins"}

	return command
}

func (cli *console) pluginList() *cobra.Command {
	var scope, instance string

	command := listed(cli, "list", "List plugin activations in the workspace.", 0, pluginActivationView,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListExtensionActivationsParams{}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return nil, err
				}

				params.ScopeID = &found
			}

			if instance != "" {
				found, err := identifier(instance)

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params
				page.Limit, page.Cursor = limit, cursor

				return api.ListExtensionActivations(ctx, space, &page)
			}, nil
		})

	command.Flags().StringVar(&scope, "scope", "", "only activations that apply at this scope and everything beneath it")
	command.Flags().StringVar(&instance, "instance", "", "only activations that apply at this instance")

	return command
}

func (cli *console) pluginAvailable() *cobra.Command {
	return leaf("available", "List installed plugins that the workspace can activate.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := fetch[client.ExtensionAvailablePluginList](api.ListAvailablePlugins(ctx, space))

			if err != nil {
				return err
			}

			result := listing[client.ExtensionAvailablePlugin]{}

			for _, item := range found.value.Items {
				raw, err := encode(item)

				if err != nil {
					return err
				}

				result.items = append(result.items, record[client.ExtensionAvailablePlugin]{value: item, raw: raw})
			}

			return present(cli, pluginAvailableView, result)
		})
}

func (cli *console) pluginActivate() *cobra.Command {
	var version, scope string

	command := shown(cli, "activate <package-id>", "Activate an installed plugin in the workspace.", 1,
		pluginActivationView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.ExtensionActivationCreate{PackageID: arguments[0]}

			if version != "" {
				body.Version = &version
			}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return nil, err
				}

				body.ScopeID = &found
			}

			return api.CreateExtensionActivation(ctx, space, body)
		})

	command.Flags().StringVar(&version, "version", "", "installed version to activate; default the highest compatible one")
	command.Flags().StringVar(&scope, "scope", "", "scope where the plugin applies; default the workspace root")

	return command
}

func (cli *console) pluginShow() *cobra.Command {
	return shown(cli, "show <activation-id>", "Show one plugin activation.", 1, pluginActivationView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetExtensionActivation(ctx, space, found)
		})
}

func (cli *console) activationRevision(
	ctx context.Context, api *client.Client, space uuid.UUID, id uuid.UUID, revision int64,
) (int64, error) {
	if revision >= 0 {
		return revision, nil
	}

	activation, err := fetch[client.ExtensionActivation](api.GetExtensionActivation(ctx, space, id))

	if err != nil {
		return 0, err
	}

	return activation.value.Revision, nil
}

func (cli *console) pluginUpdate() *cobra.Command {
	var version string
	var revision int64

	command := &cobra.Command{
		Use:   "update <activation-id> [version]",
		Short: "Switch an activation to another installed version of its plugin.",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			if version == "" && len(arguments) == 2 {
				version = arguments[1]
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			current, err := cli.activationRevision(ctx, api, space, found, revision)

			if err != nil {
				return err
			}

			body := client.ExtensionActivationVersionUpdate{Revision: current}

			if version != "" {
				body.Version = &version
			}

			activation, err := fetch[client.ExtensionActivation](
				api.UpdateExtensionActivationVersion(ctx, space, found, body),
			)

			if err != nil {
				return err
			}

			return show(cli, pluginActivationView, activation)
		},
	}

	command.Flags().StringVar(&version, "version", "", "installed version to switch to; default the highest compatible one")
	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginRollback() *cobra.Command {
	var version string
	var revision int64

	command := &cobra.Command{
		Use:   "rollback <activation-id> [version]",
		Short: "Return an activation to a previously approved version.",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			if version == "" && len(arguments) == 2 {
				version = arguments[1]
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			current, err := cli.activationRevision(ctx, api, space, found, revision)

			if err != nil {
				return err
			}

			body := client.ExtensionActivationRollback{Revision: current}

			if version != "" {
				body.Version = &version
			}

			activation, err := fetch[client.ExtensionActivation](
				api.RollbackExtensionActivation(ctx, space, found, body),
			)

			if err != nil {
				return err
			}

			return show(cli, pluginActivationView, activation)
		},
	}

	command.Flags().StringVar(&version, "version", "", "previously approved version; default the previous version")
	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginDecide(decision, use, short string) *cobra.Command {
	var reason string
	var revision int64

	command := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			activationID, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			approvalID, err := identifier(arguments[1])

			if err != nil {
				return err
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			current, err := cli.activationRevision(ctx, api, space, activationID, revision)

			if err != nil {
				return err
			}

			body := client.ExtensionApprovalDecision{
				Revision: current, Decision: client.ExtensionApprovalDecisionValue(decision),
			}

			if reason != "" {
				body.Reason = &reason
			}

			return discard(api.DecideExtensionApproval(ctx, space, activationID, approvalID, body))
		},
	}

	command.Flags().StringVar(&reason, "reason", "", "why the request was decided this way")
	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginApprove() *cobra.Command {
	return cli.pluginDecide("approve", "approve <activation-id> <approval-id>", "Approve one request of an activation.")
}

func (cli *console) pluginReject() *cobra.Command {
	return cli.pluginDecide("reject", "reject <activation-id> <approval-id>", "Reject one request of an activation.")
}

func (cli *console) pluginSettings() *cobra.Command {
	var file string
	var revision int64

	command := &cobra.Command{
		Use:   "settings <activation-id>",
		Short: "Read or change an activation's settings without revealing secret values.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			var settings record[client.ExtensionActivationSettings]

			if file == "" {
				settings, err = fetch[client.ExtensionActivationSettings](
					api.GetExtensionActivationSettings(ctx, space, found),
				)
			} else {
				content, readErr := cli.source(file)

				if readErr != nil {
					return readErr
				}

				document, parseErr := document(content)

				if parseErr != nil {
					return parseErr
				}

				values := map[string]any{}

				if err := json.Unmarshal(document, &values); err != nil {
					return usage("The settings file must hold a JSON or YAML object of setting values.")
				}

				current, err := cli.activationRevision(ctx, api, space, found, revision)

				if err != nil {
					return err
				}

				settings, err = fetch[client.ExtensionActivationSettings](
					api.PutExtensionActivationSettings(ctx, space, found, client.ExtensionActivationSettingsPut{
						Revision: current, Values: values,
					}),
				)
			}

			if err != nil {
				return err
			}

			keys := make([]string, 0, len(settings.value.Values))
			rows := make([][]string, 0, len(settings.value.Values)+len(settings.value.SecretSet))

			for key := range settings.value.Values {
				keys = append(keys, key)
			}

			sort.Strings(keys)

			for _, key := range keys {
				rows = append(rows, []string{"value", key, fmt.Sprint(settings.value.Values[key])})
			}

			keys = keys[:0]

			for key := range settings.value.SecretSet {
				keys = append(keys, key)
			}

			sort.Strings(keys)

			for _, key := range keys {
				rows = append(rows, []string{"secret", key, strconv.FormatBool(settings.value.SecretSet[key])})
			}

			return presentExtension(cli, settings.value, []string{"KIND", "SETTING", "VALUE"}, rows,
				settings.value.ActivationID.String())
		},
	}

	command.Flags().StringVarP(&file, "file", "f", "", "JSON or YAML object of setting values to change, - for standard input")
	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginRetry() *cobra.Command {
	var revision int64

	command := &cobra.Command{
		Use:   "retry <activation-id>",
		Short: "Close a degraded activation's circuit and let it run again.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			current, err := cli.activationRevision(ctx, api, space, found, revision)

			if err != nil {
				return err
			}

			activation, err := fetch[client.ExtensionActivation](
				api.RetryExtensionActivation(ctx, space, found, client.ExtensionActivationRetry{Revision: current}),
			)

			if err != nil {
				return err
			}

			return show(cli, pluginActivationView, activation)
		},
	}

	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginDeactivate() *cobra.Command {
	var revision int64

	command := &cobra.Command{
		Use:   "deactivate <activation-id>",
		Short: "Deactivate a plugin activation and cancel a pending update.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			current, err := cli.activationRevision(ctx, api, space, found, revision)

			if err != nil {
				return err
			}

			state := client.ExtensionActivationTargetState("disabled")
			activation, err := fetch[client.ExtensionActivation](
				api.UpdateExtensionActivation(ctx, space, found, client.ExtensionActivationUpdate{
					Revision: current, State: &state,
				}),
			)

			if err != nil {
				return err
			}

			return show(cli, pluginActivationView, activation)
		},
	}

	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginRemove() *cobra.Command {
	var revision int64
	var deleteStorage bool

	command := &cobra.Command{
		Use:   "remove <activation-id>",
		Short: "Remove an activation, keeping or discarding its plugin storage.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			ctx := cmd.Context()
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			current, err := cli.activationRevision(ctx, api, space, found, revision)

			if err != nil {
				return err
			}

			return discard(api.RemoveExtensionActivation(ctx, space, found, &client.RemoveExtensionActivationParams{
				DeleteStorage: &deleteStorage, Revision: int(current),
			}))
		},
	}

	command.Flags().BoolVar(&deleteStorage, "delete-storage", false, "also delete plugin storage at the activation scope")
	command.Flags().Int64Var(&revision, "revision", -1, "the activation revision read earlier (default the current one)")

	return command
}

func (cli *console) pluginLogs() *cobra.Command {
	return listed(cli, "logs <activation-id>", "Read an activation's recent log lines, newest first.", 1, pluginLogView,
		func(ctx context.Context, arguments []string) (pager, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListExtensionLogs(ctx, space, found, &client.ListExtensionLogsParams{
					Limit: (*client.Limit)(limit), Cursor: (*client.Cursor)(cursor),
				})
			}, nil
		})
}
