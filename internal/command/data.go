package command

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var retentionRule = view[client.MovedDataRetention]{
	titles: []string{"DAYS", "UPDATED"},
	row: func(item client.MovedDataRetention) []string {
		days := "none"

		if item.Days != nil {
			days = fmt.Sprint(*item.Days)
		}

		return []string{days, moment(item.UpdatedAt)}
	},
	name: func(item client.MovedDataRetention) string {
		if item.Days == nil {
			return "none"
		}

		return fmt.Sprint(*item.Days)
	},
}

var retentionPreview = view[client.MovedDataRetentionPreview]{
	titles: []string{"DAYS", "COUNT", "BYTES"},
	row: func(item client.MovedDataRetentionPreview) []string {
		return []string{number(item.Days), number(item.Count), number(item.Bytes)}
	},
	name: func(item client.MovedDataRetentionPreview) string { return number(item.Days) },
}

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

var movedData = view[client.MovedData]{
	titles: []string{"INSTANCE", "INSTANCE ID", "AGENT ID", "PLACEMENT", "FILES BYTES", "VOLUMES", "ACCEPTED"},
	row: func(item client.MovedData) []string {
		volumes := make([]string, len(item.Volumes))

		for index, volume := range item.Volumes {
			volumes[index] = volume.Name

			if volume.Bytes != nil {
				volumes[index] += fmt.Sprintf(" (%d bytes)", *volume.Bytes)
			}
		}

		files := ""

		if item.FilesBytes != nil {
			files = fmt.Sprint(*item.FilesBytes)
		}

		return []string{
			item.InstanceName, item.InstanceID.String(), item.AgentID.String(), number(int(item.Placement)), files,
			strings.Join(volumes, ", "), moment(optionalTime(item.AcceptedAt)),
		}
	},
	name: func(item client.MovedData) string { return item.InstanceID.String() },
}

var migrations = view[client.InstanceMigration]{
	titles: []string{
		"ID", "KIND", "STATE", "INSTANCE ID", "TARGET INSTANCE", "SOURCE AGENT", "TARGET AGENT", "CODE",
		"FINAL TRANSFER", "SETTLE DEADLINE", "LIST DIGEST", "ENTRIES", "BYTES",
	},
	row: func(item client.InstanceMigration) []string {
		return []string{
			item.ID.String(), string(item.Kind), string(item.State), item.InstanceID.String(),
			item.TargetInstanceID.String(), item.SourceAgentID.String(), item.TargetAgentID.String(),
			optional(item.Code), optional(item.FinalTransferID), elapsed(item.SettleDeadline),
			optional(item.ListDigest), optional(item.Entries), optional(item.Bytes),
		}
	},
	name: func(item client.InstanceMigration) string { return item.ID.String() },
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

	var deleteAgent string
	var deletePlacement int64
	var deleteConfirm bool

	remove := leaf("delete <instance-id>", "Delete the data of a removed instance for good.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			params := &client.DeleteRetainedDataParams{}

			if deleteAgent != "" {
				agentID, err := cli.agent(ctx, space, deleteAgent)

				if err != nil {
					return err
				}

				params.AgentID = &agentID
			}

			if deletePlacement > 0 {
				params.Placement = &deletePlacement
			}

			if deleteConfirm {
				params.Confirm = &deleteConfirm
			}

			queued, err := fetch[client.Operation](api.DeleteRetainedData(ctx, space, found, params))

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, operations, queued)
			}

			return cli.watch(ctx, space, queued.value.ID)
		})

	remove.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 if the operation fails")
	remove.Flags().StringVar(&deleteAgent, "agent", "", "the machine holding data that a relocation left")
	remove.Flags().Int64Var(&deletePlacement, "placement", 0, "the placement of the moved data")
	remove.Flags().BoolVar(&deleteConfirm, "confirm", false, "confirm that no way back is needed before acceptance")

	migrationsList := listed(cli, "migrations", "List relocations and clones.", 0, migrations,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListInstanceMigrationsParams{Limit: limit, Cursor: cursor}

				return api.ListInstanceMigrations(ctx, space, params)
			}, nil
		})

	migrationGet := shown(cli, "migration <id>", "Show one relocation or clone.", 1, migrations,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetInstanceMigration(ctx, space, id)
		})

	move := func(kind client.InstanceMigrationKind, use, short string) *cobra.Command {
		var name, release string
		var stopped bool

		cmd := leaf(use, short, 2, func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			instance, err := cli.instance(ctx, space, arguments[0], "", "")

			if err != nil {
				return err
			}

			agentID, err := cli.agent(ctx, space, arguments[1])

			if err != nil {
				return err
			}

			body := client.InstanceMigrationCreate{Kind: kind, InstanceID: instance, TargetAgentID: agentID}

			if name != "" {
				body.Name = &name
			}

			if release != "" {
				found, err := identifier(release)

				if err != nil {
					return err
				}

				body.ReleaseID = &found
			}

			if stopped {
				running := false
				body.TargetRunning = &running
			}

			created, err := fetch[client.InstanceMigration](
				api.CreateInstanceMigration(ctx, space, &client.CreateInstanceMigrationParams{}, body),
			)

			if err != nil {
				return err
			}

			return show(cli, migrations, created)
		})

		cmd.Flags().StringVar(&name, "name", "", "the name of a clone")
		cmd.Flags().StringVar(&release, "release", "", "the release of a clone")

		if kind == client.Clone {
			cmd.Flags().BoolVar(&stopped, "stopped", false, "create the clone stopped")
		}

		return cmd
	}

	accept := leaf("accept <migration-id>", "Accept a relocation whose destination has started.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			found, err := fetch[client.InstanceMigration](api.AcceptInstanceMigration(ctx, space, id))

			if err != nil {
				return err
			}

			return show(cli, migrations, found)
		})

	cancel := leaf("cancel <migration-id>", "Cancel a relocation or clone before the switch.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			found, err := fetch[client.InstanceMigration](api.CancelInstanceMigration(ctx, space, id))

			if err != nil {
				return err
			}

			return show(cli, migrations, found)
		})

	retention := group("retention", "Read or change how long data left by relocations is kept.",
		leaf("get", "Show the retention rule.", 0, func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			rule, err := fetch[client.MovedDataRetention](api.GetMovedDataRetention(ctx, space))

			if err != nil {
				return err
			}

			return show(cli, retentionRule, rule)
		}),
		leaf("set <days|none>", "Set or remove the retention rule.", 1,
			func(ctx context.Context, arguments []string) error {
				api, space, err := cli.scoped(ctx)

				if err != nil {
					return err
				}

				body := client.MovedDataRetentionPut{}

				if arguments[0] != "none" {
					var days int

					if _, err := fmt.Sscan(arguments[0], &days); err != nil {
						return usage("days must be a whole number or none")
					}

					body.Days = &days
				}

				rule, err := fetch[client.MovedDataRetention](api.PutMovedDataRetention(ctx, space, body))

				if err != nil {
					return err
				}

				return show(cli, retentionRule, rule)
			}),
		leaf("preview <days>", "Show what a retention period would delete now.", 1,
			func(ctx context.Context, arguments []string) error {
				api, space, err := cli.scoped(ctx)

				if err != nil {
					return err
				}

				var days int

				if _, err := fmt.Sscan(arguments[0], &days); err != nil {
					return usage("days must be a whole number")
				}

				preview, err := fetch[client.MovedDataRetentionPreview](
					api.PreviewMovedDataRetention(ctx, space, &client.PreviewMovedDataRetentionParams{Days: days}),
				)

				if err != nil {
					return err
				}

				return show(cli, retentionPreview, preview)
			}))

	moved := leaf("moved", "List the data that relocations left on former machines.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			response, err := fetch[client.RetainedDataPage](
				api.ListRetainedData(ctx, space, &client.ListRetainedDataParams{}),
			)

			if err != nil {
				return err
			}

			items := []client.MovedData{}

			if response.value.Moved != nil {
				items = *response.value.Moved
			}

			if cli.flags.format == formatJSON || cli.flags.format == formatYAML {
				raw, err := encode(items)

				if err != nil {
					return err
				}

				_, err = cli.structured(raw)

				return err
			}

			if cli.flags.format == formatName {
				for _, item := range items {
					fmt.Fprintln(cli.streams.Output, printable(movedData.name(item)))
				}

				return nil
			}

			rows := make([][]string, len(items))

			for index, item := range items {
				rows[index] = movedData.row(item)
			}

			return cli.table(cli.streams.Output, movedData.titles, rows)
		})

	return group("data", "Inspect, move, clone, and delete what instances left behind.", list, cli.takeover(), remove,
		cli.hostImports(), moved, migrationsList, migrationGet, move(client.Relocate, "relocate <instance> <agent>",
			"Move an instance with its data to another machine."),
		move(client.Clone, "clone <instance> <agent>", "Create a copy of an instance on a machine."),
		accept, cancel, retention)
}

func optionalTime(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}

	return *value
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
