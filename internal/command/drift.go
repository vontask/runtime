package command

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var drifts = view[client.LoopChange]{
	titles: []string{
		"ID", "PATH", "INSTANCE", "FORM", "STATE", "REASON", "POLICY", "AUTHOR", "COUNT", "LATEST", "REVISION", "MESSAGE",
	},
	row: func(item client.LoopChange) []string {
		author := string(item.Origin.Kind)

		if item.Origin.Actor != nil {
			author = item.Origin.Actor.Name
		}

		path := item.Path

		if item.Successor != nil {
			path += " -> " + item.Successor.Path
		}

		return []string{
			item.ID.String(), path, item.InstanceName, string(item.Form), string(item.State), optional(item.Reason),
			string(item.Policy.Mode) + ", " + string(item.Policy.Drift), author, number(item.Count),
			moment(item.LatestAt), optional(item.Revision), optional(item.Message),
		}
	},
	name: func(item client.LoopChange) string { return item.ID.String() },
}

var loops = view[client.LoopTarget]{
	titles: []string{
		"APPLICATION ID", "ENVIRONMENT ID", "POLICY", "APPLY", "CHANGES", "INSTANCES", "AGENTS", "SUSPENDED", "PROBLEMS",
	},
	row: func(item client.LoopTarget) []string {
		counts := []string{}

		for _, state := range slices.Sorted(maps.Keys(item.Counts)) {
			counts = append(counts, fmt.Sprintf("%d %s", item.Counts[state], state))
		}

		suspension := ""

		if item.Suspension != nil {
			suspension = item.Suspension.Message
		}

		problems := make([]string, len(item.Diagnostics))

		for index, problem := range item.Diagnostics {
			problems[index] = problem.Message
		}

		agents := fmt.Sprintf(
			"%d current, %d stale, %d missing", item.Agents.Current, item.Agents.Stale, item.Agents.Missing,
		)

		return []string{
			item.ApplicationID.String(), item.EnvironmentID.String(), string(item.Mode) + ", " + string(item.Drift),
			string(item.Apply), strings.Join(counts, ", "), number(item.Instances), agents, suspension,
			strings.Join(problems, " "),
		}
	},
	name: func(item client.LoopTarget) string {
		return item.ApplicationID.String() + " " + item.EnvironmentID.String()
	},
}

var occurrences = view[client.LoopEvent]{
	titles: []string{"AT", "STATE", "REASON", "ACTOR", "CHANGE ID", "APPLICATION ID", "ENVIRONMENT ID", "MESSAGE"},
	row: func(item client.LoopEvent) []string {
		return []string{
			moment(item.At), item.State, optional(item.Reason), item.Actor.Name, optional(item.ChangeID),
			item.ApplicationID.String(), item.EnvironmentID.String(), optional(item.Message),
		}
	},
	name: func(item client.LoopEvent) string { return item.ID.String() },
}

func (cli *console) loops() *cobra.Command {
	show := shown(cli, "show <change-id>", "Show a live change. Use -o json for its content and override.", 1, drifts,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetLoopChange(ctx, space, found)
		})

	return group("loop", "Review live changes to managed files, and what became of them.",
		cli.liveChanges(), show, cli.decideChanges(), cli.changeCredentials(), cli.decideCredentials(), cli.loopTargets(),
		cli.releaseTargets(), cli.loopEvents())
}

// area holds the flags that limit a listing to a part of the workspace.
type area struct {
	scope, group, env string
}

func (area *area) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&area.scope, "scope", "", "only beneath this group or application")
	flags.StringVar(&area.group, "group", "", "also what this group includes")
	flags.StringVar(&area.env, "env", "", "only this environment")
}

func (cli *console) within(ctx context.Context, space uuid.UUID, area area) (scope, group, stage *uuid.UUID, err error) {
	scope, stage, err = cli.filters(ctx, space, area.scope, area.env)

	if err != nil || area.group == "" {
		return scope, nil, stage, err
	}

	found, err := cli.scope(ctx, space, area.group)

	return scope, &found, stage, err
}

func (cli *console) liveChanges() *cobra.Command {
	var area area
	var states []string
	var instance, path string
	var open bool
	var cmd *cobra.Command

	cmd = listed(cli, "changes", "List live changes, latest first.", 0, drifts,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListLoopChangesParams{
				Path: changed(cmd, "path", &path), Open: changed(cmd, "open", &open),
			}

			params.ScopeID, params.GroupID, params.EnvironmentID, err = cli.within(ctx, space, area)

			if err != nil {
				return nil, err
			}

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			if len(states) > 0 {
				chosen := make([]client.LoopState, len(states))

				for index, state := range states {
					chosen[index] = client.LoopState(state)
				}

				params.State = &chosen
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListLoopChanges(ctx, space, &params)
			}, nil
		})

	area.bind(cmd)

	cmd.Flags().StringSliceVar(&states, "state", nil, "only these states, such as held or conflict, repeatable")
	cmd.Flags().StringVar(&instance, "instance", "", "only this instance")
	cmd.Flags().StringVar(&path, "path", "", "only paths that contain this text")
	cmd.Flags().BoolVar(&open, "open", false, "only changes that nobody and nothing has decided yet")

	return cmd
}

func (cli *console) decideChanges() *cobra.Command {
	var action, reason string

	cmd := leaf("decide <change-id>...", "Decide what happens to live changes.", 1,
		func(ctx context.Context, arguments []string) error {
			if action == "" || reason == "" {
				return usage("--action and --reason are required.")
			}

			body := client.LoopDecision{Action: client.LoopDecisionAction(action), Reason: reason}

			for _, argument := range arguments {
				found, err := identifier(argument)

				if err != nil {
					return err
				}

				body.ChangeIds = append(body.ChangeIds, found)
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			result, err := fetch[client.LoopDecisionResult](api.DecideLoopChanges(ctx, space, body))

			if err != nil {
				return err
			}

			rows := make([][]string, len(result.value.Items))
			refused := 0

			for index, item := range result.value.Items {
				rows[index] = []string{
					item.ChangeID.String(), answer(item.Accepted), optional(item.State), optional(item.Code),
					optional(item.Revision), optional(item.ProposalID), optional(item.Message),
				}

				if !item.Accepted {
					refused++
				}
			}

			titles := []string{"CHANGE ID", "ACCEPTED", "STATE", "CODE", "REVISION", "PROPOSAL ID", "MESSAGE"}

			return cli.outcomes(result.raw, titles, rows, refused)
		})

	cmd.Args = acceptMore(1)

	cmd.Flags().StringVar(&action, "action", "", "publish, propose, restore, keep, or retry")
	cmd.Flags().StringVar(&reason, "reason", "", "why, for the audit log")

	return cmd
}

// outcomes prints one row for each part of a request and fails if any was refused.
func (cli *console) outcomes(raw []byte, titles []string, rows [][]string, refused int) error {
	done, err := cli.structured(raw)

	switch {
	case err != nil:
		return err
	case done:
	case cli.flags.format == formatName:
		for _, row := range rows {
			fmt.Fprintln(cli.streams.Output, printable(row[0]))
		}
	default:
		if err := cli.table(cli.streams.Output, titles, rows); err != nil {
			return err
		}
	}

	if refused == 0 {
		return nil
	}

	return &failure{
		Code: "partly_refused", Message: fmt.Sprintf("%d of %d were refused.", refused, len(rows)), exit: exitFailed,
	}
}

func (cli *console) loopTargets() *cobra.Command {
	var area area
	var suspended bool
	var cmd *cobra.Command

	cmd = listed(cli, "targets", "Summarise live changes for each application and environment.", 0, loops,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListLoopTargetsParams{Suspended: changed(cmd, "suspended", &suspended)}

			params.ScopeID, params.GroupID, params.EnvironmentID, err = cli.within(ctx, space, area)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListLoopTargets(ctx, space, &params)
			}, nil
		})

	area.bind(cmd)

	cmd.Flags().BoolVar(&suspended, "suspended", false, "only suspended ones, or with =false only the others")

	return cmd
}

func (cli *console) releaseTargets() *cobra.Command {
	var env, reason string
	var once bool

	cmd := leaf("release <application>...", "End the suspension of applications in one environment.", 1,
		func(ctx context.Context, arguments []string) error {
			if env == "" || reason == "" {
				return usage("--env and --reason are required.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.LoopRelease{Once: once, Reason: reason}

			for _, argument := range arguments {
				scope, stage, err := cli.pair(ctx, space, argument, env)

				if err != nil {
					return err
				}

				body.Targets = append(body.Targets, client.LoopTargetReference{ApplicationID: scope, EnvironmentID: stage})
			}

			result, err := fetch[client.LoopReleaseResult](api.ReleaseLoop(ctx, space, body))

			if err != nil {
				return err
			}

			rows := make([][]string, len(result.value.Items))
			refused := 0

			for index, item := range result.value.Items {
				rows[index] = []string{
					item.ApplicationID.String(), item.EnvironmentID.String(), answer(item.Accepted), optional(item.Code),
					optional(item.Message),
				}

				if !item.Accepted {
					refused++
				}
			}

			titles := []string{"APPLICATION ID", "ENVIRONMENT ID", "RELEASED", "CODE", "MESSAGE"}

			return cli.outcomes(result.raw, titles, rows, refused)
		})

	cmd.Args = acceptMore(1)

	cmd.Flags().StringVar(&env, "env", "", "environment of the applications")
	cmd.Flags().StringVar(&reason, "reason", "", "why the files are in order, for the audit log")
	cmd.Flags().BoolVar(&once, "once", false, "suspend again when the damage is reported again")

	return cmd
}

func (cli *console) loopEvents() *cobra.Command {
	var change, app, env string

	cmd := listed(cli, "events", "List what Runtime and people decided about live changes, latest first.", 0, occurrences,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListLoopEventsParams{}

			params.ApplicationID, params.EnvironmentID, err = cli.filters(ctx, space, app, env)

			if err != nil {
				return nil, err
			}

			if change != "" {
				found, err := identifier(change)

				if err != nil {
					return nil, err
				}

				params.ChangeID = &found
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListLoopEvents(ctx, space, &params)
			}, nil
		})

	cmd.Flags().StringVar(&change, "change", "", "only this change, by ID")
	cmd.Flags().StringVar(&app, "app", "", "only this application")
	cmd.Flags().StringVar(&env, "env", "", "only this environment")

	return cmd
}
