package command

import (
	"context"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var secrets = view[client.Secret]{
	titles: []string{"NAME", "ID", "SCOPE ID", "ENVIRONMENT ID", "VERSION"},
	row: func(item client.Secret) []string {
		return []string{
			item.Name, item.ID.String(), item.ScopeID.String(), optional(item.EnvironmentID),
			number(item.LatestVersion),
		}
	},
	name: func(item client.Secret) string { return item.ID.String() },
}

var versions = view[client.Version]{
	titles: []string{"VERSION", "AUTHOR", "CREATED"},
	row: func(item client.Version) []string {
		return []string{number(item.Version), item.Author.Name, moment(item.CreatedAt)}
	},
	name: func(item client.Version) string { return number(item.Version) },
}

var usages = view[client.SecretUsage]{
	titles: []string{"APPLICATION ID", "ENVIRONMENT ID", "STATE", "VERSION", "RELEASE ID", "DEPLOYED", "PENDING RELEASE ID"},
	row: func(item client.SecretUsage) []string {
		return []string{
			item.ApplicationID.String(), item.EnvironmentID.String(), string(item.State), number(item.Version),
			item.ReleaseID.String(), strconv.FormatBool(item.Deployed), optional(item.PendingReleaseID),
		}
	},
	name: func(item client.SecretUsage) string { return item.ApplicationID.String() },
}

var renewals = view[client.SecretRelease]{
	titles: []string{"APPLICATION ID", "ENVIRONMENT ID", "RELEASE ID", "PROBLEM", "MESSAGE"},
	row: func(item client.SecretRelease) []string {
		return []string{
			item.ApplicationID.String(), item.EnvironmentID.String(), releaseName(item), optional(item.Code),
			optional(item.Message),
		}
	},
	name: releaseName,
}

func releaseName(item client.SecretRelease) string {
	if item.Release == nil {
		return ""
	}

	return item.Release.ID.String()
}

// vault resolves a secret by ID or name, optionally among those of one scope.
func (cli *console) vault(ctx context.Context, space uuid.UUID, reference string, scope *uuid.UUID) (uuid.UUID, error) {
	return lookup("secret", reference, func(limit *int, cursor *string) (*http.Response, error) {
		params := &client.ListSecretsParams{Limit: limit, Cursor: cursor, ScopeID: scope}

		return cli.api.ListSecrets(ctx, space, params)
	},
		func(item client.Secret) uuid.UUID { return item.ID },
		func(item client.Secret) string { return item.Name })
}

func (cli *console) secrets() *cobra.Command {
	var scope, env, path string
	var version int

	holder := func(ctx context.Context, space uuid.UUID) (*uuid.UUID, error) {
		found, _, err := cli.filters(ctx, space, scope, "")

		return found, err
	}

	// named resolves the secret argument shared by the commands that act on one secret.
	named := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		within, err := holder(ctx, space)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.vault(ctx, space, reference, within)

		return api, space, found, err
	}

	list := listed(cli, "list", "List secret names.", 0, secrets, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		within, err := holder(ctx, space)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListSecrets(ctx, space, &client.ListSecretsParams{Limit: limit, Cursor: cursor, ScopeID: within})
		}, nil
	})

	get := shown(cli, "get <secret>", "Show a secret's metadata.", 1, secrets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetSecret(ctx, space, found)
		})

	create := shown(cli, "create <name>", "Create a secret, reading its value from standard input.", 1, secrets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if scope == "" {
				return nil, usage("--scope is required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.SecretCreate{Name: arguments[0]}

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

			if body.Value, err = cli.payload(ctx, path); err != nil {
				return nil, err
			}

			return api.CreateSecret(ctx, space, body)
		})

	create.Flags().StringVar(&env, "env", "", "limit the secret to one environment")
	create.Flags().StringVar(&path, "value-file", "", "file holding the value, taken exactly")

	create.Example = "  runtime secret create database-password --scope bukkit < password.txt"

	history := listed(cli, "versions <secret>", "List a secret's versions.", 1, versions,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListVersionsParams{Limit: limit, Cursor: cursor}

				return api.ListVersions(ctx, space, found, params)
			}, nil
		})

	add := shown(cli, "add-version <secret>", "Add a version, reading its value from standard input.", 1, versions,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			value, err := cli.payload(ctx, path)

			if err != nil {
				return nil, err
			}

			return api.CreateVersion(ctx, space, found, client.VersionCreate{Value: value})
		})

	add.Flags().StringVar(&path, "value-file", "", "file holding the value, taken exactly")

	uses := listed(cli, "usage <secret>", "List the applications that use a secret and the version each uses.", 1, usages,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListSecretUsage(ctx, space, found, &client.ListSecretUsageParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	referring := listed(cli, "variables <secret>", "List the published variables that refer to a secret.", 1, entries,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListSecretVariablesParams{Limit: limit, Cursor: cursor}

				return api.ListSecretVariables(ctx, space, found, params)
			}, nil
		})

	release := leaf("release <secret>", "Create a release with the newest version for each affected application.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return err
			}

			return cli.renew(func(_ *int, cursor *string) (*http.Response, error) {
				return api.ReleaseSecret(ctx, space, found, &client.ReleaseSecretParams{Cursor: cursor})
			})
		})

	release.Annotations = map[string]string{annotationWatch: "true"}
	release.Long = release.Short + `

Nothing is deployed. Deploy each release as usual, so that its policies apply.
Applications whose configuration names an older version are listed and skipped.`

	reveal := leaf("reveal <secret>", "Print a secret value. The server audits every call.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return err
			}

			chosen := version

			if chosen == 0 {
				secret, err := fetch[client.Secret](api.GetSecret(ctx, space, found))

				if err != nil {
					return err
				}

				chosen = secret.value.LatestVersion
			}

			revealed, err := fetch[client.VersionRevealed](api.RevealVersion(ctx, space, found, chosen))

			if err != nil {
				return err
			}

			if done, err := cli.structured(revealed.raw); done {
				return err
			}

			_, err = cli.streams.Output.Write([]byte(revealed.value.Value + "\n"))

			return err
		})

	reveal.Flags().IntVar(&version, "version", 0, "version number (default latest)")

	for _, cmd := range []*cobra.Command{list, get, create, history, add, uses, referring, release, reveal} {
		cmd.Flags().StringVar(&scope, "scope", "", "application, group, or workspace that holds the secret")
	}

	return group("secret", "Manage secrets.", list, get, create, history, add, uses, referring, release, reveal)
}

// renew shows every release and fails when an application was left without one.
func (cli *console) renew(next pager) error {
	result, err := collect[client.SecretRelease](0, next)

	if err != nil {
		return err
	}

	if err := present(cli, renewals, result); err != nil {
		return err
	}

	skipped := 0

	for _, item := range result.items {
		if item.value.Release == nil {
			skipped++
		}
	}

	if skipped == 0 {
		return nil
	}

	return &failure{
		Code: "release_incomplete", Message: fmt.Sprintf("%d applications have no new release.", skipped),
		exit: exitFailed,
	}
}
