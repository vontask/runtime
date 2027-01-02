package command

import (
	"context"
	"net/http"
	"strings"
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
	titles: []string{"ID", "SUBJECT", "KIND", "ROLE", "SCOPE ID", "ENVIRONMENT ID", "INCLUDED", "WAITING", "WARNINGS"},
	row: func(item client.Grant) []string {
		return []string{
			item.ID.String(), item.Subject.Name, string(item.Subject.Kind), titled(item.Role, item.RoleName),
			item.ScopeID.String(), optional(item.EnvironmentID), string(item.Included), number(item.Waiting),
			warnings(item.Warnings),
		}
	},
	name: func(item client.Grant) string { return item.ID.String() },
}

var tokens = view[client.Token]{
	titles: []string{"NAME", "ID", "EXPIRES", "LAST USED", "NETWORKS"},
	row: func(item client.Token) []string {
		var networks []string

		if item.Networks != nil {
			networks = *item.Networks
		}

		return []string{
			item.Name, item.ID.String(), elapsed(item.ExpiresAt), elapsed(item.LastUsedAt), strings.Join(networks, ", "),
		}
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

	remove := removal("remove <member>", "Remove a member and their access.", 1,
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
	var role, scope, env, member, token, included string
	var covered choice

	list := listed(cli, "list", "List access.", 0, grants, func(ctx context.Context, _ []string) (pager, error) {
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

	list.Flags().StringVar(&scope, "scope", "", "only access held at exactly this application, group, or workspace")

	create := shown(cli, "create", "Give a member or API token a role.", 0, grants,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			if role == "" || scope == "" || (member == "") == (token == "") {
				return nil, usage("--role, --scope, and one of --member or --api-token are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.GrantCreate{SubjectKind: client.SubjectKindUser}

			if body.Role, body.RoleID, err = cli.award(ctx, space, role); err != nil {
				return nil, err
			}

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

			if included != "" {
				body.Included = new(client.IncludedAccess(included))
			}

			if body.Members, err = cli.chosen(ctx, space, covered); err != nil {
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

			return api.CreateGrant(ctx, space, body)
		})

	create.Flags().StringVar(&role, "role", "", "built-in role, or a custom role's name or ID")
	create.Flags().StringVar(&scope, "scope", "", "application, group, or workspace the access covers, \".\" for the whole workspace")
	create.Flags().StringVar(&env, "env", "", "limit the access to one environment")
	create.Flags().StringVar(&member, "member", "", "member email or user ID")
	create.Flags().StringVar(&token, "api-token", "", "API token name or ID, never its value")

	create.Flags().StringVar(&included, "included", "",
		"what it does with members that a group only includes: none, approval, or automatic (default approval)")
	create.Flags().StringSliceVar(&covered.apps, "cover-app", nil,
		"included application to cover now, while members not named wait, repeatable")
	create.Flags().StringSliceVar(&covered.instances, "cover-instance", nil,
		"instance the group also contains to cover now, while members not named wait, repeatable")

	create.Example = "  runtime grant create --role operator --scope bukkit --member ada@example.com"

	update := shown(cli, "update <grant>", "Change what access on a group does with included members.", 1, grants,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if included == "" {
				return nil, usage("--included is required.")
			}

			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.UpdateGrant(ctx, space, found, client.GrantUpdate{Included: client.IncludedAccess(included)})
		})

	update.Flags().StringVar(&included, "included", "", "none, approval, or automatic")

	remove := removal("delete <grant>", "Delete an access entry.", 1,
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

	return group("grant", "Manage access.", list, create, update, remove)
}

func (cli *console) tokens() *cobra.Command {
	var lifetime time.Duration
	var networks []string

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

			if len(networks) > 0 {
				body.Networks = &networks
			}

			if lifetime > 0 {
				expiry := time.Now().Add(lifetime).UTC()

				body.ExpiresAt = &expiry
			}

			return api.CreateToken(ctx, space, body)
		})

	create.Flags().DurationVar(&lifetime, "expires-in", 0, "lifetime, such as 720h (default no expiry)")
	create.Flags().StringSliceVar(&networks, "network", nil, "address or range the token works from, repeatable")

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
