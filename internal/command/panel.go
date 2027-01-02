package command

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var panelConnections = view[client.PanelConnection]{
	titles: []string{"NAME", "ID", "PRODUCT", "ADDRESS", "CLIENT KEY", "VERIFIED", "UPDATED"},
	row: func(item client.PanelConnection) []string {
		return []string{
			item.Name, item.ID.String(), string(item.Product), item.Address, strconv.FormatBool(item.HasClientKey),
			moment(optionalTime(item.VerifiedAt)), moment(item.UpdatedAt),
		}
	},
	name: func(item client.PanelConnection) string { return item.ID.String() },
}

var panelImports = view[client.PanelImport]{
	titles: []string{"ID", "STATE", "DRY RUN", "CONNECTION ID", "SCOPE ID", "ENVIRONMENT ID", "PROVIDER", "TOTAL", "PLANNED", "APPLIED", "SKIPPED", "UNSUPPORTED", "FAILED", "CREATED"},
	row: func(item client.PanelImport) []string {
		return []string{
			item.ID.String(), string(item.State), strconv.FormatBool(item.DryRun), item.ConnectionID.String(),
			item.ScopeID.String(), item.EnvironmentID.String(), item.Provider, number(item.Total),
			number(item.Planned), number(item.Applied), number(item.Skipped), number(item.Unsupported),
			number(item.Failed), moment(item.CreatedAt),
		}
	},
	name: func(item client.PanelImport) string { return item.ID.String() },
}

var panelImportItems = view[client.PanelImportItem]{
	titles: []string{"KIND", "SOURCE", "ACTION", "STATUS", "TARGET", "TARGET ID", "MESSAGE"},
	row: func(item client.PanelImportItem) []string {
		target := item.TargetKind
		if item.TargetID != nil {
			target += " " + item.TargetID.String()
		}

		return []string{
			string(item.Kind), item.SourceID, string(item.Action), string(item.Status), target,
			optional(item.TargetID), item.Message,
		}
	},
	name: func(item client.PanelImportItem) string { return item.SourceID },
}

func (cli *console) panels() *cobra.Command {
	return group("panel", "Connect to Pterodactyl or Pelican panels and import their definitions.",
		cli.panelConnections(), cli.panelImports())
}

// panelConnection resolves a panel connection by ID or name.
func (cli *console) panelConnection(
	ctx context.Context,
	reference string,
) (*client.Client, uuid.UUID, uuid.UUID, error) {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	listing, err := fetch[client.PanelConnectionPage](api.ListPanelConnections(ctx, space))

	if err != nil {
		return nil, uuid.Nil, uuid.Nil, err
	}

	for _, item := range listing.value.Items {
		if item.ID.String() == reference || item.Name == reference {
			return api, space, item.ID, nil
		}
	}

	return nil, uuid.Nil, uuid.Nil, usage("No panel connection matches that ID or name. Use panel connections list.")
}

func (cli *console) panelConnections() *cobra.Command {
	var product, address, appPath, clientPath string
	var clearClient bool
	var newName string

	list := listed(cli, "list", "List panel connections without their keys.", 0, panelConnections,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListPanelConnections(ctx, space)
			}, nil
		})

	get := shown(cli, "get <connection>", "Show a panel connection without its keys.", 1, panelConnections,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.panelConnection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetPanelConnection(ctx, space, id)
		})

	add := shown(cli, "create <name>", "Store a panel connection. Keys are read from files or standard input.", 1, panelConnections,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if product != "pterodactyl" && product != "pelican" {
				return nil, usage("--product must be pterodactyl or pelican.")
			}

			if address == "" {
				return nil, usage("--address is required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			applicationKey, err := cli.payload(ctx, appPath)

			if err != nil {
				return nil, err
			}

			body := client.PanelConnectionCreate{
				Name: arguments[0], Product: client.PanelProduct(product), Address: address,
				ApplicationKey: &applicationKey,
			}

			if clientPath != "" {
				clientKey, err := cli.payload(ctx, clientPath)

				if err != nil {
					return nil, err
				}

				body.ClientKey = &clientKey
			}

			return api.CreatePanelConnection(ctx, space, body)
		})

	add.Flags().StringVar(&product, "product", "pterodactyl", "panel product: pterodactyl or pelican")
	add.Flags().StringVar(&address, "address", "", "panel base URL")
	add.Flags().StringVar(&appPath, "application-key-file", "-", "file holding the application API key, or - for standard input")
	add.Flags().StringVar(&clientPath, "client-key-file", "", "file holding the optional client API key")

	update := new(cobra.Command)

	*update = *shown(cli, "update <connection>", "Change a connection or replace its keys.", 1, panelConnections,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.panelConnection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.PanelConnectionUpdate{
				Name:    changed(update, "name", &newName),
				Address: changed(update, "address", &address),
			}

			if update.Flags().Changed("application-key-file") {
				value, err := cli.payload(ctx, appPath)

				if err != nil {
					return nil, err
				}

				body.ApplicationKey = &value
			}

			if clearClient {
				empty := ""
				body.ClientKey = &empty
			} else if update.Flags().Changed("client-key-file") {
				value, err := cli.payload(ctx, clientPath)

				if err != nil {
					return nil, err
				}

				body.ClientKey = &value
			}

			return api.UpdatePanelConnection(ctx, space, id, body)
		})

	update.Flags().StringVar(&newName, "name", "", "new name")
	update.Flags().StringVar(&address, "address", "", "new panel base URL")
	update.Flags().StringVar(&appPath, "application-key-file", "", "file holding a replacement application API key")
	update.Flags().StringVar(&clientPath, "client-key-file", "", "file holding a replacement client API key")
	update.Flags().BoolVar(&clearClient, "clear-client-key", false, "remove the stored client key")

	remove := removal("delete <connection>", "Remove a connection and its import plans. Imported resources stay.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.panelConnection(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeletePanelConnection(ctx, space, id)
		})

	return group("connections", "Store Pterodactyl or Pelican panel credentials.", list, get, add, update, remove)
}

func (cli *console) panelImports() *cobra.Command {
	var kind, status string

	list := listed(cli, "list", "List panel import plans and executions, newest first.", 0, panelImports,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListPanelImports(ctx, space, &client.ListPanelImportsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	get := shown(cli, "get <import>", "Show a panel import and its counts.", 1, panelImports,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetPanelImport(ctx, space, id)
		})

	items := listed(cli, "items <import>", "List what the import found and what became of it.", 1, panelImportItems,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			var chosenKind *client.PanelImportItemKind
			var chosenStatus *client.PanelImportItemStatus

			if kind != "" {
				value := client.PanelImportItemKind(kind)
				chosenKind = &value
			}

			if status != "" {
				value := client.PanelImportItemStatus(status)
				chosenStatus = &value
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListPanelImportItems(ctx, space, id, &client.ListPanelImportItemsParams{
					Kind: chosenKind, Status: chosenStatus, Limit: limit, Cursor: cursor,
				})
			}, nil
		})

	items.Flags().StringVar(&kind, "kind", "", "only items of this kind")
	items.Flags().StringVar(&status, "status", "", "only items in this status")

	execute := shown(cli, "execute <import>", "Execute a completed dry-run plan.", 1, panelImports,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			return api.ExecutePanelImport(ctx, space, id)
		})

	retry := shown(cli, "retry <import>", "Resume a failed or interrupted import.", 1, panelImports,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RetryPanelImport(ctx, space, id)
		})

	start := func(use, short string, dryRun bool) *cobra.Command {
		var scope, env, provider string

		cmd := new(cobra.Command)

		*cmd = *shown(cli, use, short, 1, panelImports,
			func(ctx context.Context, arguments []string) (*http.Response, error) {
				if scope == "" || env == "" {
					return nil, usage("--scope and --env are required.")
				}

				api, space, connection, err := cli.panelConnection(ctx, arguments[0])

				if err != nil {
					return nil, err
				}

				scopeID, err := cli.scope(ctx, space, scope)

				if err != nil {
					return nil, err
				}

				environment, err := cli.environment(ctx, space, env)

				if err != nil {
					return nil, err
				}

				body := client.PanelImportCreate{
					ConnectionID: connection, ScopeID: scopeID, EnvironmentID: environment, DryRun: &dryRun,
				}

				if provider != "" {
					value := client.PanelImportCreateProvider(provider)
					body.Provider = &value
				}

				return api.CreatePanelImport(ctx, space, body)
			})

		cmd.Flags().StringVar(&scope, "scope", "", "destination group or workspace root that receives applications")
		cmd.Flags().StringVar(&env, "env", "", "environment of the created deployment targets and instances")
		cmd.Flags().StringVar(&provider, "provider", "", "what deployment targets and instances run with: docker, pterodactyl, or pelican")

		return cmd
	}

	plan := start("plan <connection>", "Create a dry-run plan. Nothing in Runtime or the panel is changed.", true)
	apply := start("apply <connection>", "Import definitions immediately after the same survey.", false)

	return group("imports", "Plan, execute, and follow panel definition imports.",
		list, get, items, plan, apply, execute, retry)
}
