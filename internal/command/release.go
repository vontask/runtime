package command

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var releases = view[client.Release]{
	titles: []string{"ID", "REVISION", "FILES", "DIGEST", "CREATED"},
	row: func(item client.Release) []string {
		return []string{
			item.ID.String(), number(item.Revision), number(item.FileCount), item.Digest, moment(item.CreatedAt),
		}
	},
	name: func(item client.Release) string { return item.ID.String() },
}

var targets = view[client.Target]{
	titles: []string{"APPLICATION ID", "ENVIRONMENT ID", "REPLICAS", "READY", "PENDING", "PROVIDER", "ACTIVE RELEASE", "LIVE"},
	row: func(item client.Target) []string {
		return []string{
			item.ApplicationID.String(), item.EnvironmentID.String(), number(item.Replicas), number(item.Status.Ready),
			number(item.Status.Pending), item.Provider, optional(item.ActiveReleaseID),
			describeLive(item.Live),
		}
	},
	name: func(item client.Target) string { return item.ID.String() },
}

// describeLive shows how published configuration reaches a target by itself, or nothing where it does not.
func describeLive(live *client.LiveApplication) string {
	if live == nil {
		return ""
	}

	state := string(live.State)

	if live.Code == nil {
		return state
	}

	return state + " (" + *live.Code + ")"
}

var deployments = view[client.Deployment]{
	titles: []string{"ID", "KIND", "STATE", "SUCCEEDED", "FAILED", "TOTAL", "RELEASE ID", "CREATED"},
	row: func(item client.Deployment) []string {
		return []string{
			item.ID.String(), string(item.Kind), string(item.State), number(item.Progress.Succeeded),
			number(item.Progress.Failed), number(item.Progress.Total), item.ReleaseID.String(), moment(item.CreatedAt),
		}
	},
	name: func(item client.Deployment) string { return item.ID.String() },
}

// keyed returns the caller's idempotency key or a new one, so that retries reuse a single key.
func keyed(key string) string {
	if key != "" {
		return key
	}

	return uuid.NewString()
}

func (cli *console) releases() *cobra.Command {
	var app, env, key string
	var revision int64

	list := listed(cli, "list", "List releases, newest first.", 0, releases,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			scope, stage, err := cli.filters(ctx, space, app, env)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListReleasesParams{
					Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
				}

				return api.ListReleases(ctx, space, params)
			}, nil
		})

	list.Flags().StringVar(&app, "app", "", "only this application")
	list.Flags().StringVar(&env, "env", "", "only this environment")

	create := shown(cli, "create <application>", "Resolve a revision into a release.", 1, releases,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			scope, stage, err := cli.pair(ctx, space, arguments[0], env)

			if err != nil {
				return nil, err
			}

			body := client.ReleaseCreate{ApplicationID: scope, EnvironmentID: stage}

			if revision > 0 {
				body.Revision = &revision
			}

			token := keyed(key)

			return api.CreateRelease(ctx, space, &client.CreateReleaseParams{IdempotencyKey: &token}, body)
		})

	create.Flags().StringVar(&env, "env", "", "environment")
	create.Flags().Int64Var(&revision, "revision", 0, "revision (default latest)")
	create.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	read := func(
		send func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error),
	) request {
		return func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return send(api, ctx, space, found)
		}
	}

	get := shown(cli, "get <release-id>", "Show a release.", 1, releases, read(
		func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error) {
			return api.GetRelease(ctx, space, found)
		}))

	contents := read(
		func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error) {
			return api.GetManifest(ctx, space, found)
		})

	manifest := leaf("manifest <release-id>", "Show a release's files, variables, and workload.", 1,
		func(ctx context.Context, arguments []string) error {
			result, err := fetch[client.Manifest](contents(ctx, arguments))

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			var rows [][]string

			for _, file := range result.value.Files {
				rows = append(rows, []string{"file", file.Path, file.Digest})
			}

			for _, variable := range result.value.Variables {
				value := optional(variable.Literal)

				if variable.Secret != nil {
					value = "secret " + variable.Secret.ID.String() + " version " + number(variable.Secret.Version)
				}

				rows = append(rows, []string{"variable", variable.Name, value})
			}

			if image := optional(result.value.Workload.Image); image != "" {
				rows = append(rows, []string{"workload", "image", image})
			}

			if command := result.value.Workload.Command; command != nil {
				rows = append(rows, []string{"workload", "command", strings.Join(*command, " ")})
			}

			return cli.table(cli.streams.Output, []string{"KIND", "PATH", "VALUE"}, rows)
		})

	content := leaf("content <release-id> <path>", "Write one released file before substitution.", 2,
		func(ctx context.Context, arguments []string) error {
			send := read(
				func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error) {
					return api.ReadRelease(ctx, space, found, &client.ReadReleaseParams{Path: arguments[1]})
				})

			return cli.copy(send(ctx, arguments))
		})

	return group("release", "Create and inspect releases.", list, create, get, manifest, content)
}

func (cli *console) targets() *cobra.Command {
	var app, env, provider string
	var replicas, unavailable int
	var labels map[string]string

	list := listed(cli, "list", "List deployment targets.", 0, targets, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		scope, stage, err := cli.filters(ctx, space, app, env)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params := &client.ListTargetsParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
			}

			return api.ListTargets(ctx, space, params)
		}, nil
	})

	list.Flags().StringVar(&app, "app", "", "only this application")
	list.Flags().StringVar(&env, "env", "", "only this environment")

	get := shown(cli, "get <application>", "Show a deployment target.", 1, targets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			scope, stage, err := cli.pair(ctx, space, arguments[0], env)

			if err != nil {
				return nil, err
			}

			return api.GetTarget(ctx, space, scope, stage)
		})

	get.Flags().StringVar(&env, "env", "", "environment")

	// replace writes a target, keeping every setting the command did not name. PUT replaces the whole resource.
	replace := func(ctx context.Context, cmd *cobra.Command, reference string, count *int) (*http.Response, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		scope, stage, err := cli.pair(ctx, space, reference, env)

		if err != nil {
			return nil, err
		}

		var body client.TargetPut

		current, err := fetch[client.Target](api.GetTarget(ctx, space, scope, stage))

		var fault *failure

		switch {
		case err == nil:
			body = client.TargetPut{
				Replicas:       current.value.Replicas,
				Provider:       current.value.Provider,
				Labels:         (*map[string]string)(&current.value.Labels),
				MaxUnavailable: &current.value.MaxUnavailable,
			}
		case !errors.As(err, &fault) || fault.status != http.StatusNotFound:
			return nil, err
		case count == nil || !cmd.Flags().Changed("provider"):
			return nil, usage("A new deployment target needs --replicas and --provider.")
		}

		if count != nil {
			body.Replicas = *count
		}

		if cmd.Flags().Changed("provider") {
			body.Provider = provider
		}

		if cmd.Flags().Changed("label") {
			body.Labels = &labels
		}

		if cmd.Flags().Changed("max-unavailable") {
			body.MaxUnavailable = &unavailable
		}

		return api.PutTarget(ctx, space, scope, stage, body)
	}

	var set *cobra.Command

	set = shown(cli, "set <application>", "Create or change a deployment target.", 1, targets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			return replace(ctx, set, arguments[0], changed(set, "replicas", &replicas))
		})

	set.Flags().StringVar(&env, "env", "", "environment")
	set.Flags().IntVar(&replicas, "replicas", 0, "number of instances")
	set.Flags().StringVar(&provider, "provider", "", "what instances run with, such as docker")
	set.Flags().StringToStringVar(&labels, "label", nil, "labels a machine must have, replacing the current ones")
	set.Flags().IntVar(&unavailable, "max-unavailable", 1, "instances a rollout may update at once")

	var scale *cobra.Command

	scale = shown(cli, "scale <application> <replicas>", "Change the number of instances.", 2, targets,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			count, err := replicaCount(arguments[1])

			if err != nil {
				return nil, err
			}

			return replace(ctx, scale, arguments[0], &count)
		})

	scale.Flags().StringVar(&env, "env", "", "environment")

	return group("target", "Manage where and how applications run.", list, get, set, scale)
}
