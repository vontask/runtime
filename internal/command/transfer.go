package command

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var transfers = view[client.Transfer]{
	titles: []string{
		"ID", "PURPOSE", "STATE", "REASON", "SOURCE", "TARGET", "RECEIVED", "VERIFIED", "SIZE", "RATE", "EXPIRES",
	},
	row: func(item client.Transfer) []string {
		reason := optional(item.Reason)

		return []string{
			item.ID.String(), item.Purpose, string(item.State), first(optional(item.Code), reason),
			place(item.Source), place(item.Target), number(item.Received), optional(item.Verified),
			optional(item.Size), number(item.Rate), moment(item.ExpiresAt),
		}
	},
	name: func(item client.Transfer) string { return item.ID.String() },
}

// place names one end briefly.
func place(end client.TransferEnd) string {
	label := string(end.Kind)

	if end.InstanceID != nil {
		label = end.InstanceID.String()
	}

	if end.Volume != nil {
		label += ":" + *end.Volume
	}

	if end.Path != nil {
		label += ":" + *end.Path
	}

	return label
}

func (cli *console) transfers() *cobra.Command {
	var finished bool
	var instance string
	var states []string

	type operation func(api *client.Client, ctx context.Context, space, id uuid.UUID) (*http.Response, error)

	act := func(run operation) request {
		return func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return run(api, ctx, space, id)
		}
	}

	list := listed(cli, "list", "List transfers of large files, newest first.", 0, transfers,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			filter := client.ListTransfersParams{Finished: &finished}

			if len(states) > 0 {
				chosen := make([]client.TransferState, len(states))

				for index, state := range states {
					if chosen[index] = client.TransferState(state); !chosen[index].Valid() {
						return nil, usage("--state does not know " + state + ".")
					}
				}

				filter.State = &chosen
			}

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return nil, err
				}

				filter.InstanceID = &found
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := filter
				params.Limit, params.Cursor = limit, cursor

				return api.ListTransfers(ctx, space, &params)
			}, nil
		})

	list.Flags().BoolVar(&finished, "finished", false, "include finished transfers")
	list.Flags().StringSliceVar(&states, "state", nil, "only transfers in these states, such as running or failed")
	list.Flags().StringVar(&instance, "instance", "", "only transfers of this instance")

	return group(
		"transfer", "Follow and control transfers of large files.", list,
		shown(cli, "get <transfer>", "Show a transfer.", 1, transfers, act(
			func(api *client.Client, ctx context.Context, space, id uuid.UUID) (*http.Response, error) {
				return api.GetTransfer(ctx, space, id)
			})),
		shown(cli, "pause <transfer>", "Pause a transfer. It keeps what has arrived.", 1, transfers, act(
			func(api *client.Client, ctx context.Context, space, id uuid.UUID) (*http.Response, error) {
				return api.PauseTransfer(ctx, space, id)
			})),
		shown(cli, "resume <transfer>", "Continue a paused transfer.", 1, transfers, act(
			func(api *client.Client, ctx context.Context, space, id uuid.UUID) (*http.Response, error) {
				return api.ResumeTransfer(ctx, space, id)
			})),
		removal("cancel <transfer>", "Cancel a transfer and delete what has arrived.", 1, act(
			func(api *client.Client, ctx context.Context, space, id uuid.UUID) (*http.Response, error) {
				return api.CancelTransfer(ctx, space, id)
			})),
	)
}
