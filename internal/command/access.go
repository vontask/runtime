package command

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var members = view[client.Member]{
	titles: []string{"EMAIL", "NAME", "USER ID"},
	row: func(item client.Member) []string {
		return []string{item.Email, item.Name, item.UserID.String()}
	},
	name: func(item client.Member) string { return item.UserID.String() },
}

var grants = view[client.Grant]{
	titles: []string{"ID", "SUBJECT", "KIND", "ROLE", "SCOPE ID", "ENVIRONMENT ID"},
	row: func(item client.Grant) []string {
		return []string{
			item.ID.String(), item.Subject.Name, string(item.Subject.Kind), string(item.Role),
			item.ScopeID.String(), optional(item.EnvironmentID),
		}
	},
	name: func(item client.Grant) string { return item.ID.String() },
}

var tokens = view[client.Token]{
	titles: []string{"NAME", "ID", "EXPIRES", "LAST USED"},
	row: func(item client.Token) []string {
		return []string{item.Name, item.ID.String(), elapsed(item.ExpiresAt), elapsed(item.LastUsedAt)}
	},
	name: func(item client.Token) string { return item.ID.String() },
}

// issued prints a new token. Its value is the name so that scripts can capture it with --output name.
var issued = view[client.TokenCreated]{
	titles: []string{"NAME", "ID", "VALUE"},
	row: func(item client.TokenCreated) []string {
		return []string{item.Token.Name, item.Token.ID.String(), item.Value}
	},
	name: func(item client.TokenCreated) string { return item.Value },
}

var audits = view[client.Audit]{
	titles: []string{"AT", "ACTOR", "ACTION", "RESOURCE", "RESOURCE ID"},
	row: func(item client.Audit) []string {
		return []string{moment(item.At), item.Actor.Name, item.Action, item.ResourceKind, optional(item.ResourceID)}
	},
	name: func(item client.Audit) string { return item.ID.String() },
}

func (cli *console) member(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	return lookup("member", reference, func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListMembers(ctx, space, &client.ListMembersParams{Limit: limit, Cursor: cursor})
	},
		func(item client.Member) uuid.UUID { return item.UserID },
		func(item client.Member) string { return item.Email })
}

func (cli *console) token(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	return lookup("token", reference, func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListTokens(ctx, space, &client.ListTokensParams{Limit: limit, Cursor: cursor})
	},
		func(item client.Token) uuid.UUID { return item.ID },
		func(item client.Token) string { return item.Name })
}

func (cli *console) members() *cobra.Command {
	var name string
	var account bool

	list := listed(cli, "list", "List members.", 0, members, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListMembers(ctx, space, &client.ListMembersParams{Limit: limit, Cursor: cursor})
		}, nil
	})

	add := shown(cli, "add <email>", "Add a user to the workspace.", 1, members,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if account != (name != "") {
				return nil, usage("Creating an account needs both --create and --name.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.MemberCreate{Email: arguments[0]}

			if account {
				password, err := cli.secret(ctx, "Password for the new account")

				if err != nil {
					return nil, err
				}

				body.Name = &name
				body.Password = &password
			}

			return api.CreateMember(ctx, space, body)
		})

	add.Flags().BoolVar(&account, "create", false, "create the account, reading its password from standard input")
	add.Flags().StringVar(&name, "name", "", "display name for a new account")

	remove := removal("remove <member>", "Remove a member and their grants.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.member(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteMember(ctx, space, found)
		})

	return group("member", "Manage workspace members.", list, add, remove)
}

func (cli *console) grants() *cobra.Command {
	var role, scope, env, member, token string

	list := listed(cli, "list", "List grants.", 0, grants, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		var holder *uuid.UUID

		if scope != "" {
			found, err := cli.scope(ctx, space, scope)

			if err != nil {
				return nil, err
			}

			holder = &found
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListGrants(ctx, space, &client.ListGrantsParams{Limit: limit, Cursor: cursor, ScopeID: holder})
		}, nil
	})

	list.Flags().StringVar(&scope, "scope", "", "only grants held at exactly this scope")

	create := shown(cli, "create", "Grant a role to a member or API token.", 0, grants,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			if role == "" || scope == "" || (member == "") == (token == "") {
				return nil, usage("--role, --scope, and one of --member or --api-token are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.GrantCreate{Role: client.Role(role), SubjectKind: client.SubjectKindUser}

			if body.ScopeID, err = cli.scope(ctx, space, scope); err != nil {
				return nil, err
			}

			if env != "" {
				stage, err := cli.environment(ctx, space, env)

				if err != nil {
					return nil, err
				}

				body.EnvironmentID = &stage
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

			return api.CreateGrant(ctx, space, body)
		})

	create.Flags().StringVar(&role, "role", "", "viewer, developer, operator, or admin")
	create.Flags().StringVar(&scope, "scope", "", "scope the grant covers, \".\" for the whole workspace")
	create.Flags().StringVar(&env, "env", "", "limit the grant to one environment")
	create.Flags().StringVar(&member, "member", "", "member email or user ID")
	create.Flags().StringVar(&token, "api-token", "", "API token name or ID, never its value")

	create.Example = "  runtime grant create --role operator --scope bukkit --member ada@example.com"

	remove := removal("delete <grant>", "Delete a grant.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteGrant(ctx, space, found)
		})

	return group("grant", "Manage role grants.", list, create, remove)
}

func (cli *console) tokens() *cobra.Command {
	var lifetime time.Duration

	list := listed(cli, "list", "List API tokens.", 0, tokens, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListTokens(ctx, space, &client.ListTokensParams{Limit: limit, Cursor: cursor})
		}, nil
	})

	create := shown(cli, "create <name>", "Create an API token. Its value is printed once.", 1, issued,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if lifetime < 0 {
				return nil, usage("--expires-in must not be negative")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.TokenCreate{Name: arguments[0]}

			if lifetime > 0 {
				expiry := time.Now().Add(lifetime).UTC()

				body.ExpiresAt = &expiry
			}

			return api.CreateToken(ctx, space, body)
		})

	create.Flags().DurationVar(&lifetime, "expires-in", 0, "lifetime, such as 720h (default no expiry)")

	revoke := removal("revoke <token>", "Revoke an API token by name or ID.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.token(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RevokeToken(ctx, space, found)
		})

	return group("token", "Manage API tokens.", list, create, revoke)
}

func (cli *console) audit() *cobra.Command {
	var principal, resource, verb string

	list := listed(cli, "list", "List audit records, newest first.", 0, audits,
		func(ctx context.Context, _ []string) (pager, error) {
			var params client.ListAuditsParams

			if principal != "" {
				found, err := identifier(principal)

				if err != nil {
					return nil, err
				}

				params.PrincipalID = &found
			}

			if resource != "" {
				found, err := identifier(resource)

				if err != nil {
					return nil, err
				}

				params.ResourceID = &found
			}

			if verb != "" {
				params.Action = &verb
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params

				page.Limit, page.Cursor = limit, cursor

				return api.ListAudits(ctx, space, &page)
			}, nil
		})

	list.Flags().StringVar(&principal, "principal", "", "only actions by this principal ID")
	list.Flags().StringVar(&resource, "resource", "", "only actions on this resource ID")
	list.Flags().StringVar(&verb, "action", "", "only this action, such as grant.created")

	return group("audit", "Read the audit history.", list)
}
