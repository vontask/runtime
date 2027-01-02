package command

import (
	"context"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var archives = view[client.ScopeArchive]{
	titles: []string{"GROUPS", "APPLICATIONS", "INSTANCES", "VIOLATIONS"},
	row: func(item client.ScopeArchive) []string {
		return []string{
			number(item.Groups), number(item.Applications), number(item.Instances), number(len(item.Violations)),
		}
	},
	name: func(client.ScopeArchive) string { return "" },
}

func (cli *console) scopeArchival() *cobra.Command {
	var retire, preview bool

	cmd := leaf("archive <scope>", "Archive a group or application, with everything beneath it.", 1,
		func(ctx context.Context, arguments []string) error {
			if preview {
				return cli.archiveDetails(ctx, arguments[0])
			}

			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return err
			}

			body := client.ScopeArchival{RetireInstances: &retire}
			item, err := fetch[client.Scope](api.ArchiveScope(ctx, space, found, body))

			if err != nil {
				return err
			}

			return show(cli, scopes, item)
		})

	cmd.Flags().BoolVar(&retire, "retire-instances", false, "scale everything beneath it to zero")
	cmd.Flags().BoolVar(&preview, "preview", false, "show what archiving would cover, without doing it")

	cmd.Example = "  runtime scope archive practice/lobby --retire-instances"

	return cmd
}

func (cli *console) scopeRestoration() *cobra.Command {
	var lenient, preview bool

	cmd := leaf("restore <scope>", "Restore an archived group or application.", 1,
		func(ctx context.Context, arguments []string) error {
			if preview {
				return cli.archiveDetails(ctx, arguments[0])
			}

			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return err
			}

			body := client.ScopeRestoration{AllowViolations: &lenient}
			item, err := fetch[client.Scope](api.RestoreScope(ctx, space, found, body))

			if err != nil {
				return err
			}

			return show(cli, scopes, item)
		})

	cmd.Flags().BoolVar(&lenient, "allow-violations", false, "restore although the configuration cannot be resolved")
	cmd.Flags().BoolVar(&preview, "preview", false, "count what would return, and what stops it, without doing it")

	return cmd
}

func (cli *console) scopeDeletion() *cobra.Command {
	var confirmation string

	cmd := removal("delete <scope>", "Delete an archived group or application, and keep its history.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if confirmation == "" {
				return nil, usage("--confirm is required, with the exact path of the group or application.")
			}

			api, space, found, err := cli.placed(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteScope(ctx, space, found, &client.DeleteScopeParams{Confirm: confirmation})
		})

	cmd.Flags().StringVar(&confirmation, "confirm", "", "the exact path of the group or application")

	cmd.Example = "  runtime scope delete practice/lobby --confirm practice/lobby"

	return cmd
}

// archiveDetails shows what archiving or restoring a scope covers. The violations are part of structured output.
func (cli *console) archiveDetails(ctx context.Context, reference string) error {
	api, space, found, err := cli.placed(ctx, reference)

	if err != nil {
		return err
	}

	item, err := fetch[client.ScopeArchive](api.GetScopeArchive(ctx, space, found))

	if err != nil {
		return err
	}

	for _, violation := range item.value.Violations {
		cli.note("Violation: %s", violation.Message)
	}

	return show(cli, archives, item)
}
