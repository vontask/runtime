package command

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var privileges = view[client.InstanceGrant]{
	titles: []string{"ID", "SUBJECT", "KIND", "ROLE", "INSTANCE", "INSTANCE ID", "WARNINGS"},
	row: func(item client.InstanceGrant) []string {
		return []string{
			item.ID.String(), item.Subject.Name, string(item.Subject.Kind), titled(item.Role, item.RoleName),
			item.Instance.Name, item.Instance.InstanceID.String(), warnings(item.Warnings),
		}
	},
	name: func(item client.InstanceGrant) string { return item.ID.String() },
}

var petitions = view[client.InstanceAccessRequest]{
	titles: []string{"ID", "SUBJECT", "ROLE", "SCOPE ID", "INSTANCES", "APPLICATIONS", "REQUESTED"},
	row: func(item client.InstanceAccessRequest) []string {
		return []string{
			item.ID.String(), item.Grant.Subject.Name, titled(item.Grant.Role, item.Grant.RoleName),
			item.Grant.ScopeID.String(), number(item.Count), number(len(item.Applications)), moment(item.RequestedAt),
		}
	},
	name: func(item client.InstanceAccessRequest) string { return item.ID.String() },
}

var judgements = view[client.InstanceAccessResult]{
	titles: []string{"CHANGED"},
	row:    func(item client.InstanceAccessResult) []string { return []string{number(item.Changed)} },
	name:   func(item client.InstanceAccessResult) string { return number(item.Changed) },
}

func (cli *console) instanceGrants() *cobra.Command {
	var role, instance, member, token string

	list := listed(cli, "list", "List access on single instances.", 0, privileges,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			var target *uuid.UUID

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return nil, err
				}

				target = &found
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListInstanceGrants(ctx, space, &client.ListInstanceGrantsParams{
					Limit: limit, Cursor: cursor, InstanceID: target,
				})
			}, nil
		})

	list.Flags().StringVar(&instance, "instance", "", "only access on this instance")

	create := shown(cli, "create", "Give a role on one instance.", 0, privileges,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			if role == "" || instance == "" || (member == "") == (token == "") {
				return nil, usage("--role, --instance, and one of --member or --api-token are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.InstanceGrantCreate{SubjectKind: client.SubjectKindUser}

			if body.Role, body.RoleID, err = cli.award(ctx, space, role); err != nil {
				return nil, err
			}

			if body.InstanceID, err = cli.instance(ctx, space, instance, "", ""); err != nil {
				return nil, err
			}

			if member != "" {
				body.SubjectID, err = cli.member(ctx, space, member)
			} else {
				body.SubjectKind = client.SubjectKindToken
				body.SubjectID, err = cli.token(ctx, space, token)
			}

			if err != nil {
				return nil, err
			}

			return api.CreateInstanceGrant(ctx, space, body)
		})

	create.Flags().StringVar(&role, "role", "", "built-in role, or a custom role's name or ID")
	create.Flags().StringVar(&instance, "instance", "", "instance name or ID")
	create.Flags().StringVar(&member, "member", "", "member email or user ID")
	create.Flags().StringVar(&token, "api-token", "", "API token name or ID, never its value")

	remove := removal("delete <grant>", "Delete an access entry on one instance.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteInstanceGrant(ctx, space, found)
		})

	return group("instance-grant", "Manage access on single instances.", list, create, remove)
}

func (cli *console) accessRequests() *cobra.Command {
	var rejected bool

	list := listed(cli, "list", "List the included members that wait for approval in access on groups.", 0, petitions,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			state := client.RequestWaiting

			if rejected {
				state = client.RequestRejected
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListInstanceAccessRequests(ctx, space, &client.ListInstanceAccessRequestsParams{
					Limit: limit, Cursor: cursor, State: &state,
				})
			}, nil
		})

	list.Flags().BoolVar(&rejected, "rejected", false, "list what was rejected instead")

	approve := cli.judgement("approve", "Let access cover the included members that wait.",
		func(ctx context.Context, space uuid.UUID, body client.InstanceAccessChoice) (*http.Response, error) {
			return cli.api.ApproveInstanceAccess(ctx, space, body)
		})

	reject := cli.judgement("reject", "Refuse access to the included members that wait, without removing them.",
		func(ctx context.Context, space uuid.UUID, body client.InstanceAccessChoice) (*http.Response, error) {
			return cli.api.RejectInstanceAccess(ctx, space, body)
		})

	return group("access-request", "Decide on included members that wait for approval.", list, approve, reject)
}

type judge func(ctx context.Context, space uuid.UUID, body client.InstanceAccessChoice) (*http.Response, error)

// judgement builds a command that decides on named requests, or on everything that a filter matches.
func (cli *console) judgement(verb, short string, send judge) *cobra.Command {
	var every bool
	var place, grant string

	cmd := leaf(verb+" [request-id...]", short, 0, func(ctx context.Context, arguments []string) error {
		filtered := every || place != "" || grant != ""

		if filtered == (len(arguments) != 0) {
			return usage("Name the requests, or choose them with --group, --grant, or --all.")
		}

		_, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		var body client.InstanceAccessChoice

		if filtered {
			body.Filter, err = cli.awaited(ctx, space, place, grant)
		} else {
			body.Items, err = requested(arguments)
		}

		if err != nil {
			return err
		}

		item, err := fetch[client.InstanceAccessResult](send(ctx, space, body))

		if err != nil {
			return err
		}

		return show(cli, judgements, item)
	})

	cmd.Args = cobra.ArbitraryArgs

	cmd.Flags().StringVar(&place, "group", "", "everything that waits in access on this group")
	cmd.Flags().StringVar(&grant, "grant", "", "everything that waits in this access entry")
	cmd.Flags().BoolVar(&every, "all", false, "everything that waits now")

	return cmd
}

func (cli *console) awaited(
	ctx context.Context,
	space uuid.UUID,
	place, grant string,
) (*client.InstanceAccessFilter, error) {
	filter := client.InstanceAccessFilter{RequestedBefore: time.Now().UTC()}

	if place != "" {
		found, err := cli.scope(ctx, space, place)

		if err != nil {
			return nil, err
		}

		filter.GroupID = &found
	}

	if grant != "" {
		found, err := identifier(grant)

		if err != nil {
			return nil, err
		}

		filter.GrantID = &found
	}

	return &filter, nil
}

func requested(arguments []string) (*[]client.InstanceAccessItem, error) {
	items := make([]client.InstanceAccessItem, len(arguments))

	for index, argument := range arguments {
		found, err := identifier(argument)

		if err != nil {
			return nil, err
		}

		items[index].RequestID = found
	}

	return &items, nil
}
