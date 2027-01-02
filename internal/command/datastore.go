package command

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var datastores = view[client.Datastore]{
	titles: []string{"NAME", "ID", "ENGINE", "HOST", "DRIVER", "SCOPE ID"},
	row: func(item client.Datastore) []string {
		return []string{
			item.Name, item.ID.String(), item.Engine, optional(item.Endpoint.Host), item.Driver, item.ScopeID.String(),
		}
	},
	name: func(item client.Datastore) string { return item.Name },
}

var datastoreOutputs = view[client.DatastoreOutput]{
	titles: []string{"NAME", "SECRET", "VERSION", "VALUE", "DESCRIPTION"},
	row: func(item client.DatastoreOutput) []string {
		return []string{
			item.Name, boolText(item.Secret), number(item.LatestVersion), optional(item.Value), item.Description,
		}
	},
	name: func(item client.DatastoreOutput) string { return item.Name },
}

var datastoreBindings = view[client.DatastoreBinding]{
	titles: []string{"ID", "SCOPE ID", "ENVIRONMENT ID", "ITEMS", "UPDATED"},
	row: func(item client.DatastoreBinding) []string {
		items := make([]string, len(item.Items))

		for index, entry := range item.Items {
			items[index] = entry.Output + ":" + string(entry.Kind) + ":" + entry.Path + "@" + number(entry.PinnedVersion)
		}

		return []string{
			item.ID.String(), item.ScopeID.String(), optional(item.EnvironmentID), strings.Join(items, ","),
			moment(item.UpdatedAt),
		}
	},
	name: func(item client.DatastoreBinding) string { return item.ID.String() },
}

var datastoreOperations = view[client.DatastoreOperation]{
	titles: []string{"ID", "ACTION", "STATE", "DATABASE", "ACCOUNT", "DRIVER", "CREATED"},
	row: func(item client.DatastoreOperation) []string {
		return []string{
			item.ID.String(), string(item.Action), string(item.State), item.Database, item.Account, item.Driver,
			moment(item.CreatedAt),
		}
	},
	name: func(item client.DatastoreOperation) string { return item.ID.String() },
}

func boolText(value bool) string {
	if value {
		return "yes"
	}

	return "no"
}

// datastore resolves a datastore by ID or by its unique name in the workspace.
func (cli *console) datastore(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	return lookup("datastore", reference, func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListDatastores(ctx, space, &client.ListDatastoresParams{Limit: limit, Cursor: cursor})
	},
		func(item client.Datastore) uuid.UUID { return item.ID },
		func(item client.Datastore) string { return item.Name })
}

func parseBindingItems(values []string) ([]client.DatastoreBindingItemPut, error) {
	if len(values) == 0 {
		return nil, usage("Give at least one --item output:kind:path.")
	}

	items := make([]client.DatastoreBindingItemPut, 0, len(values))

	for _, value := range values {
		parts := strings.SplitN(value, ":", 3)

		if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
			return nil, usage("Each --item has the form output:variable:name or output:file:path.")
		}

		kind := client.DatastoreBindingItemPutKind(parts[1])

		if kind != client.DatastoreBindingItemPutKindVariable && kind != client.DatastoreBindingItemPutKindFile {
			return nil, usage("An --item kind is variable or file.")
		}

		items = append(items, client.DatastoreBindingItemPut{Output: parts[0], Kind: kind, Path: parts[2]})
	}

	return items, nil
}

func (cli *console) datastoresCommand() *cobra.Command {
	var scopeRef, engine, host, database, driver, description string
	var port int
	var available []string

	namedDatastore := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.datastore(ctx, space, reference)

		return api, space, found, err
	}

	list := listed(cli, "list", "List the databases the caller may use.", 0, datastores,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListDatastores(ctx, space, &client.ListDatastoresParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	get := shown(cli, "get <datastore>", "Show a database's registry entry.", 1, datastores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetDatastore(ctx, space, found)
		})

	create := shown(cli, "create <name>", "Register a database without provisioning it.", 1, datastores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if engine == "" {
				return nil, usage("--engine is required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			scope, err := cli.scope(ctx, space, first(scopeRef, "."))

			if err != nil {
				return nil, err
			}

			endpoint := client.DatastoreEndpoint{}

			if host != "" {
				endpoint.Host = &host
			}

			if port != 0 {
				endpoint.Port = &port
			}

			if database != "" {
				endpoint.Database = &database
			}

			body := client.DatastoreCreate{
				ScopeID: scope, Name: arguments[0], Engine: engine, Endpoint: endpoint,
			}

			if description != "" {
				body.Description = &description
			}

			if driver != "" {
				body.Driver = &driver
			}

			if len(available) > 0 {
				scopes := make([]uuid.UUID, 0, len(available))

				for _, reference := range available {
					chosen, err := cli.scope(ctx, space, reference)

					if err != nil {
						return nil, err
					}

					scopes = append(scopes, chosen)
				}

				body.ScopeIds = &scopes
			}

			return api.CreateDatastore(ctx, space, body)
		})

	create.Flags().StringVar(&scopeRef, "scope", ".", "application, group, or workspace that owns the registry entry")
	create.Flags().StringVar(&engine, "engine", "", "engine name, such as postgres or mongodb")
	create.Flags().StringVar(&host, "host", "", "endpoint host")
	create.Flags().IntVar(&port, "port", 0, "endpoint port")
	create.Flags().StringVar(&database, "database", "", "endpoint database name")
	create.Flags().StringVar(&driver, "driver", "", "driver name (default external)")
	create.Flags().StringVar(&description, "description", "", "what the database holds")
	create.Flags().StringArrayVar(&available, "available-scope", nil, "application, group, or workspace whose applications may bind it (repeatable)")
	create.Example = "  runtime datastore create main-db --engine postgres --host db.internal --port 5432 --driver fake"

	var updateName, updateDescription, updateDriver, updateHost, updateDatabase string
	var updatePort int
	var updateAvailable []string

	update := shown(cli, "update <datastore>", "Change a database's registry entry.", 1, datastores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.DatastoreUpdate{}

			if updateName != "" {
				body.Name = &updateName
			}

			if updateDescription != "" {
				body.Description = &updateDescription
			}

			if updateDriver != "" {
				body.Driver = &updateDriver
			}

			if updateHost != "" || updatePort != 0 || updateDatabase != "" {
				endpoint := client.DatastoreEndpoint{}

				if updateHost != "" {
					endpoint.Host = &updateHost
				}

				if updatePort != 0 {
					endpoint.Port = &updatePort
				}

				if updateDatabase != "" {
					endpoint.Database = &updateDatabase
				}

				body.Endpoint = &endpoint
			}

			if len(updateAvailable) > 0 {
				scopes := make([]uuid.UUID, 0, len(updateAvailable))

				for _, reference := range updateAvailable {
					chosen, err := cli.scope(ctx, space, reference)

					if err != nil {
						return nil, err
					}

					scopes = append(scopes, chosen)
				}

				body.ScopeIds = &scopes
			}

			return api.UpdateDatastore(ctx, space, found, body)
		})

	update.Flags().StringVar(&updateName, "name", "", "new name")
	update.Flags().StringVar(&updateDescription, "description", "", "new description")
	update.Flags().StringVar(&updateDriver, "driver", "", "new driver name")
	update.Flags().StringVar(&updateHost, "host", "", "new endpoint host")
	update.Flags().IntVar(&updatePort, "port", 0, "new endpoint port")
	update.Flags().StringVar(&updateDatabase, "database", "", "new endpoint database")
	update.Flags().StringArrayVar(&updateAvailable, "available-scope", nil, "replace the applications, groups, and workspaces that may bind it")

	remove := removal("delete <datastore>", "Remove a database that nothing binds.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteDatastore(ctx, space, found)
		})

	outputs := listed(cli, "outputs <datastore>", "List the named outputs of a database.", 1, datastoreOutputs,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListDatastoreOutputs(ctx, space, found)
			}, nil
		})

	var secretFlag bool
	var outputDescription, valueFile string

	setOutput := shown(cli, "set-output <datastore> <output>", "Create an output or replace its value.", 2,
		datastoreOutputs, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			value, err := cli.payload(ctx, valueFile)

			if err != nil {
				return nil, err
			}

			body := client.DatastoreOutputPut{Secret: secretFlag, Value: value}

			if outputDescription != "" {
				body.Description = &outputDescription
			}

			return api.PutDatastoreOutput(ctx, space, found, arguments[1], body)
		})

	setOutput.Flags().BoolVar(&secretFlag, "secret", false, "keep the output encrypted and never print it in listings")
	setOutput.Flags().StringVar(&outputDescription, "description", "", "what the output is for")
	setOutput.Flags().StringVar(&valueFile, "value-file", "", "file holding the value, taken exactly")

	rotate := shown(cli, "rotate-output <datastore> <output>", "Add a new output version, keeping old bindings working.",
		2, datastoreOutputs, func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			value, err := cli.payload(ctx, valueFile)

			if err != nil {
				return nil, err
			}

			return api.RotateDatastoreOutput(ctx, space, found, arguments[1], client.DatastoreOutputRotate{Value: value})
		})

	rotate.Flags().StringVar(&valueFile, "value-file", "", "file holding the new value, taken exactly")

	reveal := leaf("reveal-output <datastore> <output>", "Print an output's current value. The server audits every call.",
		2, func(ctx context.Context, arguments []string) error {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return err
			}

			revealed, err := fetch[client.DatastoreOutputRevealed](api.RevealDatastoreOutput(ctx, space, found, arguments[1]))

			if err != nil {
				return err
			}

			if done, err := cli.structured(revealed.raw); done {
				return err
			}

			_, err = cli.streams.Output.Write([]byte(revealed.value.Value + "\n"))

			return err
		})

	usageCmd := leaf("usage <datastore>", "List the bindings that use a database.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return err
			}

			item, err := fetch[client.DatastoreUsage](api.GetDatastoreUsage(ctx, space, found))

			if err != nil {
				return err
			}

			if done, err := cli.structured(item.raw); done {
				return err
			}

			rows := make([][]string, len(item.value.Bindings))

			for index, binding := range item.value.Bindings {
				rows[index] = datastoreBindings.row(binding)
			}

			return cli.table(cli.streams.Output, datastoreBindings.titles, rows)
		})

	bindings := listed(cli, "bindings <datastore>", "List a database's bindings.", 1, datastoreBindings,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListDatastoreBindings(ctx, space, found,
					&client.ListDatastoreBindingsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	var bindingScope, bindingEnv string
	var bindingItems []string

	bind := shown(cli, "bind <datastore>", "Bind outputs to variables or files in an application, group, or workspace.", 1, datastoreBindings,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if bindingScope == "" {
				return nil, usage("--scope is required.")
			}

			items, err := parseBindingItems(bindingItems)

			if err != nil {
				return nil, err
			}

			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			scope, err := cli.scope(ctx, space, bindingScope)

			if err != nil {
				return nil, err
			}

			body := client.DatastoreBindingCreate{ScopeID: scope, Items: items}

			if bindingEnv != "" {
				environment, err := cli.environment(ctx, space, bindingEnv)

				if err != nil {
					return nil, err
				}

				body.EnvironmentID = &environment
			}

			return api.CreateDatastoreBinding(ctx, space, found, body)
		})

	bind.Flags().StringVar(&bindingScope, "scope", "", "application, group, or workspace that receives the binding")
	bind.Flags().StringVar(&bindingEnv, "env", "", "limit the binding to one environment")
	bind.Flags().StringArrayVar(&bindingItems, "item", nil, "output:variable:name or output:file:path (repeatable)")
	bind.Example = "  runtime datastore bind main-db --scope bukkit/lobby --item host:variable:db.host --item password:variable:db.password"

	rebind := shown(cli, "rebind <datastore> <binding>", "Replace a binding's items, pinning current versions.", 2,
		datastoreBindings, func(ctx context.Context, arguments []string) (*http.Response, error) {
			items, err := parseBindingItems(bindingItems)

			if err != nil {
				return nil, err
			}

			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			binding, err := identifier(arguments[1])

			if err != nil {
				return nil, err
			}

			return api.UpdateDatastoreBinding(ctx, space, found, binding, client.DatastoreBindingUpdate{Items: items})
		})

	rebind.Flags().StringArrayVar(&bindingItems, "item", nil, "output:variable:name or output:file:path (repeatable)")

	unbind := removal("unbind <datastore> <binding>", "Remove a binding.", 2,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			binding, err := identifier(arguments[1])

			if err != nil {
				return nil, err
			}

			return api.DeleteDatastoreBinding(ctx, space, found, binding)
		})

	operations := listed(cli, "operations <datastore>", "List recorded driver operations.", 1, datastoreOperations,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListDatastoreOperations(ctx, space, found,
					&client.ListDatastoreOperationsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	var operationAccount, operationPasswordFile string

	operate := shown(cli, "operate <datastore> <action> <database>",
		"Ask the driver of this entry to manage a database or a credential.", 3, datastoreOperations,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			action := client.DatastoreOperationCreateAction(arguments[1])

			if !action.Valid() {
				return nil, usage(
					"The action must be create, adopt, archive, remove, rotate_credential, or retire_credential.",
				)
			}

			api, space, found, err := namedDatastore(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.DatastoreOperationCreate{Action: action, Database: &arguments[2]}

			if operationAccount != "" {
				body.Account = &operationAccount
			}

			if operationPasswordFile != "" {
				password, err := cli.payload(ctx, operationPasswordFile)

				if err != nil {
					return nil, err
				}

				body.Password = &password
			}

			return api.CreateDatastoreOperation(ctx, space, found, body)
		})

	operate.Flags().StringVar(&operationAccount, "account", "", "account the action applies to")
	operate.Flags().StringVar(&operationPasswordFile, "password-file", "", "file holding an account password, taken exactly")

	return group("datastore", "Manage databases, their outputs, bindings, and drivers.",
		list, get, create, update, remove, outputs, setOutput, rotate, reveal, usageCmd, bindings, bind, rebind, unbind,
		operations, operate)
}
