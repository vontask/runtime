package command

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var dataImports = view[client.DataImport]{
	titles: []string{
		"ID", "STATE", "INSTANCE ID", "PATH", "VOLUME", "PASSES", "ENTRIES", "BYTES", "COPIED", "UNSETTLED", "CODE",
		"LIST DIGEST",
	},
	row: func(item client.DataImport) []string {
		return []string{
			item.ID.String(), string(item.State), item.InstanceID.String(), item.Path, optional(item.Volume),
			number(item.Passes), optional(item.Entries), optional(item.Bytes), optional(item.Copied),
			optional(item.Unsettled), optional(item.Code), optional(item.ListDigest),
		}
	},
	name: func(item client.DataImport) string { return item.ID.String() },
}

// hostImports manages data that is brought into an instance from a directory on its machine.
func (cli *console) hostImports() *cobra.Command {
	var instance string

	list := listed(cli, "list", "List imports from the machines of instances.", 0, dataImports,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := &client.ListDataImportsParams{}

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListDataImports(ctx, space, params)
			}, nil
		})

	list.Flags().StringVar(&instance, "instance", "", "only imports into this instance")

	get := shown(cli, "get <import-id>", "Show one import.", 1, dataImports,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetDataImport(ctx, space, id)
		})

	return group("import", "Import a directory of an instance's machine into the instance.", cli.importStart(),
		cli.importPass("copy <import-id>", "Copy what has changed since the last pass.",
			func(ctx context.Context, api *client.Client, space, id uuid.UUID) (*http.Response, error) {
				return api.CopyDataImport(ctx, space, id)
			}),
		cli.importFinish(),
		cli.importPass("cancel <import-id>", "Stop an import and delete its copy.",
			func(ctx context.Context, api *client.Client, space, id uuid.UUID) (*http.Response, error) {
				return api.CancelDataImport(ctx, space, id)
			}),
		list, get)
}

func (cli *console) importStart() *cobra.Command {
	var app, env, volume, owner, key string
	var exclude []string
	var replace, wait bool

	cmd := leaf("start <instance> <directory>", "Begin an import with a first copy. The source may still be in use.", 2,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], app, env)

			if err != nil {
				return err
			}

			token := keyed(key)
			params := &client.CreateDataImportParams{IdempotencyKey: &token}
			body := client.DataImportCreate{InstanceID: found, Path: arguments[1], Replace: &replace}

			if volume != "" {
				body.Volume = &volume
			}

			if owner != "" {
				body.Owner = &owner
			}

			if len(exclude) > 0 {
				body.Exclude = &exclude
			}

			return cli.followImport(ctx, space, wait, func() (*http.Response, error) {
				return api.CreateDataImport(ctx, space, params, body)
			})
		})

	cmd.Flags().StringVar(&app, "app", "", "look the instance's name up in this application")
	cmd.Flags().StringVar(&env, "env", "", "look the instance's name up in this environment")
	cmd.Flags().StringVar(&volume, "volume", "", "import into this volume (default the live files)")
	cmd.Flags().StringArrayVar(&exclude, "exclude", nil, "leave paths that match this pattern behind, such as 'logs/**'")
	cmd.Flags().StringVar(&owner, "owner", "", "numeric user[:group] of the copy (default the application's user)")
	cmd.Flags().BoolVar(&replace, "replace", false, "allow the copy to replace data that the instance has")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the pass, and exit 7 if it fails")

	return cmd
}

func (cli *console) importFinish() *cobra.Command {
	var stopped, wait bool

	cmd := leaf("finish <import-id>", "Copy the last changes, verify everything, and put the copy in place.", 1,
		func(ctx context.Context, arguments []string) error {
			if !stopped {
				return usage("stop whatever uses the source, and confirm that with --source-stopped")
			}

			api, space, id, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			return cli.followImport(ctx, space, wait, func() (*http.Response, error) {
				return api.FinishDataImport(ctx, space, id, client.DataImportFinish{SourceStopped: true})
			})
		})

	cmd.Flags().BoolVar(&stopped, "source-stopped", false, "confirm that nothing uses the source any more")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the pass, and exit 7 if it fails")

	return cmd
}

// importPass builds a command that asks for one more operation of an import.
func (cli *console) importPass(
	use string,
	short string,
	call func(ctx context.Context, api *client.Client, space, id uuid.UUID) (*http.Response, error),
) *cobra.Command {
	var wait bool

	cmd := leaf(use, short, 1, func(ctx context.Context, arguments []string) error {
		api, space, id, err := cli.located(ctx, arguments[0])

		if err != nil {
			return err
		}

		return cli.followImport(ctx, space, wait, func() (*http.Response, error) { return call(ctx, api, space, id) })
	})

	cmd.Flags().BoolVar(&wait, "wait", false, "wait for the operation, and exit 7 if it fails")

	return cmd
}

// followImport shows the import, and with wait the operation that carries out its latest pass.
func (cli *console) followImport(
	ctx context.Context,
	space uuid.UUID,
	wait bool,
	call func() (*http.Response, error),
) error {
	found, err := fetch[client.DataImport](call())

	if err != nil {
		return err
	}

	if !wait || found.value.OperationID == nil {
		return show(cli, dataImports, found)
	}

	return cli.watch(ctx, space, *found.value.OperationID)
}
