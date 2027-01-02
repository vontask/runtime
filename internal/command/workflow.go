package command

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var workflowView = view[client.Workflow]{
	titles: []string{"NAME", "ID", "SCOPE ID", "ENABLED", "STEPS", "TARGETS"},
	row: func(item client.Workflow) []string {
		return []string{
			item.Name, item.ID.String(), item.ScopeID.String(), fmt.Sprint(item.Enabled),
			number(len(item.Steps)), number(len(item.Targets)),
		}
	},
	name: func(item client.Workflow) string { return item.Name },
}

var workflowRunView = view[client.WorkflowRun]{
	titles: []string{"ID", "WORKFLOW ID", "TRIGGER", "STATE", "TOTAL", "STARTED", "CODE"},
	row: func(item client.WorkflowRun) []string {
		return []string{
			item.ID.String(), item.WorkflowID.String(), string(item.Trigger), string(item.State),
			number(item.Total), elapsed(item.StartedAt), optional(item.Code),
		}
	},
	name: func(item client.WorkflowRun) string { return item.ID.String() },
}

var workflowScheduleView = view[client.WorkflowSchedule]{
	titles: []string{"ID", "WORKFLOW ID", "CRON", "TIME ZONE", "ENABLED", "OVERLAP", "MISSED", "NEXT RUN"},
	row: func(item client.WorkflowSchedule) []string {
		return []string{
			item.ID.String(), item.WorkflowID.String(), item.Cron, item.TimeZone, fmt.Sprint(item.Enabled),
			string(item.Overlap), string(item.MissedRun), elapsed(item.NextRunAt),
		}
	},
	name: func(item client.WorkflowSchedule) string { return item.ID.String() },
}

func (cli *console) workflows() *cobra.Command {
	children := append(cli.workflowDefinitions(), cli.workflowRuns(), cli.workflowSchedules())

	return group("workflow", "Define and run reusable workflows.", children...)
}

func (cli *console) workflowDefinitions() []*cobra.Command {
	var scope, enabledText, file, key string

	list := listed(cli, "list", "List workflow definitions.", 0, workflowView,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListWorkflowsParams{}

			if scope != "" {
				found, err := cli.scope(ctx, space, scope)

				if err != nil {
					return nil, err
				}

				params.ScopeID = &found
			}

			switch enabledText {
			case "":
			case "true", "false":
				value := enabledText == "true"
				params.Enabled = &value
			default:
				return nil, usage("--enabled must be true or false")
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params
				page.Limit, page.Cursor = limit, cursor

				return api.ListWorkflows(ctx, space, &page)
			}, nil
		})

	list.Flags().StringVar(&scope, "scope", "", "only this application, group, or workspace and everything beneath it")
	list.Flags().StringVar(&enabledText, "enabled", "", "true or false")

	get := shown(cli, "get <workflow-id>", "Show a workflow definition.", 1, workflowView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetWorkflow(ctx, space, found)
		})

	create := shown(cli, "create <name>", "Create a workflow from a JSON or YAML definition.", 1, workflowView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body, err := cli.workflowCreate(file, arguments[0])

			if err != nil {
				return nil, err
			}

			if body.ScopeID, err = cli.scope(ctx, space, scope); err != nil {
				return nil, err
			}

			token := keyed(key)

			return api.CreateWorkflow(ctx, space, &client.CreateWorkflowParams{IdempotencyKey: &token}, body)
		})

	create.Flags().StringVar(&scope, "scope", ".", "application, group, or workspace that owns the workflow")
	create.Flags().StringVarP(&file, "file", "f", "", "definition in JSON or YAML, - for standard input")
	create.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	update := shown(cli, "update <workflow-id>", "Replace a workflow's steps, targets, and limits.", 1, workflowView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body, err := cli.workflowUpdate(file)

			if err != nil {
				return nil, err
			}

			return api.UpdateWorkflow(ctx, space, found, body)
		})

	update.Flags().StringVarP(&file, "file", "f", "", "definition in JSON or YAML, - for standard input")

	remove := removal("delete <workflow-id>", "Delete a workflow, its schedules, and run records.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteWorkflow(ctx, space, found)
		})

	return []*cobra.Command{list, get, create, update, remove}
}

func (cli *console) workflowCreate(file string, name string) (client.WorkflowCreate, error) {
	content, err := cli.source(file)

	if err != nil {
		return client.WorkflowCreate{}, err
	}

	document, err := document(content)

	if err != nil {
		return client.WorkflowCreate{}, err
	}

	var body client.WorkflowCreate

	if err := json.Unmarshal(document, &body); err != nil {
		return client.WorkflowCreate{}, usage("The workflow definition does not match the API contract.")
	}

	body.Name = name

	return body, nil
}

func (cli *console) workflowUpdate(file string) (client.WorkflowUpdate, error) {
	content, err := cli.source(file)

	if err != nil {
		return client.WorkflowUpdate{}, err
	}

	document, err := document(content)

	if err != nil {
		return client.WorkflowUpdate{}, err
	}

	var body client.WorkflowUpdate

	if err := json.Unmarshal(document, &body); err != nil {
		return client.WorkflowUpdate{}, usage("The workflow definition does not match the API contract.")
	}

	return body, nil
}

func (cli *console) followWorkflowRun(ctx context.Context, space, run uuid.UUID) error {
	var last record[client.WorkflowRun]

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.WorkflowRun](cli.api.GetWorkflowRun(ctx, space, run))

		if err != nil {
			return err
		}

		last = current

		switch current.value.State {
		case client.WorkflowRunStateQueued, client.WorkflowRunStateRunning:
			return errUnfinished
		default:
			return nil
		}
	})

	if err != nil {
		return err
	}

	if err := show(cli, workflowRunView, last); err != nil {
		return err
	}

	switch last.value.State {
	case client.WorkflowRunStateSucceeded, client.WorkflowRunStateSkipped:
		return nil
	default:
		message := fmt.Sprintf("Workflow run %s %s. %s", run, last.value.State, optional(last.value.Message))

		return &failure{Code: "workflow_run_failed", Message: message, exit: exitFailed}
	}
}

func (cli *console) workflowRuns() *cobra.Command {
	var workflow, instance, state string
	var batchSize, failureLimit int
	var key string
	var wait bool

	list := listed(cli, "list", "List workflow runs, newest first.", 0, workflowRunView,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			var params client.ListWorkflowRunsParams

			if workflow != "" {
				found, err := identifier(workflow)

				if err != nil {
					return nil, err
				}

				params.WorkflowID = &found
			}

			if instance != "" {
				found, err := uuid.Parse(instance)

				if err != nil {
					return nil, usage("--instance takes an instance ID.")
				}

				params.InstanceID = &found
			}

			if state != "" {
				chosen := client.WorkflowRunState(state)
				params.State = &chosen
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				page := params
				page.Limit, page.Cursor = limit, cursor

				return api.ListWorkflowRuns(ctx, space, &page)
			}, nil
		})

	list.Flags().StringVar(&workflow, "workflow", "", "only this workflow ID")
	list.Flags().StringVar(&instance, "instance", "", "only runs that targeted this instance ID")
	list.Flags().StringVar(&state, "state", "", "queued, running, succeeded, failed, cancelled, or skipped")

	get := shown(cli, "get <run-id>", "Show a run with its targets, steps, and results.", 1, workflowRunView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetWorkflowRun(ctx, space, found)
		})

	start := leaf("start <workflow-id>", "Queue a workflow run now.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.WorkflowRunCreate{}

			if batchSize > 0 {
				body.BatchSize = &batchSize
			}

			if failureLimit >= 0 {
				body.FailureLimit = &failureLimit
			}

			token := keyed(key)

			created, err := fetch[client.WorkflowRun](
				api.CreateWorkflowRun(ctx, space, found, &client.CreateWorkflowRunParams{IdempotencyKey: &token}, body),
			)

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, workflowRunView, created)
			}

			return cli.followWorkflowRun(ctx, space, created.value.ID)
		})

	start.Flags().IntVar(&batchSize, "batch-size", 0, "instances processed at once")
	start.Flags().IntVar(&failureLimit, "failure-limit", -1, "failed instances that stop the run; 0 for none")
	start.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")
	start.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 unless the run succeeds")

	cancel := shown(cli, "cancel <run-id>", "Cancel a queued or running run.", 1, workflowRunView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.CancelWorkflowRun(ctx, space, found)
		})

	retryBody := struct {
		batchSize    int
		failureLimit int
	}{failureLimit: -1}

	retry := leaf("retry <run-id>", "Queue a new run for the instances that failed.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body := client.WorkflowRunCreate{}

			if retryBody.batchSize > 0 {
				body.BatchSize = &retryBody.batchSize
			}

			if retryBody.failureLimit >= 0 {
				body.FailureLimit = &retryBody.failureLimit
			}

			token := keyed(key)

			created, err := fetch[client.WorkflowRun](
				api.RetryWorkflowRun(ctx, space, found, &client.RetryWorkflowRunParams{IdempotencyKey: &token}, body),
			)

			if err != nil {
				return err
			}

			if !wait {
				return show(cli, workflowRunView, created)
			}

			return cli.followWorkflowRun(ctx, space, created.value.ID)
		})

	retry.Flags().IntVar(&retryBody.batchSize, "batch-size", 0, "instances processed at once")
	retry.Flags().IntVar(&retryBody.failureLimit, "failure-limit", -1, "failed instances that stop the run; 0 for none")
	retry.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")
	retry.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 unless the run succeeds")

	return group("run", "Inspect, start, cancel, and retry workflow runs.", list, get, start, cancel, retry)
}

func (cli *console) workflowSchedules() *cobra.Command {
	var cron, timeZone, missedRun, overlap, key string
	var enabled, disabled bool

	list := leaf("list <workflow-id>", "List a workflow's schedules.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			response, err := api.ListWorkflowSchedules(ctx, space, found)

			if err != nil {
				return err
			}

			result, err := fetch[scheduleList](response, nil)

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			rows := make([][]string, len(result.value.Items))

			for index, item := range result.value.Items {
				if cli.flags.format == formatName {
					fmt.Fprintln(cli.streams.Output, item.ID.String())
				}

				rows[index] = workflowScheduleView.row(item)
			}

			if cli.flags.format == formatName {
				return nil
			}

			return cli.table(cli.streams.Output, workflowScheduleView.titles, rows)
		})

	create := shown(cli, "create <workflow-id>", "Schedule a workflow to run.", 1, workflowScheduleView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			active := !disabled

			if enabled {
				active = true
			}

			missed := client.WorkflowMissedRun(missedRun)

			if missedRun == "" {
				missed = client.WorkflowMissedRunSkip
			}

			shared := client.WorkflowOverlap(overlap)

			if overlap == "" {
				shared = client.WorkflowOverlapSkip
			}

			body := client.WorkflowScheduleCreate{
				Cron: cron, TimeZone: timeZone, Enabled: &active, MissedRun: &missed, Overlap: &shared,
			}

			token := keyed(key)

			return api.CreateWorkflowSchedule(
				ctx, space, found, &client.CreateWorkflowScheduleParams{IdempotencyKey: &token}, body,
			)
		})

	flags := create.Flags()
	flags.StringVar(&cron, "cron", "", "five cron fields")
	flags.StringVar(&timeZone, "time-zone", "UTC", "IANA time zone name")
	flags.StringVar(&missedRun, "missed-run", "skip", "skip or run_once")
	flags.StringVar(&overlap, "overlap", "skip", "skip or cancel")
	flags.BoolVar(&disabled, "disabled", false, "create the schedule disabled")
	flags.StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	get := shown(cli, "get <schedule-id>", "Show a schedule and its next run.", 1, workflowScheduleView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetWorkflowSchedule(ctx, space, found)
		})

	var update *cobra.Command

	update = shown(cli, "update <schedule-id>", "Replace a schedule's timing and rules.", 1, workflowScheduleView,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if cron == "" || timeZone == "" {
				return nil, usage("--cron and --time-zone are required.")
			}

			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.WorkflowScheduleUpdate{Cron: cron, TimeZone: timeZone}

			if update.Flags().Changed("enabled") {
				body.Enabled = &enabled
			}

			if update.Flags().Changed("missed-run") {
				value := client.WorkflowMissedRun(missedRun)
				body.MissedRun = &value
			}

			if update.Flags().Changed("overlap") {
				value := client.WorkflowOverlap(overlap)
				body.Overlap = &value
			}

			return api.UpdateWorkflowSchedule(ctx, space, found, body)
		})

	flags = update.Flags()
	flags.StringVar(&cron, "cron", "", "five cron fields")
	flags.StringVar(&timeZone, "time-zone", "UTC", "IANA time zone name")
	flags.StringVar(&missedRun, "missed-run", "skip", "skip or run_once")
	flags.StringVar(&overlap, "overlap", "skip", "skip or cancel")
	flags.BoolVar(&enabled, "enabled", true, "true or false")

	remove := removal("delete <schedule-id>", "Delete a schedule.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			found, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteWorkflowSchedule(ctx, space, found)
		})

	var count int

	next := leaf("next <schedule-id>", "Preview the next runs of a schedule.", 1,
		func(ctx context.Context, arguments []string) error {
			found, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			result, err := fetch[client.WorkflowNextRuns](
				api.PreviewWorkflowSchedule(ctx, space, found, &client.PreviewWorkflowScheduleParams{Count: &count}),
			)

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			for _, item := range result.value.Items {
				if _, err := fmt.Fprintln(cli.streams.Output, item.UTC().Format(time.RFC3339)); err != nil {
					return err
				}
			}

			return nil
		})

	next.Flags().IntVar(&count, "count", 5, "how many upcoming runs to preview")

	return group("schedule", "Manage workflow schedules.",
		list, create, get, update, remove, next)
}

type scheduleList struct {
	Items []client.WorkflowSchedule `json:"items"`
}
