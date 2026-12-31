package command

import (
	"context"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var registries = view[client.Registry]{
	titles: []string{"HOST", "USERNAME", "UPDATED"},
	row: func(item client.Registry) []string {
		return []string{item.Host, item.Username, moment(item.UpdatedAt)}
	},
	name: func(item client.Registry) string { return item.Host },
}

func (cli *console) registries() *cobra.Command {
	list := listed(cli, "list", "List the image registries that the workspace can sign in to.", 0, registries,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListRegistries(ctx, space)
			}, nil
		})

	remove := removal("delete <host>", "Forget the access to a registry.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteRegistry(ctx, space, arguments[0])
		})

	return group(
		"registry", "Manage access to private image registries.", list, cli.registrySet(), remove,
	)
}

func (cli *console) registrySet() *cobra.Command {
	var username, path string

	cmd := shown(cli, "set <host>", "Store the access to a registry, reading the password from standard input.", 1,
		registries, func(ctx context.Context, arguments []string) (*http.Response, error) {
			if username == "" {
				return nil, usage("--username is required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			password, err := cli.payload(ctx, path)

			if err != nil {
				return nil, err
			}

			return api.PutRegistry(ctx, space, arguments[0], client.RegistryPut{Username: username, Password: password})
		})

	cmd.Flags().StringVar(&username, "username", "", "name to sign in with")
	cmd.Flags().StringVarP(&path, "file", "f", "", "read the password from this file instead of standard input")

	cmd.Example = "  runtime registry set registry.example.com --username deploy < token.txt"

	return cmd
}
