package command

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var fileJobs = view[client.FileJob]{
	titles: []string{"ID", "ACTION", "STATE", "PROGRESS", "PATHS", "RESULT", "CODE", "AUTHOR", "CREATED"},
	row: func(item client.FileJob) []string {
		paths := optional(item.Path)

		if item.Paths != nil {
			paths = strings.Join(*item.Paths, ", ")
		}

		if item.Source != nil {
			paths = *item.Source
		}

		state := string(item.State)

		if item.Partial {
			state += " (partial)"
		}

		return []string{
			item.ID.String(), string(item.Action), state, progressOf(item), paths, optional(item.Result),
			optional(item.Code), item.Author.Name, moment(item.CreatedAt),
		}
	},
	name: func(item client.FileJob) string { return item.ID.String() },
}

// progressOf says what the current phase has processed.
func progressOf(job client.FileJob) string {
	items, size := number(job.Items), fmt.Sprintf("%.1f", mebibytes(job.Bytes))

	if job.TotalItems != nil {
		items += " of " + number(*job.TotalItems)
	}

	if job.TotalBytes != nil {
		size += fmt.Sprintf(" of %.1f", mebibytes(*job.TotalBytes))
	}

	return items + " items, " + size + " MiB"
}

func mebibytes(size int64) float64 {
	return float64(size) / (1 << 20)
}

// labour builds a command that starts a file job and waits for it.
func (cli *console) labour(
	use string,
	short string,
	count int,
	find located,
	volume *string,
	compose func(arguments []string) client.FileJobCreate,
) *cobra.Command {
	var key string
	var detach bool

	cmd := leaf(use, short, count, func(ctx context.Context, arguments []string) error {
		api, space, found, err := find(ctx, arguments[0])

		if err != nil {
			return err
		}

		token := keyed(key)
		params := &client.StartFileJobParams{Volume: volume, IdempotencyKey: &token}

		started, err := fetch[client.FileJob](api.StartFileJob(ctx, space, found, params, compose(arguments)))

		if err != nil {
			return err
		}

		if detach {
			return show(cli, fileJobs, started)
		}

		return cli.followJob(ctx, space, started)
	})

	cmd.Annotations = map[string]string{annotationWatch: "true"}

	cmd.Flags().BoolVar(&detach, "detach", false, "return as soon as the job has started")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	return cmd
}

// followJob waits for a file job, prints it, and fails unless it succeeded. An interrupted wait leaves the job alone.
func (cli *console) followJob(ctx context.Context, space uuid.UUID, last record[client.FileJob]) error {
	var phase string
	var reported time.Time

	id := last.value.ID
	first := true

	err := cli.poll(ctx, func() error {
		// The answer to the start may be the end already.
		if !first {
			current, err := fetch[client.FileJob](cli.api.GetFileJob(ctx, space, id))

			if err != nil {
				return err
			}

			last = current
		}

		first = false

		if last.value.FinishedAt != nil {
			return nil
		}

		current := string(last.value.State)

		if last.value.Phase != nil {
			current = string(*last.value.Phase)
		}

		if !last.value.Connected {
			current += ", waiting for the agent"
		}

		if current != phase || time.Since(reported) >= progressInterval {
			cli.note("File job %s: %s, %s.", id, current, progressOf(last.value))

			phase = current
			reported = time.Now()
		}

		return errUnfinished
	})

	if err != nil {
		if ctx.Err() != nil {
			cli.note("File job %s goes on without this command.", id)
			cli.note("Wait again with: runtime file job wait %s", id)
			cli.note("Stop it with: runtime file job cancel %s", id)
		}

		return err
	}

	if err := show(cli, fileJobs, last); err != nil {
		return err
	}

	if last.value.State == client.FileJobSucceeded {
		return nil
	}

	message := fmt.Sprintf("File job %s %s. %s %s", id, last.value.State, optional(last.value.Code),
		optional(last.value.Message))

	if last.value.Partial {
		message += " Some of its changes remain."
	}

	return &failure{Code: "file_job_failed", Message: message, exit: exitFailed}
}

// fileJobs manages the jobs that file commands have started. The instance flags belong to the parent command.
func (cli *console) fileJobs(app, env *string) *cobra.Command {
	var scope, collection, instance, agent, action string
	var states []string

	list := listed(cli, "list", "List file jobs, newest first.", 0, fileJobs,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := &client.ListFileJobsParams{}

			if instance != "" {
				found, err := cli.instance(ctx, space, instance, *app, *env)

				if err != nil {
					return nil, err
				}

				params.InstanceID = &found
			}

			for _, filter := range []struct {
				text   string
				target **uuid.UUID
				find   func(ctx context.Context, space uuid.UUID, reference string) (uuid.UUID, error)
			}{
				{cmp.Or(scope, *app), &params.ScopeID, cli.scope}, {collection, &params.GroupID, cli.scope},
				{agent, &params.AgentID, cli.agent},
			} {
				if filter.text == "" || (instance != "" && filter.text == *app) {
					continue
				}

				found, err := filter.find(ctx, space, filter.text)

				if err != nil {
					return nil, err
				}

				*filter.target = &found
			}

			if *env != "" && instance == "" {
				found, err := cli.environment(ctx, space, *env)

				if err != nil {
					return nil, err
				}

				params.EnvironmentID = &found
			}

			if action != "" {
				value := client.FileJobAction(action)
				params.Action = &value
			}

			if len(states) > 0 {
				chosen := make([]client.FileJobState, len(states))

				for index, state := range states {
					chosen[index] = client.FileJobState(state)
				}

				params.State = &chosen
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListFileJobs(ctx, space, params)
			}, nil
		})

	list.Flags().StringVar(&scope, "scope", "", "only jobs in this application or group, and everything beneath it")
	list.Flags().StringVar(&collection, "group", "", "only jobs in this group, with the members that it includes")
	list.Flags().StringVar(&instance, "instance", "", "only jobs of this instance")
	list.Flags().StringVar(&agent, "agent", "", "only jobs on this agent's machine")
	list.Flags().StringVar(&action, "action", "", "only delete, copy, compress, extract, or fetch")
	list.Flags().StringArrayVar(&states, "state", nil, "only jobs in this state, repeatable")

	get := shown(cli, "get <job-id>", "Show one file job.", 1, fileJobs,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.GetFileJob(ctx, space, id)
		})

	await := leaf("wait <job-id>", "Wait for a file job, and exit 7 if it does not succeed.", 1,
		func(ctx context.Context, arguments []string) error {
			api, space, id, err := cli.located(ctx, arguments[0])

			if err != nil {
				return err
			}

			found, err := fetch[client.FileJob](api.GetFileJob(ctx, space, id))

			if err != nil {
				return err
			}

			return cli.followJob(ctx, space, found)
		})

	await.Annotations = map[string]string{annotationWatch: "true"}

	cancel := shown(cli, "cancel <job-id>", "Stop a file job. It ends later when its agent is away.", 1, fileJobs,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, id, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			return api.CancelFileJob(ctx, space, id)
		})

	return group("job", "Follow and stop long changes to files.", list, get, await, cancel)
}
