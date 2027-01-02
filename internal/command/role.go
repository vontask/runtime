package command

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

func warnings(found *client.AccessWarnings) string {
	if found == nil {
		return ""
	}

	messages := make([]string, 0, len(*found))

	for _, warning := range *found {
		messages = append(messages, warning.Message)
	}

	return strings.Join(messages, " ")
}

var roles = view[client.RoleDefinition]{
	titles: []string{"NAME", "ID", "VERSION", "PERMISSIONS", "WARNINGS"},
	row: func(item client.RoleDefinition) []string {
		return []string{
			item.Name, optional(item.ID), optional(item.Version), strings.Join(spell(item.Permissions), ", "),
			warnings(item.Warnings),
		}
	},
	name: func(item client.RoleDefinition) string { return item.Name },
}

var mappings = view[client.GroupMapping]{
	titles: []string{"ID", "PROVIDER", "GROUP", "ROLE", "SCOPE ID", "ENVIRONMENT ID"},
	row: func(item client.GroupMapping) []string {
		return []string{
			item.ID.String(), item.ProviderName, item.Group, titled(item.Role, item.RoleName), item.ScopeID.String(),
			optional(item.EnvironmentID),
		}
	},
	name: func(item client.GroupMapping) string { return item.ID.String() },
}

func spell(permissions []client.Permission) []string {
	names := make([]string, len(permissions))

	for index, permission := range permissions {
		names[index] = string(permission)
	}

	return names
}

// titled returns the name of a custom role, or that of a built-in one.
func titled(role client.Role, name *string) string {
	if name != nil {
		return *name
	}

	return string(role)
}

// award resolves what --role names: a built-in role, or a custom one by name or ID.
func (cli *console) award(ctx context.Context, space uuid.UUID, reference string) (client.Role, *uuid.UUID, error) {
	if role := client.Role(reference); role.Valid() && role != client.Custom {
		return role, nil, nil
	}

	found, err := cli.role(ctx, space, reference)

	return client.Custom, &found, err
}

func (cli *console) role(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	return lookup("custom role", reference, func(*int, *string) (*http.Response, error) {
		return cli.api.ListRoles(ctx, space)
	},
		func(item client.RoleDefinition) uuid.UUID {
			if item.ID == nil {
				return uuid.Nil
			}

			return *item.ID
		},
		func(item client.RoleDefinition) string { return item.Name })
}

func (cli *console) roles() *cobra.Command {
	var description, name string
	var permissions []string
	var version int

	allowed := func() []client.Permission {
		list := make([]client.Permission, len(permissions))

		for index, permission := range permissions {
			list[index] = client.Permission(permission)
		}

		return list
	}

	list := listed(cli, "list", "List built-in and custom roles.", 0, roles,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListRoles(ctx, space)
			}, nil
		})

	create := shown(cli, "create <name>", "Define a custom role.", 1, roles,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if len(permissions) == 0 {
				return nil, usage("--permission is required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.CreateRole(ctx, space, client.RoleCreate{
				Name: arguments[0], Description: &description, Permissions: allowed(),
			})
		})

	create.Flags().StringVar(&description, "description", "", "what the role is for")
	create.Flags().StringSliceVar(&permissions, "permission", nil, "permission to include, repeatable")

	create.Example = "  runtime role create deployer --permission config.read,deployment.create"

	update := &cobra.Command{}

	update = shown(cli, "update <role>", "Change a custom role for everyone who holds it.", 1, roles,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if version == 0 {
				return nil, usage("--version is required. See runtime role list.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.role(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.RoleUpdate{
				Version:     version,
				Name:        changed(update, "name", &name),
				Description: changed(update, "description", &description),
			}

			if len(permissions) > 0 {
				body.Permissions = new(allowed())
			}

			return api.UpdateRole(ctx, space, found, body)
		})

	update.Flags().IntVar(&version, "version", 0, "the version you read")
	update.Flags().StringVar(&name, "name", "", "new name")
	update.Flags().StringVar(&description, "description", "", "new description")
	update.Flags().StringSliceVar(&permissions, "permission", nil, "complete new list of permissions, repeatable")

	remove := removal("delete <role>", "Delete a custom role that nobody holds.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.role(ctx, space, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.DeleteRole(ctx, space, found)
		})

	return group("role", "Manage custom roles.", list, create, update, remove)
}

func (cli *console) mappings() *cobra.Command {
	var provider, name, role, scope, env string

	list := listed(cli, "list", "List group mappings.", 0, mappings,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListGroupMappings(ctx, space, &client.ListGroupMappingsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	create := shown(cli, "create", "Give a role to everyone in an identity provider's group.", 0, mappings,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			if provider == "" || name == "" || role == "" || scope == "" {
				return nil, usage("--provider, --group, --role, and --scope are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.GroupMappingCreate{Group: name}

			if body.ProviderID, err = cli.provider(ctx, provider); err != nil {
				return nil, err
			}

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

			return api.CreateGroupMapping(ctx, space, body)
		})

	create.Flags().StringVar(&provider, "provider", "", "identity provider name or ID")
	create.Flags().StringVar(&name, "group", "", "group exactly as the provider names it")
	create.Flags().StringVar(&role, "role", "", "built-in role, or a custom role's name or ID")
	create.Flags().StringVar(&scope, "scope", "", "application, group, or workspace the role covers, \".\" for the whole workspace")
	create.Flags().StringVar(&env, "env", "", "limit the role to one environment")

	remove := removal("delete <mapping-id>", "Delete a group mapping and the access it gave.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteGroupMapping(ctx, space, found)
		})

	return group("group-mapping", "Manage roles that an identity provider's groups give.", list, create, remove)
}
