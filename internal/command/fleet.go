package command

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// batchLimit is how many instances the server accepts in one command.
const batchLimit = 100

var instances = view[client.Instance]{
	titles: []string{"NAME", "ID", "STATE", "READY", "DESIRED", "AGENT ID", "NOTE"},
	row: func(item client.Instance) []string {
		desired := "stopped"

		if item.Desired.Removed {
			desired = "removed"
		} else if item.Desired.Running {
			desired = "running"
		}

		return []string{
			item.Name, item.ID.String(), string(item.Observed.State), fmt.Sprint(item.Observed.Ready), desired,
			optional(item.AgentID), explainInstance(item),
		}
	},
	name: func(item client.Instance) string { return item.ID.String() },
}

// explainInstance says why the instance needs attention although nothing about it failed.
func explainInstance(item client.Instance) string {
	var notes []string

	if found := item.Deviation; found != nil {
		notes = append(notes, fmt.Sprintf("operation %s ended as %s, but its agent finished it without contact",
			found.OperationID, found.State))
	}

	if found := item.Unenforced; found != nil {
		notes = append(notes, fmt.Sprintf("policy asks for %s, but %s lacks %s", found.Action, found.Provider,
			strings.Join(found.Missing, ", ")))
	}

	if found := item.ServerUUID; found.Pending {
		notes = append(notes, fmt.Sprintf("the server UUID %s takes effect with the next deployment", found.Value))
	} else if found.Chosen {
		notes = append(notes, fmt.Sprintf("its server UUID is %s", found.Value))
	}

	return strings.Join(notes, "; ")
}

// explainAttempts says what agents recorded about attempts whose lease ran out.
func explainAttempts(item client.Operation) string {
	if item.Attempts == nil {
		return ""
	}

	var notes []string

	for _, attempt := range *item.Attempts {
		if attempt.Evidence == nil {
			continue
		}

		outcome := string(attempt.Evidence.Phase)

		if attempt.Evidence.Status != nil {
			outcome = string(*attempt.Evidence.Status)
		}

		notes = append(notes, fmt.Sprintf("attempt %d: %s", attempt.Attempt, outcome))
	}

	return strings.Join(notes, "; ")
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
	titles: []string{"ID", "EXPIRES", "SERVER URL", "TOKEN"},
	row: func(item client.EnrolmentCreated) []string {
		return []string{item.Enrolment.ID.String(), moment(item.Enrolment.ExpiresAt), item.ServerURL, item.Token}
	},
	name: func(item client.EnrolmentCreated) string { return item.Token },
}

var operations = view[client.Operation]{
	titles: []string{"ID", "KIND", "STATE", "INSTANCE ID", "ATTEMPT", "CODE", "MESSAGE", "AGENT EVIDENCE"},
	row: func(item client.Operation) []string {
		return []string{
			item.ID.String(), string(item.Kind), string(item.State), item.InstanceID.String(), number(item.Attempt),
			optional(item.Code), optional(item.Message), explainAttempts(item),
		}
	},
	name: func(item client.Operation) string { return item.ID.String() },
}

var operationDetail = view[client.Operation]{
	titles: []string{"ID", "KIND", "STATE", "INSTANCE ID", "ATTEMPT", "CODE", "MESSAGE", "AGENT EVIDENCE", "TAKEN VOLUMES"},
	row: func(item client.Operation) []string {
		return append(operations.row(item), describeTakenVolumes(item.TakenVolumes))
	},
	name: operations.name,
}

func describeTakenVolumes(taken *[]client.TakenVolume) string {
	if taken == nil || len(*taken) == 0 {
		return ""
	}

	entries := make([]string, len(*taken))

	for index, item := range *taken {
		source := "source unavailable"

		if item.Source != nil {
			name := optional(item.Source.InstanceName)
			if name == "" {
				name = item.Source.InstanceID.String()
			}

			source = fmt.Sprintf("%s (agent %s, placement %d", name, item.Source.AgentID.String(),
				item.Source.Placement)

			if item.Source.Provider != nil {
				source += ", " + *item.Source.Provider
			}

			source += ")"
		}

		entry := fmt.Sprintf("%s from %s of %s: %s, captured %s", item.Volume, item.SourceVolume, source,
			item.Verification, moment(item.CapturedAt))

		if item.VerifiedAt != nil {
			entry += ", verified " + moment(*item.VerifiedAt)
		}

		entries[index] = entry
	}

	return strings.Join(entries, "; ")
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

	get := shown(cli, "get <instance>", "Show an instance's configured and running state.", 1, instances,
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

	control := func(
		verb client.InstanceCommandAction,
		short string,
		selected func() (*client.HookSelection, error),
	) *cobra.Command {
		cmd := leaf(string(verb)+" <instance>...", short, 1, func(ctx context.Context, arguments []string) error {
			hooks, err := selected()

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			if len(arguments) > 1 {
				chosen := make([]uuid.UUID, len(arguments))

				for index, reference := range arguments {
					if chosen[index], err = cli.instance(ctx, space, reference, app, env); err != nil {
						return err
					}
				}

				body := client.InstanceBatch{Action: client.InstanceBatchAction(verb), Hooks: hooks, InstanceIds: chosen}

				return cli.batch(ctx, space, body, keyed(key), wait)
			}

			found, err := cli.instance(ctx, space, arguments[0], app, env)

			if err != nil {
				return err
			}

			token := keyed(key)

			params := &client.CommandInstanceParams{IdempotencyKey: &token}

			body := client.InstanceCommand{Action: verb, Hooks: hooks}

			queued, err := fetch[client.Operation](api.CommandInstance(ctx, space, found, params, body))

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, operations, queued)
			}

			return cli.watch(ctx, space, queued.value.ID)
		})

		cmd.Args = func(cmd *cobra.Command, arguments []string) error {
			if len(arguments) == 0 || len(arguments) > batchLimit {
				return usage(fmt.Sprintf("usage: %s, with at most %d instances", cmd.UseLine(), batchLimit))
			}

			return nil
		}

		cmd.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 if an operation fails")
		cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

		return cmd
	}

	unselected := func() (*client.HookSelection, error) { return nil, nil }

	start := control(client.InstanceCommandActionStart, "Start one or more instances.", unselected)
	stop := control(client.InstanceCommandActionStop, "Stop one or more instances.", unselected)
	restart := control(
		client.InstanceCommandActionRestart, "Restart one or more instances at once, whatever that leaves available.",
		unselected,
	)

	reinstall := control(
		client.InstanceCommandActionReinstall, "Run the installation procedure again and replace what it produced.",
		unselected,
	)

	var chosen choosing

	reload := control(
		client.InstanceCommandActionRunHooks,
		"Run change hooks, by default the pending ones. Nothing is restarted and no file changes.", chosen.selection,
	)

	chosen.bind(reload)

	crashed := cli.crashList(&app, &env)

	label := cli.labelling(&app, &env)
	identify := cli.identifying(&app, &env)
	metrics := cli.instanceMetrics(&app, &env)
	guarded := cli.instanceProtection(&app, &env)
	used := cli.instanceUsage(&app, &env)

	for _, cmd := range []*cobra.Command{
		list, get, label, identify, start, stop, restart, reinstall, reload, crashed, metrics, guarded, used,
	} {
		cmd.Flags().StringVar(&app, "app", "", "only instances of this application")
		cmd.Flags().StringVar(&env, "env", "", "only instances in this environment")
	}

	return group("instance", "Inspect and control instances.", list, get, label, identify, start, stop, restart,
		reinstall, reload, crashed, metrics, guarded, used)
}

func (cli *console) identifying(app, env *string) *cobra.Command {
	cmd := shown(cli, "server-uuid <instance> <uuid>", "Change the server UUID that the application of an instance sees.", 2,
		instances, func(ctx context.Context, arguments []string) (*http.Response, error) {
			var body client.InstanceServerUUIDPut

			if arguments[1] != "" {
				chosen, err := uuid.Parse(arguments[1])

				if err != nil {
					return nil, usage(`Write the server UUID in full, or "" for the instance's own ID.`)
				}

				body.ServerUUID = &chosen
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return nil, err
			}

			return api.SetInstanceServerUUID(ctx, space, found, body)
		})

	cmd.Long = "Change the server UUID that the application of an instance sees in P_SERVER_UUID.\n\n" +
		"The value \"\" returns to the instance's own ID. The application receives the change with its next deployment."

	return cmd
}

func (cli *console) labelling(app, env *string) *cobra.Command {
	return shown(cli, "label <instance> <labels>", "Replace the labels of an instance, which rules of groups match.", 2,
		instances, func(ctx context.Context, arguments []string) (*http.Response, error) {
			labels := map[string]string{}

			if arguments[1] != "" {
				for part := range strings.SplitSeq(arguments[1], ",") {
					name, value, ok := strings.Cut(part, "=")

					if !ok || name == "" {
						return nil, usage(`Write labels as name=value, separated by commas, or "" for none.`)
					}

					labels[name] = value
				}
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			found, err := cli.instance(ctx, space, arguments[0], *app, *env)

			if err != nil {
				return nil, err
			}

			return api.SetInstanceLabels(ctx, space, found, client.InstanceLabels{Labels: labels})
		})
}

// batch commands several instances, prints one row for each, and fails if any was refused or did not succeed.
func (cli *console) batch(
	ctx context.Context,
	space uuid.UUID,
	body client.InstanceBatch,
	key string,
	wait bool,
) error {
	slices.SortFunc(body.InstanceIds, func(first uuid.UUID, second uuid.UUID) int {
		return bytes.Compare(first[:], second[:])
	})

	params := &client.CommandInstancesParams{IdempotencyKey: &key}
	body.InstanceIds = slices.Compact(body.InstanceIds)

	result, err := fetch[client.InstanceBatchResult](cli.api.CommandInstances(ctx, space, params, body))

	if err != nil {
		return err
	}

	items := result.value.Items

	if wait {
		for index := range items {
			if err := cli.settle(ctx, space, &items[index]); err != nil {
				return err
			}
		}

		if result.raw, err = json.Marshal(result.value); err != nil {
			return fmt.Errorf("encode the result: %w", err)
		}
	}

	failed := 0

	var rows [][]string

	for _, item := range items {
		row := []string{item.InstanceID.String(), "", "refused", "", ""}

		switch {
		case item.Error != nil:
			failed++

			row[3], row[4] = item.Error.Code, item.Error.Message
		case item.Operation != nil:
			operation := item.Operation

			row[1], row[2] = operation.ID.String(), string(operation.State)
			row[3], row[4] = optional(operation.Code), optional(operation.Message)

			if wait && operation.State != client.OperationStateSucceeded {
				failed++
			}
		}

		rows = append(rows, row)
	}

	done, err := cli.structured(result.raw)

	switch {
	case err != nil:
		return err
	case done:
	case cli.flags.format == formatName:
		for _, row := range rows {
			fmt.Fprintln(cli.streams.Output, cmp.Or(row[1], row[0]))
		}
	default:
		titles := []string{"INSTANCE ID", "OPERATION ID", "STATE", "CODE", "MESSAGE"}

		if err := cli.table(cli.streams.Output, titles, rows); err != nil {
			return err
		}
	}

	if failed == 0 {
		return nil
	}

	message := fmt.Sprintf("%d of %d instances did not %s.", failed, len(items), body.Action)

	return &failure{Code: "operation_failed", Message: message, exit: exitFailed}
}

// settle waits for the operation of one batch member, if it has one, and keeps its last state.
func (cli *console) settle(ctx context.Context, space uuid.UUID, item *client.InstanceOutcome) error {
	if item.Operation == nil {
		return nil
	}

	return cli.poll(ctx, func() error {
		current, err := fetch[client.Operation](cli.api.GetOperation(ctx, space, item.Operation.ID))

		if err != nil {
			return err
		}

		*item.Operation = current.value

		switch current.value.State {
		case client.OperationStateQueued, client.OperationStateLeased:
			return errUnfinished
		default:
			return nil
		}
	})
}

func (cli *console) agents() *cobra.Command {
	var name string
	var revoked, cordon, uncordon bool

	list := listed(cli, "list", "List machines.", 0, agents, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			return api.ListAgents(ctx, space, &client.ListAgentsParams{Limit: limit, Cursor: cursor, Revoked: &revoked})
		}, nil
	})

	list.Flags().BoolVar(&revoked, "revoked", false, "include revoked machines")

	// named resolves the agent argument shared by the commands that act on one agent.
	named := func(ctx context.Context, reference string) (*client.Client, uuid.UUID, uuid.UUID, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, uuid.Nil, uuid.Nil, err
		}

		found, err := cli.agent(ctx, space, reference)

		return api, space, found, err
	}

	get := shown(cli, "get <agent>", "Show a machine.", 1, agents,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetAgent(ctx, space, found)
		})

	var update *cobra.Command

	update = shown(cli, "update <agent>", "Rename a machine or pause new instances on it.", 1, agents,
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
	update.Flags().BoolVar(&cordon, "cordon", false, "pause new instances on this machine")
	update.Flags().BoolVar(&uncordon, "uncordon", false, "resume new instances on this machine")

	revoke := removal("revoke <agent>", "Revoke a machine's credential. Its applications keep running.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.RevokeAgent(ctx, space, found)
		})

	used := shown(cli, "usage <agent>", "Show what this machine uses now.", 1, usageShape,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := named(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetAgentUsage(ctx, space, found)
		})

	return group("agent", "Manage machines.", list, get, update, revoke, used)
}

func (cli *console) enrolments() *cobra.Command {
	var name string
	var minutes int

	list := listed(cli, "list", "List unused setup tokens.", 0, enrolments,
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

	create = shown(cli, "create", "Create a single-use setup token for a machine.", 0, enrolled,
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

	create.Flags().StringVar(&name, "name", "", "name for the machine")
	create.Flags().IntVar(&minutes, "lifetime-minutes", 60, "how long the token stays valid")

	revoke := removal("revoke <enrolment-id>", "Revoke an unused setup token.", 1,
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

	return group("enrolment", "Manage setup tokens.", list, create, revoke)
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

	get := shown(cli, "get <operation-id>", "Show an operation and its history.", 1, operationDetail,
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
	return leaf("capacity", "Show machine capacity and instances that cannot be placed.", 0,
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
					item.Name, string(item.State), fmt.Sprint(item.Cordoned), number(item.Instances),
					optional(item.Available.MemoryBytes), optional(item.Available.CPUMillis),
					optional(item.FreeInstances), measured(item.Usage.CPUMillis), measured(item.Usage.MemoryBytes),
				})
			}

			if cli.flags.format == formatName {
				return nil
			}

			titles := []string{
				"AGENT", "STATE", "CORDONED", "INSTANCES", "FREE BYTES", "FREE MILLICPUS", "FREE INSTANCES",
				"USED MILLICPUS", "USED BYTES",
			}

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
					demand.ApplicationID.String(), number(demand.Instances), string(demand.Cause),
					elapsed(&demand.WaitingSince), strings.Join(reasons, "; "),
				})
			}

			if len(waiting) == 0 {
				return nil
			}

			fmt.Fprintln(cli.streams.Output)

			titles = []string{"UNPLACED APPLICATION ID", "INSTANCES", "CAUSE", "WAITING", "REASONS"}

			return cli.table(cli.streams.Output, titles, waiting)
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
