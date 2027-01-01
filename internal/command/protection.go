package command

import (
	"context"
	"net/http"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var protectedPaths = view[client.EffectiveProtectedPath]{
	titles: []string{"VOLUME", "PATH", "LIFTED", "SOURCE"},
	row: func(item client.EffectiveProtectedPath) []string {
		return []string{item.Volume, item.Path, strconv.FormatBool(item.Lifted), item.Source}
	},
	name: func(item client.EffectiveProtectedPath) string { return item.Volume + ":" + item.Path },
}

// instanceProtection shows which rules cover an instance. They are changed as policies and templates.
func (cli *console) instanceProtection(app, env *string) *cobra.Command {
	return listed(cli, "protected-paths <instance>", "List the protected paths of an instance and what protects them.",
		1, protectedPaths, func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListInstanceProtectedPaths(ctx, space, found)
			}, nil
		})
}
