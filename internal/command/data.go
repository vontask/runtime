package command

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var remains = view[client.RetainedData]{
	titles: []string{"INSTANCE", "INSTANCE ID", "AGENT ID", "REMOVED", "VOLUMES", "FILES"},
	row: func(item client.RetainedData) []string {
		volumes := make([]string, len(item.Volumes))

		for index, volume := range item.Volumes {
			volumes[index] = volume.Name

			if volume.Bytes != nil {
				volumes[index] += fmt.Sprintf(" (%d bytes)", *volume.Bytes)
			}
		}

		return []string{
			item.InstanceName, item.InstanceID.String(), item.AgentID.String(), moment(item.RemovedAt),
			strings.Join(volumes, ", "), fmt.Sprint(item.Files),
		}
	},
	name: func(item client.RetainedData) string { return item.InstanceID.String() },
}

var crashes = view[client.Crash]{
	titles: []string{"ID", "AT", "EXIT CODE", "OUT OF MEMORY", "RESTARTED", "RELEASE ID"},
	row: func(item client.Crash) []string {
		return []string{
			item.ID, moment(item.At), number(item.ExitCode), fmt.Sprint(item.MemoryExhausted), fmt.Sprint(item.Restarted),
			optional(item.ReleaseID),
		}
	},
	name: func(item client.Crash) string { return item.ID },
}

func (cli *console) retained() *cobra.Command {
	var agent string
	var wait bool

	list := listed(cli, "list", "List the data that removed instances left on their machines.", 0, remains,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := &client.ListRetainedDataParams{}

			if agent != "" {
				found, err := cli.agent(ctx, space, agent)

				if err != nil {
					return nil, err
				}

				params.AgentID = &found
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListRetainedData(ctx, space, params)
			}, nil
		})

	list.Flags().StringVar(&agent, "agent", "", "only data on this agent")

	remove := leaf("delete <instance-id>", "Delete the data of a removed instance for good.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			queued, err := fetch[client.Operation](api.DeleteRetainedData(ctx, space, found))

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, operations, queued)
			}

			return cli.watch(ctx, space, queued.value.ID)
		})

	remove.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 if the operation fails")

	return group("data", "Inspect, reuse, and delete what removed instances left behind.", list, cli.takeover(), remove)
}

func (cli *console) takeover() *cobra.Command {
	var app, env, key, name string
	var replace, wait bool

	const short = "Give a stopped instance the volume of a removed one."

	cmd := leaf("take <instance> <volume> <removed-instance-id>", short, 3,
		func(ctx context.Context, arguments []string) error {
			api, space, source, err := cli.located(ctx, arguments[2])

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], app, env)

			if err != nil {
				return err
			}

			token := keyed(key)
			params := &client.TakeVolumeParams{IdempotencyKey: &token}
			body := client.VolumeTakeover{SourceInstanceID: source, Replace: &replace}

			if name != "" {
				body.SourceVolume = &name
			}

			queued, err := fetch[client.Operation](api.TakeVolume(ctx, space, found, arguments[1], params, body))

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, operations, queued)
			}

			return cli.watch(ctx, space, queued.value.ID)
		})

	cmd.Flags().StringVar(&app, "app", "", "look the instance's name up in this application")
	cmd.Flags().StringVar(&env, "env", "", "look the instance's name up in this environment")
	cmd.Flags().StringVar(&name, "source-volume", "", "the volume's former name (default the same name)")
	cmd.Flags().BoolVar(&replace, "replace", false, "if the instance's own volume holds data, retain it under the removed instance")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 if the operation fails")

	return cmd
}

// crashList takes the instance command's own filters, which its caller declares.
func (cli *console) crashList(app *string, env *string) *cobra.Command {
	return listed(cli, "crashes <instance>", "List recent crashes. JSON and YAML output include what was written.", 1,
		crashes, func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			var found uuid.UUID

			if found, err = cli.instance(ctx, space, arguments[0], *app, *env); err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListCrashes(ctx, space, found)
			}, nil
		})
}
