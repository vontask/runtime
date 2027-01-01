package command

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// rollout names what to deploy and whether to wait for it.
type rollout struct {
	env      string
	release  string
	key      string
	revision int64
	wait     bool
	live     bool
	hooks    string
}

// creation returns the request that deploys the release as the flags say.
func (plan rollout) creation(release uuid.UUID) (client.DeploymentCreate, error) {
	body := client.DeploymentCreate{ReleaseID: release}

	if plan.live {
		body.Live = &plan.live
	}

	if plan.hooks != "" {
		mode := client.ChangeHookMode(plan.hooks)

		if !mode.Valid() {
			return body, usage("--change-hooks is skip, automatic, or deferred.")
		}

		body.ChangeHooks = &mode
	}

	return body, nil
}

func replicaCount(reference string) (int, error) {
	count, err := strconv.Atoi(reference)

	if err != nil || count < 0 {
		return 0, usage("Replicas must be zero or a positive whole number.")
	}

	return count, nil
}

func (cli *console) launch(
	ctx context.Context,
	space uuid.UUID,
	body client.DeploymentCreate,
	key string,
	wait bool,
) error {
	params := &client.CreateDeploymentParams{IdempotencyKey: &key}

	created, err := fetch[client.Deployment](cli.api.CreateDeployment(ctx, space, params, body))

	if err != nil {
		return err
	}

	return cli.observe(ctx, space, created, wait)
}

// observe shows a deployment that was just requested, or follows it to its end.
func (cli *console) observe(ctx context.Context, space uuid.UUID, created record[client.Deployment], wait bool) error {
	if !wait {
		return show(cli, deployments, created)
	}

	cli.note("Deployment %s created.", created.value.ID)

	return cli.follow(ctx, space, created.value.ID)
}

// ship creates the release and its deployment in one request, so a refusal leaves no release behind.
func (cli *console) ship(
	ctx context.Context,
	space uuid.UUID,
	scope uuid.UUID,
	stage uuid.UUID,
	plan rollout,
	key string,
) error {
	choice, err := plan.creation(uuid.Nil)

	if err != nil {
		return err
	}

	body := client.ReleaseDeploymentCreate{
		ApplicationID: scope, EnvironmentID: stage, Live: choice.Live, ChangeHooks: choice.ChangeHooks,
	}

	if plan.revision > 0 {
		body.Revision = &plan.revision
	}

	params := &client.CreateReleaseDeploymentParams{IdempotencyKey: &key}

	both, err := fetch[struct {
		Release    client.Release  `json:"release"`
		Deployment json.RawMessage `json:"deployment"`
	}](cli.api.CreateReleaseDeployment(ctx, space, params, body))

	if err != nil {
		return err
	}

	created, err := decode[client.Deployment](both.value.Deployment)

	if err != nil {
		return err
	}

	cli.note("Release %s holds revision %d.", both.value.Release.ID, both.value.Release.Revision)

	return cli.observe(ctx, space, created, plan.wait)
}

func (cli *console) deploy() *cobra.Command {
	var plan rollout

	cmd := leaf("deploy <application>", "Release a revision and roll it out.", 1,
		func(ctx context.Context, arguments []string) error {
			if plan.release != "" && plan.revision > 0 {
				return usage("--release and --revision cannot be combined")
			}

			// A wrong mode must not leave a release behind.
			if _, err := plan.creation(uuid.Nil); err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			scope, stage, err := cli.pair(ctx, space, arguments[0], plan.env)

			if err != nil {
				return err
			}

			key := keyed(plan.key)

			if plan.release == "" {
				return cli.ship(ctx, space, scope, stage, plan, key)
			}

			release, err := identifier(plan.release)

			if err != nil {
				return err
			}

			current, err := fetch[client.Release](api.GetRelease(ctx, space, release))

			if err != nil {
				return err
			}

			if current.value.ApplicationID != scope || current.value.EnvironmentID != stage {
				return usage("That release belongs to another application or environment.")
			}

			body, err := plan.creation(release)

			if err != nil {
				return err
			}

			return cli.launch(ctx, space, body, key, plan.wait)
		})

	cmd.Flags().StringVar(&plan.env, "env", "", "environment")
	cmd.Flags().StringVar(&plan.release, "release", "", "deploy an existing release ID")
	cmd.Flags().Int64Var(&plan.revision, "revision", 0, "revision to release (default latest)")
	cmd.Flags().BoolVar(&plan.wait, "wait", false, "wait, and exit 7 if the deployment fails")
	cmd.Flags().StringVar(&plan.key, "idempotency-key", "", "repeat safely across invocations")
	cmd.Flags().BoolVar(&plan.live, "live", false, "replace files while the application keeps running")
	cmd.Flags().StringVar(&plan.hooks, "change-hooks", "", "skip, automatic, or deferred, instead of the configured mode")

	cmd.Example = "  runtime deploy bukkit/practice/lobby --env production --wait\n" +
		"  runtime deploy bukkit/practice/lobby --env production --live --change-hooks automatic"

	return cmd
}

// previous finds the most recent successfully deployed release other than the active one.
func (cli *console) previous(ctx context.Context, space, scope, stage uuid.UUID) (uuid.UUID, error) {
	target, err := fetch[client.Target](cli.api.GetTarget(ctx, space, scope, stage))

	if err != nil {
		return uuid.Nil, err
	}

	history, err := all[client.Deployment](func(limit *int, cursor *string) (*http.Response, error) {
		state := client.DeploymentStateSucceeded

		return cli.api.ListDeployments(ctx, space, &client.ListDeploymentsParams{
			Limit:         limit,
			Cursor:        cursor,
			ApplicationID: &scope,
			EnvironmentID: &stage,
			State:         &state,
		})
	})

	if err != nil {
		return uuid.Nil, err
	}

	active := target.value.ActiveReleaseID

	for _, item := range history {
		if active == nil || item.value.ReleaseID != *active {
			return item.value.ReleaseID, nil
		}
	}

	return uuid.Nil, &failure{
		Code:    "not_found",
		Message: "There is no earlier successful release. Name one with --to.",
		exit:    exitMissing,
	}
}

func (cli *console) rollback() *cobra.Command {
	var plan rollout

	cmd := leaf("rollback <application>", "Deploy an earlier release again.", 1,
		func(ctx context.Context, arguments []string) error {
			_, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			scope, stage, err := cli.pair(ctx, space, arguments[0], plan.env)

			if err != nil {
				return err
			}

			var release uuid.UUID

			if plan.release != "" {
				release, err = identifier(plan.release)
			} else {
				release, err = cli.previous(ctx, space, scope, stage)
			}

			if err != nil {
				return err
			}

			cli.note("Rolling back to release %s.", release)

			return cli.launch(ctx, space, client.DeploymentCreate{ReleaseID: release}, keyed(plan.key), plan.wait)
		})

	cmd.Flags().StringVar(&plan.env, "env", "", "environment")
	cmd.Flags().StringVar(&plan.release, "to", "", "release ID (default the previous successful one)")
	cmd.Flags().BoolVar(&plan.wait, "wait", false, "wait, and exit 7 if the deployment fails")
	cmd.Flags().StringVar(&plan.key, "idempotency-key", "", "repeat safely across invocations")

	return cmd
}

func (cli *console) restart() *cobra.Command {
	var plan rollout

	cmd := leaf("restart <application>", "Restart an application's instances a few at a time.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			scope, stage, err := cli.pair(ctx, space, arguments[0], plan.env)

			if err != nil {
				return err
			}

			key := keyed(plan.key)

			params := &client.RestartTargetParams{IdempotencyKey: &key}

			created, err := fetch[client.Deployment](api.RestartTarget(ctx, space, scope, stage, params))

			if err != nil {
				return err
			}

			if !plan.wait {
				return show(cli, deployments, created)
			}

			return cli.follow(ctx, space, created.value.ID)
		})

	cmd.Flags().StringVar(&plan.env, "env", "", "environment")
	cmd.Flags().BoolVar(&plan.wait, "wait", false, "wait, and exit 7 if the restart fails")
	cmd.Flags().StringVar(&plan.key, "idempotency-key", "", "repeat safely across invocations")

	return cmd
}

func (cli *console) deployments() *cobra.Command {
	var app, env, state string

	list := listed(cli, "list", "List deployments, newest first.", 0, deployments,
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
				params := &client.ListDeploymentsParams{
					Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage,
				}

				if state != "" {
					chosen := client.DeploymentState(state)

					params.State = &chosen
				}

				return api.ListDeployments(ctx, space, params)
			}, nil
		})

	list.Flags().StringVar(&app, "app", "", "only this application")
	list.Flags().StringVar(&env, "env", "", "only this environment")
	list.Flags().StringVar(&state, "state", "", "awaiting_approval, pending, running, succeeded, failed, or cancelled")

	send := func(
		action func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error),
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

			return action(api, ctx, space, found)
		}
	}

	get := shown(cli, "get <deployment-id>", "Show a deployment.", 1, deployments, send(
		func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error) {
			return api.GetDeployment(ctx, space, found)
		}))

	stop := send(func(api *client.Client, ctx context.Context, space, found uuid.UUID) (*http.Response, error) {
		return api.CancelDeployment(ctx, space, found)
	})

	cancel := shown(cli, "cancel <deployment-id>", "Stop a deployment from starting further work.", 1, deployments, stop)

	watch := leaf("watch <deployment-id>", "Wait for a deployment to finish.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			_, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			return cli.follow(ctx, space, found)
		})

	watch.Annotations = map[string]string{annotationWatch: "true"}

	return group("deployment", "Inspect and control deployments.",
		append(cli.approvals(), list, get, watch, cancel)...)
}
