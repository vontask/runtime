package command

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var (
	aggregates = view[client.MetricSummary]{
		titles: []string{
			"NAME", "UNIT", "KIND", "FRESH", "STALE", "MISSING", "SUM", "AVERAGE", "MINIMUM", "MAXIMUM",
		},
		row: func(item client.MetricSummary) []string {
			return []string{
				item.Name, item.Unit, string(item.Kind), strconv.Itoa(item.Fresh), strconv.Itoa(item.Stale),
				strconv.Itoa(item.Missing), decimal(item.Sum), decimal(item.Average), decimal(item.Minimum),
				decimal(item.Maximum),
			}
		},
		name: func(item client.MetricSummary) string { return item.Name },
	}

	figures = view[client.InstanceMetric]{
		titles: []string{"INSTANCE", "NAME", "VALUE", "PER SECOND", "UNIT", "STATE", "MEASURED", "PROBLEM"},
		row: func(item client.InstanceMetric) []string {
			return []string{
				item.InstanceName, item.Name, decimal(item.Value), decimal(item.RatePerSecond), item.Unit,
				string(item.State), elapsed(item.MeasuredAt), optional(item.Problem),
			}
		},
		name: func(item client.InstanceMetric) string { return item.InstanceID.String() },
	}
)

func (cli *console) metrics() *cobra.Command {
	var scope, env, state string

	list := listed(cli, "list", "Summarise the applications' own metrics.", 0, aggregates,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, place, stage, err := cli.measuredPlace(ctx, scope, env)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListMetrics(ctx, space, &client.ListMetricsParams{
					Limit: limit, Cursor: cursor, ScopeID: place, EnvironmentID: stage,
				})
			}, nil
		})

	instances := listed(cli, "instances <metric>", "List what each instance reports for one metric.", 1, figures,
		func(ctx context.Context, arguments []string) (pager, error) {
			var chosen *client.MetricState

			if state != "" {
				wanted := client.MetricState(state)
				chosen = &wanted
			}

			api, space, place, stage, err := cli.measuredPlace(ctx, scope, env)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListMetricInstances(ctx, space, arguments[0], &client.ListMetricInstancesParams{
					Limit: limit, Cursor: cursor, ScopeID: place, EnvironmentID: stage, State: chosen,
				})
			}, nil
		})

	for _, cmd := range []*cobra.Command{list, instances} {
		cmd.Flags().StringVar(&scope, "scope", "", "only instances of this application or group")
		cmd.Flags().StringVar(&env, "env", "", "only instances in this environment")
	}

	instances.Flags().StringVar(&state, "state", "", "fresh, stale, or missing")

	return group("metric", "Read the numbers that applications publish about themselves.", list, instances)
}

// measuredPlace resolves the filters that both listings of metrics share.
func (cli *console) measuredPlace(
	ctx context.Context,
	scope string,
	env string,
) (*client.Client, uuid.UUID, *uuid.UUID, *uuid.UUID, error) {
	api, space, err := cli.scoped(ctx)

	if err != nil {
		return nil, uuid.Nil, nil, nil, err
	}

	place, stage, err := cli.filters(ctx, space, scope, env)

	return api, space, place, stage, err
}

func (cli *console) instanceMetrics(app *string, env *string) *cobra.Command {
	return listed(cli, "metrics <instance>", "Show the application's own metrics. JSON output has their history.", 1,
		figures, func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.GetInstanceMetrics(ctx, space, found)
			}, nil
		})
}

// decimal keeps a value that nobody has read apart from zero.
func decimal(value *float64) string {
	if value == nil {
		return "unknown"
	}

	return strconv.FormatFloat(*value, 'g', 6, 64)
}
