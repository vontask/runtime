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

var webhooks = view[client.Webhook]{
	titles: []string{"ID", "NAME", "URL", "STATE", "EVENTS", "PENDING", "DELIVERED", "FAILING", "PROBLEM", "STATUS"},
	row: func(item client.Webhook) []string {
		events := "all"

		if len(item.Types) > 0 {
			events = strings.Join(item.Types, ",")
		}

		return []string{
			item.ID.String(), item.Name, item.URL, string(item.State), events, number(item.PendingDeliveries),
			elapsed(item.DeliveredAt), elapsed(item.FailingSince), optional(item.Code), optional(item.Status),
		}
	},
	name: func(item client.Webhook) string { return item.ID.String() },
}

// signers prints a new signing secret. Its value is the name so that scripts can capture it.
var signers = view[client.WebhookSecret]{
	titles: []string{"ID", "NAME", "SECRET"},
	row: func(item client.WebhookSecret) []string {
		return []string{item.Webhook.ID.String(), item.Webhook.Name, item.Secret}
	},
	name: func(item client.WebhookSecret) string { return item.Secret },
}

var parcels = view[client.WebhookDelivery]{
	titles: []string{
		"ID", "EVENT", "TYPE", "RESOURCE ID", "STATE", "ATTEMPTS", "CREATED", "NEXT ATTEMPT", "PROBLEM", "STATUS",
	},
	row: func(item client.WebhookDelivery) []string {
		return []string{
			item.ID.String(), item.Message.ID, item.Message.Type, optional(item.Message.ResourceID), string(item.State),
			number(item.Attempts), moment(item.CreatedAt), optional(item.NextAttemptAt), optional(item.Code),
			optional(item.Status),
		}
	},
	name: func(item client.WebhookDelivery) string { return item.ID.String() },
}

func (cli *console) webhooks() *cobra.Command {
	list := listed(cli, "list", "List the endpoints that are told about events.", 0, webhooks,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListWebhooks(ctx, space)
			}, nil
		})

	get := shown(cli, "get <webhook-id>", "Show a webhook and the state of its delivery.", 1, webhooks,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetWebhook(ctx, space, found)
		})

	remove := removal("delete <webhook-id>", "Stop sending to a webhook and delete its history.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteWebhook(ctx, space, found)
		})

	return group(
		"webhook", "Tell systems outside Runtime about events.",
		list, get, cli.webhookCreate(), cli.webhookUpdate(), cli.webhookRotate(), remove, cli.webhookDeliveries(),
		cli.webhookRetry(),
	)
}

func (cli *console) webhookCreate() *cobra.Command {
	var address string
	var types []string
	var disabled bool

	cmd := shown(cli, "create <name>", "Send signed messages about events to an HTTPS endpoint.", 1, signers,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if address == "" {
				return nil, usage("--url is required.")
			}

			body := client.WebhookCreate{Name: arguments[0], URL: address}

			if len(types) > 0 {
				body.Types = &types
			}

			if disabled {
				body.Enabled = new(false)
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.CreateWebhook(ctx, space, body)
		})

	cmd.Flags().StringVar(&address, "url", "", "HTTPS address that receives one message for each event")
	cmd.Flags().StringSliceVar(&types, "type", nil, "only these events, such as deployment.held or proposal.*")
	cmd.Flags().BoolVar(&disabled, "disabled", false, "store it without sending yet")

	cmd.Example = "  runtime webhook create approvals --url https://example.com/runtime --type deployment.held"

	return cmd
}

func (cli *console) webhookUpdate() *cobra.Command {
	var name string
	var types []string
	var enabled bool

	var cmd *cobra.Command

	cmd = shown(cli, "update <webhook-id>", "Rename, enable, or disable a webhook, or choose its events.", 1, webhooks,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			body := client.WebhookUpdate{
				Name:    changed(cmd, "name", &name),
				Types:   changed(cmd, "type", &types),
				Enabled: changed(cmd, "enabled", &enabled),
			}

			if body == (client.WebhookUpdate{}) {
				return nil, usage("Give at least one property to change.")
			}

			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.UpdateWebhook(ctx, space, found, body)
		})

	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringSliceVar(&types, "type", nil, "only these events, or an empty value for all of them")
	cmd.Flags().BoolVar(&enabled, "enabled", false, "whether it receives messages, as --enabled or --enabled=false")

	return cmd
}

func (cli *console) webhookRotate() *cobra.Command {
	var overlap time.Duration

	var cmd *cobra.Command

	cmd = shown(cli, "rotate-secret <webhook-id>", "Replace the signing secret and print the new one.", 1, signers,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			var body client.WebhookRotation

			if cmd.Flags().Changed("overlap") {
				if overlap < 0 || overlap%time.Minute != 0 {
					return nil, usage("--overlap must be a number of whole minutes, such as 90m.")
				}

				body.OverlapMinutes = new(int(overlap / time.Minute))
			}

			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RotateWebhookSecret(ctx, space, found, body)
		})

	cmd.Flags().DurationVar(&overlap, "overlap", 24*time.Hour, "how long the old secret signs too, or 0 to end it now")

	return cmd
}

func (cli *console) webhookDeliveries() *cobra.Command {
	var state string

	cmd := listed(cli, "deliveries <webhook-id>", "List the messages of the last week, newest first.", 1, parcels,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListWebhookDeliveriesParams{Limit: limit, Cursor: cursor}

				if state != "" {
					params.State = new(client.WebhookDeliveryState(state))
				}

				return api.ListWebhookDeliveries(ctx, space, found, params)
			}, nil
		})

	cmd.Flags().StringVar(&state, "state", "", "pending, delivered, or failed")

	return cmd
}

func (cli *console) webhookRetry() *cobra.Command {
	return removal("retry <webhook-id> <delivery-id>", "Send a message again as soon as possible.", 2,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			chosen, err := identifier(arguments[1])

			if err != nil {
				return nil, err
			}

			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RetryWebhookDelivery(ctx, space, found, chosen)
		})
}

var usageShape = view[client.UsageHistory]{
	titles: []string{
		"MEASURED", "FRESH", "SOURCE", "MILLICPUS", "MEMORY BYTES", "MEMORY TOTAL", "DISK BYTES", "DISK TOTAL",
		"RECEIVED B/S", "SENT B/S",
	},
	row: func(item client.UsageHistory) []string {
		current := item.Current

		return []string{
			elapsed(current.MeasuredAt), fmt.Sprint(current.Fresh), optional(current.Source), measured(current.CPUMillis),
			measured(current.MemoryBytes), optional(current.MemoryTotalBytes), measured(current.DiskBytes),
			optional(current.DiskTotalBytes), measured(current.ReceivedBytesPerSecond),
			measured(current.SentBytesPerSecond),
		}
	},
	name: func(item client.UsageHistory) string { return elapsed(item.Current.MeasuredAt) },
}

// usageRow is the table form of one measurement.
func usageRow(item client.Usage) []string {
	return []string{
		elapsed(item.MeasuredAt), fmt.Sprint(item.Fresh), optional(item.Source), measured(item.CPUMillis),
		measured(item.MemoryBytes), optional(item.MemoryTotalBytes), measured(item.DiskBytes),
		optional(item.DiskTotalBytes), measured(item.ReceivedBytesPerSecond), measured(item.SentBytesPerSecond),
	}
}

// usageReport builds a command that prints what a machine uses now. The history is in the JSON output.
func (cli *console) usageReport(
	kind string,
	short string,
	send func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error),
) *cobra.Command {
	return shown(cli, "usage <"+kind+"-id>", short, 1, usageShape,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return send(ctx, api, space, found)
		})
}

// measured keeps a value that nothing measured apart from zero.
func measured(value *int64) string {
	if value == nil {
		return "unknown"
	}

	return number(*value)
}
