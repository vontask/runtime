package command

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var instances = view[client.Instance]{
	titles: []string{"NAME", "ID", "STATE", "READY", "DESIRED", "AGENT ID"},
	row: func(item client.Instance) []string {
		desired := "stopped"

		if item.Desired.Removed {
			desired = "removed"
		} else if item.Desired.Running {
			desired = "running"
		}

		return []string{
			item.Name, item.ID.String(), string(item.Observed.State), fmt.Sprint(item.Observed.Ready), desired,
			optional(item.AgentID),
		}
	},
	name: func(item client.Instance) string { return item.ID.String() },
}

var agents = view[client.Agent]{
	titles: []string{"NAME", "ID", "STATE", "CORDONED", "PLATFORM", "BUILD"},
	row: func(item client.Agent) []string {
		return []string{
			item.Name, item.ID.String(), string(item.State), fmt.Sprint(item.Cordoned), optional(item.Platform),
			optional(item.Build),
		}
	},
	name: func(item client.Agent) string { return item.ID.String() },
}

var enrolments = view[client.Enrolment]{
	titles: []string{"ID", "NAME", "EXPIRES"},
	row: func(item client.Enrolment) []string {
		return []string{item.ID.String(), optional(item.Name), moment(item.ExpiresAt)}
	},
	name: func(item client.Enrolment) string { return item.ID.String() },
}

// enrolled prints a new enrolment token. Its value is the name so that scripts can capture it.
var enrolled = view[client.EnrolmentCreated]{
	titles: []string{"ID", "EXPIRES", "TOKEN"},
	row: func(item client.EnrolmentCreated) []string {
		return []string{item.Enrolment.ID.String(), moment(item.Enrolment.ExpiresAt), item.Token}
	},
	name: func(item client.EnrolmentCreated) string { return item.Token },
}

var operations = view[client.Operation]{
	titles: []string{"ID", "KIND", "STATE", "INSTANCE ID", "ATTEMPT", "CODE", "MESSAGE"},
	row: func(item client.Operation) []string {
		return []string{
			item.ID.String(), string(item.Kind), string(item.State), item.InstanceID.String(), number(item.Attempt),
			optional(item.Code), optional(item.Message),
		}
	},
	name: func(item client.Operation) string { return item.ID.String() },
}

func (cli *console) instance(ctx context.Context, space uuid.UUID, reference, app, env string) (uuid.UUID, error) {
	scope, stage, err := cli.filters(ctx, space, app, env)

	if err != nil {
		return uuid.Nil, err
	}

	return lookup("instance", reference, func(limit *int, cursor *string) (*http.Response, error) {
		params := &client.ListInstancesParams{Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage}

		return cli.api.ListInstances(ctx, space, params)
	},
		func(item client.Instance) uuid.UUID { return item.ID },
		func(item client.Instance) string { return item.Name })
}

func (cli *console) agent(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error) {
	return lookup("agent", reference, func(limit *int, cursor *string) (*http.Response, error) {
		return cli.api.ListAgents(ctx, space, &client.ListAgentsParams{Limit: limit, Cursor: cursor})
	},
		func(item client.Agent) uuid.UUID { return item.ID },
		func(item client.Agent) string { return item.Name })
}

func (cli *console) instances() *cobra.Command {
	var app, env, agent, key string
	var wait bool

	list := listed(cli, "list", "List instances.", 0, instances, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		scope, stage, err := cli.filters(ctx, space, app, env)

		if err != nil {
			return nil, err
		}

		var machine *uuid.UUID

		if agent != "" {
			found, err := cli.agent(ctx, space, agent)

			if err != nil {
				return nil, err
			}

			machine = &found
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListInstances(ctx, space, &client.ListInstancesParams{
				Limit: limit, Cursor: cursor, ApplicationID: scope, EnvironmentID: stage, AgentID: machine,
			})
		}, nil
	})

	list.Flags().StringVar(&agent, "agent", "", "only instances on this agent")

	get := shown(cli, "get <instance>", "Show an instance's desired and observed state.", 1, instances,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.instance(ctx, space, arguments[0], app, env)

			if err != nil {
				return nil, err
			}

			return api.GetInstance(ctx, space, found)
		})

	control := func(verb client.InstanceCommandAction, short string) *cobra.Command {
		cmd := leaf(string(verb)+" <instance>", short, 1, func(ctx context.Context, arguments []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			found, err := cli.instance(ctx, space, arguments[0], app, env)

			if err != nil {
				return err
			}

			token := keyed(key)

			params := &client.CommandInstanceParams{IdempotencyKey: &token}

			body := client.InstanceCommand{Action: verb}

			queued, err := fetch[client.Operation](api.CommandInstance(ctx, space, found, params, body))

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, operations, queued)
			}

			return cli.watch(ctx, space, queued.value.ID)
		})

		cmd.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 if the operation fails")
		cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

		return cmd
	}

	start := control(client.InstanceCommandActionStart, "Start an instance.")
	stop := control(client.InstanceCommandActionStop, "Stop an instance.")
	restart := control(client.InstanceCommandActionRestart, "Restart an instance.")

	for _, cmd := range []*cobra.Command{list, get, start, stop, restart} {
		cmd.Flags().StringVar(&app, "app", "", "only instances of this application")
		cmd.Flags().StringVar(&env, "env", "", "only instances in this environment")
	}

	return group("instance", "Inspect and control instances.", list, get, start, stop, restart)
}

func (cli *console) agents() *cobra.Command {
	var name string
	var revoked, cordon, uncordon bool

	list := listed(cli, "list", "List agents.", 0, agents, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListAgents(ctx, space, &client.ListAgentsParams{Limit: limit, Cursor: cursor, Revoked: &revoked})
		}, nil
	})

	list.Flags().BoolVar(&revoked, "revoked", false, "include revoked agents")

	// named resolves the agent argument shared by the commands that act on one agent.
	named := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.agent(ctx, space, reference)

		return api, space, found, err
	}

	get := shown(cli, "get <agent>", "Show an agent.", 1, agents,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetAgent(ctx, space, found)
		})

	var update *cobra.Command

	update = shown(cli, "update <agent>", "Rename or cordon an agent.", 1, agents,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if cordon && uncordon {
				return nil, usage("--cordon and --uncordon cannot be combined")
			}

			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			body := client.AgentUpdate{Name: changed(update, "name", &name)}

			if cordon || uncordon {
				body.Cordoned = &cordon
			}

			return api.UpdateAgent(ctx, space, found, body)
		})

	update.Flags().StringVar(&name, "name", "", "new name")
	update.Flags().BoolVar(&cordon, "cordon", false, "keep new instances off this agent")
	update.Flags().BoolVar(&uncordon, "uncordon", false, "allow new instances again")

	revoke := removal("revoke <agent>", "Revoke an agent's credential. Its applications keep running.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RevokeAgent(ctx, space, found)
		})

	return group("agent", "Manage agents.", list, get, update, revoke)
}

func (cli *console) enrolments() *cobra.Command {
	var name string
	var minutes int

	list := listed(cli, "list", "List unused enrolment tokens.", 0, enrolments,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListEnrolments(ctx, space, &client.ListEnrolmentsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	var create *cobra.Command

	create = shown(cli, "create", "Create a single-use agent enrolment token.", 0, enrolled,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.CreateEnrolment(ctx, space, client.EnrolmentCreate{
				Name:            changed(create, "name", &name),
				LifetimeMinutes: changed(create, "lifetime-minutes", &minutes),
			})
		})

	create.Flags().StringVar(&name, "name", "", "name for the agent")
	create.Flags().IntVar(&minutes, "lifetime-minutes", 60, "how long the token stays valid")

	revoke := removal("revoke <enrolment-id>", "Revoke an unused enrolment token.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.RevokeEnrolment(ctx, space, found)
		})

	return group("enrolment", "Manage agent enrolment.", list, create, revoke)
}

func (cli *console) operations() *cobra.Command {
	var app, env, agent, instance, deployment, state string

	list := listed(cli, "list", "List operations, newest first.", 0, operations,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			var params client.ListOperationsParams

			if params.ApplicationID, params.EnvironmentID, err = cli.filters(ctx, space, app, env); err != nil {
				return nil, err
			}

			if agent != "" {
				found, err := cli.agent(ctx, space, agent)

				if err != nil {
					return nil, err
				}

				params.AgentID = &found
			}

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, app, env)

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			if deployment != "" {
				found, err := identifier(deployment)

				if err != nil {
					return nil, err
				}

				params.DeploymentID = &found
			}

			if state != "" {
				chosen := client.OperationState(state)

				params.State = &chosen
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params

				page.Limit, page.Cursor = limit, cursor

				return api.ListOperations(ctx, space, &page)
			}, nil
		})

	flags := list.Flags()

	flags.StringVar(&app, "app", "", "only this application")
	flags.StringVar(&env, "env", "", "only this environment")
	flags.StringVar(&agent, "agent", "", "only this agent")
	flags.StringVar(&instance, "instance", "", "only this instance")
	flags.StringVar(&deployment, "deployment", "", "only this deployment ID")
	flags.StringVar(&state, "state", "", "queued, leased, succeeded, failed, or cancelled")

	get := shown(cli, "get <operation-id>", "Show an operation and its history.", 1, operations,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetOperation(ctx, space, found)
		})

	watch := leaf("watch <operation-id>", "Follow an operation until it finishes.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			_, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			return cli.watch(ctx, space, found)
		})

	watch.Annotations = map[string]string{annotationWatch: "true"}

	return group("operation", "Inspect operations.", list, get, watch)
}

func (cli *console) capacity() *cobra.Command {
	return leaf("capacity", "Show agent capacity and instances that cannot be placed.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			result, err := fetch[client.Capacity](api.GetCapacity(ctx, space))

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			var rows [][]string

			for _, item := range result.value.Agents {
				if cli.flags.format == formatName {
					fmt.Fprintln(cli.streams.Output, item.AgentID)
				}

				rows = append(rows, []string{
					item.Name, fmt.Sprint(item.Fresh), fmt.Sprint(item.Cordoned),
					optional(item.Available.MemoryBytes), optional(item.Available.CPUMillis),
					optional(item.FreeInstances),
				})
			}

			if cli.flags.format == formatName {
				return nil
			}

			titles := []string{"AGENT", "FRESH", "CORDONED", "FREE BYTES", "FREE MILLICPUS", "FREE INSTANCES"}

			if err := cli.table(cli.streams.Output, titles, rows); err != nil {
				return err
			}

			var waiting [][]string

			for _, demand := range result.value.Unsatisfied {
				reasons := make([]string, len(demand.Reasons))

				for index, reason := range demand.Reasons {
					reasons[index] = reason.Message
				}

				waiting = append(waiting, []string{
					demand.ApplicationID.String(), number(demand.Instances), strings.Join(reasons, "; "),
				})
			}

			if len(waiting) == 0 {
				return nil
			}

			fmt.Fprintln(cli.streams.Output)

			return cli.table(cli.streams.Output, []string{"UNPLACED APPLICATION ID", "INSTANCES", "REASONS"}, waiting)
		})
}

func (cli *console) events() *cobra.Command {
	var since string

	cmd := leaf("events", "Stream changes until interrupted.", 0, func(ctx context.Context, _ []string) error {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		var params client.StreamEventsParams

		if since != "" {
			params.LastEventID = &since
		}

		response, err := api.StreamEvents(ctx, space, &params)

		if err != nil {
			return err
		}

		if response.StatusCode != http.StatusOK {
			return discard(response, nil)
		}

		defer response.Body.Close()

		scanner := bufio.NewScanner(response.Body)

		scanner.Buffer(nil, 1<<20)

		for scanner.Scan() {
			data, found := strings.CutPrefix(scanner.Text(), "data:")

			if !found {
				continue
			}

			if err := cli.event([]byte(strings.TrimSpace(data))); err != nil {
				return err
			}
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		return &failure{Code: "unavailable", Message: "The event stream ended.", exit: exitUnavailable}
	})

	cmd.Flags().StringVar(&since, "since", "", "resume after this event ID")

	cmd.Annotations = map[string]string{annotationStream: "true"}

	return cmd
}

// event writes one stream message. JSON output is one object per line.
func (cli *console) event(data []byte) error {
	var value client.Event

	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("decode an event: %w", err)
	}

	switch cli.flags.format {
	case formatJSON:
		_, err := fmt.Fprintln(cli.streams.Output, string(data))

		return err
	case formatYAML:
		fmt.Fprintln(cli.streams.Output, "---")

		_, err := cli.structured(data)

		return err
	case formatName:
		_, err := fmt.Fprintln(cli.streams.Output, optional(value.ResourceID))

		return err
	default:
		line := moment(value.At) + " " + value.Type + " " + optional(value.ResourceID)

		_, err := fmt.Fprintln(cli.streams.Output, printable(line))

		return err
	}
}
