package command

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var holds = view[client.Hold]{
	titles: []string{"ID", "STATE", "TARGET", "REASON", "AUTHOR", "CREATED", "EXPIRES", "RELEASED"},
	row: func(item client.Hold) []string {
		target := ""

		if item.ScopeID != nil {
			target = "scope " + item.ScopeID.String()
		}

		if item.InstanceID != nil {
			target = "instance " + item.InstanceID.String()
		}

		return []string{
			item.ID.String(), string(item.State), target, item.Reason, item.Author.Name, moment(item.CreatedAt),
			optionalTimeText(item.ExpiresAt), optionalTimeText(item.ReleasedAt),
		}
	},
	name: func(item client.Hold) string { return item.ID.String() },
}

func optionalTimeText(value *time.Time) string {
	if value == nil {
		return ""
	}

	return moment(*value)
}

func (cli *console) holds() *cobra.Command {
	var scope, instance string
	var active bool

	list := listed(cli, "list", "List holds, newest first.", 0, holds,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListHoldsParams{}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return nil, err
				}

				params.ScopeID = &found
			}

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			if active {
				params.Active = &active
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params
				page.Limit, page.Cursor = limit, cursor

				return api.ListHolds(ctx, space, &page)
			}, nil
		})

	list.Flags().StringVar(&scope, "scope", "", "only holds on this application, group, or workspace")
	list.Flags().StringVar(&instance, "instance", "", "only holds on this instance")
	list.Flags().BoolVar(&active, "active", false, "only active holds")

	var applyScope, applyInstance, reason, expiresAt string

	apply := leaf("apply", "Apply a hold to an application, group, or workspace, or to one instance.", 0, func(ctx context.Context, _ []string) error {
		if (applyScope == "") == (applyInstance == "") {
			return usage("Choose an application, group, or workspace with --scope, or one instance with --instance.")
		}

		if strings.TrimSpace(reason) == "" {
			return usage("--reason is required.")
		}

		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		body := client.HoldCreate{Reason: reason}

		if applyScope != "" {
			found, err := cli.scope(ctx, space, applyScope)

			if err != nil {
				return err
			}

			body.ScopeID = &found
		} else {
			found, err := cli.instance(ctx, space, applyInstance, "", "")

			if err != nil {
				return err
			}

			body.InstanceID = &found
		}

		if expiresAt != "" {
			parsed, err := time.Parse(time.RFC3339, expiresAt)

			if err != nil {
				return usage("--expires-at must be an RFC 3339 time.")
			}

			body.ExpiresAt = &parsed
		}

		item, err := fetch[client.Hold](api.CreateHold(ctx, space, body))

		if err != nil {
			return err
		}

		return show(cli, holds, item)
	})

	apply.Flags().StringVar(&applyScope, "scope", "", "application or group to hold, or \".\" for the whole workspace")
	apply.Flags().StringVar(&applyInstance, "instance", "", "one instance to hold, by name or ID")
	apply.Flags().StringVar(&reason, "reason", "", "why the hold is applied")
	apply.Flags().StringVar(&expiresAt, "expires-at", "", "when the hold ends on its own, as RFC 3339")

	var releaseReason string

	var releaseCommand *cobra.Command

	releaseCommand = shown(cli, "release <hold-id>", "Release a hold.", 1, holds,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.HoldRelease{Reason: changed(releaseCommand, "reason", &releaseReason)}

			return api.ReleaseHold(ctx, space, found, body)
		})

	releaseCommand.Flags().StringVar(&releaseReason, "reason", "", "why the hold is released")

	return group("hold", "Apply and release holds on applications, groups, workspaces, and instances.", list, apply, releaseCommand)
}
