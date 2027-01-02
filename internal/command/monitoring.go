package command

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var monitoringMembers = view[client.MonitoringMember]{
	titles: []string{
		"NAME", "HEALTH", "CONCERN", "CPU MILLIS", "MEMORY BYTES", "DISK BYTES", "MEASURED", "FRESH",
	},
	row: func(item client.MonitoringMember) []string {
		concern := ""

		if item.Concern != nil {
			concern = string(item.Concern.Code)
		}

		return []string{
			item.Name, string(item.Health), concern, measured(item.Usage.CPUMillis),
			measured(item.Usage.MemoryBytes), measured(item.Usage.DiskBytes), elapsed(item.Usage.MeasuredAt),
			fmt.Sprint(item.Usage.Fresh),
		}
	},
	name: func(item client.MonitoringMember) string { return item.Name },
}

// instanceUsage reports an instance's current use and history, or follows its live measurements.
func (cli *console) instanceUsage(app, env *string) *cobra.Command {
	var from, to, bucket, aggregate string
	var history, follow bool

	cmd := leaf("usage <instance>", "Show what an instance uses now, its history, or follow it live.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return err
			}

			if follow {
				return cli.followInstanceUsage(ctx, api, space, found)
			}

			params := &client.GetInstanceUsageParams{}

			if from != "" {
				parsed, err := time.Parse(time.RFC3339, from)

				if err != nil {
					return usage("--from takes an RFC 3339 time.")
				}

				params.From = &parsed
			}

			if to != "" {
				parsed, err := time.Parse(time.RFC3339, to)

				if err != nil {
					return usage("--to takes an RFC 3339 time.")
				}

				params.To = &parsed
			}

			if bucket != "" {
				value := client.UsageBucket(bucket)

				if !value.Valid() {
					return usage("--bucket must be 5m, 15m, or 1h.")
				}

				params.Bucket = &value
			}

			if aggregate != "" {
				value := client.UsageAggregation(aggregate)

				if !value.Valid() {
					return usage("--aggregate must be last, avg, or max.")
				}

				params.Aggregate = &value
			}

			item, err := fetch[client.UsageHistory](api.GetInstanceUsage(ctx, space, found, params))

			if err != nil {
				return err
			}

			if history {
				if done, err := cli.structured(item.raw); done {
					return err
				}

				if cli.flags.format == formatName {
					for _, point := range item.value.Points {
						fmt.Fprintln(cli.streams.Output, elapsed(point.MeasuredAt))
					}

					return nil
				}

				rows := make([][]string, len(item.value.Points))

				for index, point := range item.value.Points {
					rows[index] = usageRow(point)
				}

				return cli.table(cli.streams.Output, usageShape.titles, rows)
			}

			return show(cli, usageShape, item)
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}
	cmd.Flags().StringVar(&from, "from", "", "oldest measurement time, in RFC 3339")
	cmd.Flags().StringVar(&to, "to", "", "newest measurement time, in RFC 3339")
	cmd.Flags().StringVar(&bucket, "bucket", "", "history bucket: 5m, 15m, or 1h")
	cmd.Flags().StringVar(&aggregate, "aggregate", "", "history summary: last, avg, or max")
	cmd.Flags().BoolVar(&history, "history", false, "list history points instead of the current measurement")
	cmd.Flags().BoolVar(&follow, "follow", false, "follow live measurements until interrupted")

	return cmd
}

func (cli *console) followInstanceUsage(
	ctx context.Context,
	api *client.Client,
	space uuid.UUID,
	found uuid.UUID,
) error {
	position, failures := "", 0

	for {
		params := &client.StreamInstanceUsageParams{}

		if position != "" {
			params.LastEventID = &position
		}

		response, streamErr := api.StreamInstanceUsage(ctx, space, found, params)
		reached, err := cli.readUsageStream(response, streamErr)

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if reached != "" {
			position, failures = reached, 0
		}

		failures++

		if !isInterruption(err) || failures > reopenLimit {
			return err
		}

		cli.note("The connection was lost. Reconnecting.")

		if err := pause(ctx, cli.streams.Interval<<(failures-1)); err != nil {
			return err
		}
	}
}

func (cli *console) readUsageStream(response *http.Response, err error) (string, error) {
	if err != nil {
		return "", err
	}

	if response.StatusCode != http.StatusOK {
		return "", discard(response, nil)
	}

	defer response.Body.Close()

	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(nil, eventLimit)

	var kind, data, id, reached string

	for scanner.Scan() {
		name, value, _ := strings.Cut(scanner.Text(), ":")
		value = strings.TrimPrefix(value, " ")

		switch name {
		case "event":
			kind = value
		case "data":
			data = value
		case "id":
			id = value
		case "":
			if scanner.Text() != "" {
				continue
			}

			switch kind {
			case "end":
				return reached, endedStream([]byte(data))
			case "usage.reset":
				cli.note("The stream could not resume from the previous position.")
			case "usage":
				if err := cli.printUsageEvent([]byte(data)); err != nil {
					return reached, err
				}

				reached = id
			}

			kind, data = "", ""
		}
	}

	return reached, &failure{Code: "session_lost", Message: "The usage stream was cut off.", exit: exitUnavailable}
}

func (cli *console) printUsageEvent(data []byte) error {
	if cli.flags.format == formatJSON {
		_, err := fmt.Fprintln(cli.streams.Output, string(data))

		return err
	}

	if cli.flags.format == formatYAML {
		_, err := cli.structured(data)

		return err
	}

	var usage client.Usage

	if err := json.Unmarshal(data, &usage); err != nil {
		return fmt.Errorf("decode the measurement: %w", err)
	}

	return cli.table(cli.streams.Output, usageShape.titles, [][]string{usageRow(usage)})
}

func (cli *console) monitoringCommand() *cobra.Command {
	var scope, app, env, provider, label string
	var limit int
	var cursor string

	overview := leaf("overview", "Show combined health and use of the workspace, a group, or an application.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			params := &client.GetMonitoringOverviewParams{}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return err
				}

				params.ScopeID = &found
			}

			if app != "" {
				found, err := cli.scope(ctx, space, app)

				if err != nil {
					return err
				}

				value := client.ApplicationFilter(found)
				params.ApplicationID = &value
			}

			if env != "" {
				found, err := cli.environment(ctx, space, env)

				if err != nil {
					return err
				}

				value := client.EnvironmentFilter(found)
				params.EnvironmentID = &value
			}

			if provider != "" {
				params.Provider = &provider
			}

			if label != "" {
				params.Label = &label
			}

			if limit > 0 {
				value := client.Limit(limit)
				params.Limit = &value
			}

			if cursor != "" {
				value := client.Cursor(cursor)
				params.Cursor = &value
			}

			item, err := fetch[client.MonitoringOverview](api.GetMonitoringOverview(ctx, space, params))

			if err != nil {
				return err
			}

			if done, err := cli.structured(item.raw); done {
				return err
			}

			if cli.flags.format == formatName {
				for _, member := range item.value.Members {
					fmt.Fprintln(cli.streams.Output, member.InstanceID.String())
				}

				return nil
			}

			counts := item.value.Counts
			usage := item.value.Usage

			cli.note(
				"%s: %d instances (%d running, %d stopped, %d failed, %d unreachable, %d unknown); measurements fresh %d, "+
					"stale %d, never measured %d; CPU sum %s, memory sum %s, disk sum %s",
				item.value.Scope.Path, counts.Total, counts.Running, counts.Stopped, counts.Failed, counts.Unreachable,
				counts.Unknown, counts.Fresh, counts.Stale, counts.NeverMeasured, measured(usage.CPU.Value),
				measured(usage.Memory.Value), measured(usage.Disk.Value),
			)

			rows := make([][]string, len(item.value.Members))

			for index, member := range item.value.Members {
				rows[index] = monitoringMembers.row(member)
			}

			return cli.table(cli.streams.Output, monitoringMembers.titles, rows)
		})

	overview.Flags().StringVar(&scope, "scope", "", "group or application path or ID; absent means the workspace")
	overview.Flags().StringVar(&app, "app", "", "only instances of this application")
	overview.Flags().StringVar(&env, "env", "", "only instances in this environment")
	overview.Flags().StringVar(&provider, "provider", "", "only instances that run with this")
	overview.Flags().StringVar(&label, "label", "", "only instances with this label, as name=value")
	overview.Flags().IntVar(&limit, "limit", 0, "most members to return (default all)")
	overview.Flags().StringVar(&cursor, "cursor", "", "continue after this page cursor")

	return group("monitoring", "Inspect health and resource use across the fleet.", overview)
}
