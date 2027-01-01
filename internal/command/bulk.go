package command

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var bulks = view[client.BulkOperation]{
	titles: []string{
		"ID", "ACTION", "STATE", "CODE", "TOTAL", "SUCCEEDED", "FAILED", "REFUSED", "SKIPPED", "CANCELLED", "LEFT",
		"CREATED",
	},
	row: func(item client.BulkOperation) []string {
		counts := item.Counts

		return []string{
			item.ID.String(), string(item.Action), string(item.State), optional(item.Code), number(counts.Total),
			number(counts.Succeeded), number(counts.Failed), number(counts.Refused), number(counts.Skipped),
			number(counts.Cancelled), number(counts.Pending + counts.Running), moment(item.CreatedAt),
		}
	},
	name: func(item client.BulkOperation) string { return item.ID.String() },
}

var results = view[client.BulkResult]{
	titles: []string{"NAME", "INSTANCE ID", "STATE", "OPERATION ID", "MESSAGE", "HELD BY"},
	row: func(item client.BulkResult) []string {
		message := ""

		if item.Error != nil {
			message = item.Error.Message
		}

		return []string{
			item.Name, item.InstanceID.String(), string(item.State), optional(item.OperationID), message,
			strings.Join(item.Reasons, ", "),
		}
	},
	name: func(item client.BulkResult) string { return item.InstanceID.String() },
}

var aims = view[client.BulkTarget]{
	titles: []string{"NAME", "INSTANCE ID", "APPLICATION ID", "ENVIRONMENT ID", "REFUSED"},
	row: func(item client.BulkTarget) []string {
		return []string{
			item.Name, item.InstanceID.String(), item.ApplicationID.String(), item.EnvironmentID.String(),
			answer(item.Refused),
		}
	},
	name: func(item client.BulkTarget) string { return item.InstanceID.String() },
}

// aim collects the flags that choose the instances of a bulk operation.
type aim struct {
	everything bool
	scopes     []string
	instances  []string
	apps       []string
	envs       []string
	providers  []string
	labels     map[string]string
	search     string
}

func bindAim(cmd *cobra.Command, input *aim) {
	flags := cmd.Flags()

	flags.StringSliceVar(&input.scopes, "scope", nil, "every instance of this group or application, repeatable")
	flags.StringSliceVar(&input.instances, "instance", nil, "this instance, repeatable")
	flags.BoolVar(&input.everything, "all", false, "every instance of the workspace")
	flags.StringSliceVar(&input.apps, "app", nil, "keep only instances of this application, repeatable")
	flags.StringSliceVar(&input.envs, "env", nil, "keep only instances in this environment, repeatable")
	flags.StringSliceVar(&input.providers, "provider", nil, "keep only instances of this provider, repeatable")
	flags.StringToStringVar(&input.labels, "label", nil, "keep only instances with all of these labels")
	flags.StringVar(&input.search, "search", "", "keep only instances whose name has this")
}

func (cli *console) aimed(ctx context.Context, space uuid.UUID, input *aim) (client.BulkSelection, error) {
	var body client.BulkSelection
	var filter client.BulkFilter

	named := len(input.scopes)+len(input.instances) != 0

	filtered := len(input.apps)+len(input.envs)+len(input.providers)+len(input.labels) != 0 || input.search != ""

	if input.everything == (named || filtered) {
		return body, usage("Choose instances with --scope, --instance, or a filter, or every one with --all.")
	}

	var err error

	if body.ScopeIds, err = cli.places(ctx, space, input.scopes); err != nil {
		return body, err
	}

	if body.InstanceIds, err = cli.selected(ctx, space, input.instances); err != nil {
		return body, err
	}

	if !filtered {
		return body, nil
	}

	if filter.ApplicationIds, err = cli.places(ctx, space, input.apps); err != nil {
		return body, err
	}

	if filter.EnvironmentIds, err = cli.stages(ctx, space, input.envs); err != nil {
		return body, err
	}

	if len(input.providers) != 0 {
		filter.Providers = &input.providers
	}

	if len(input.labels) != 0 {
		filter.Labels = new(client.Labels(input.labels))
	}

	if input.search != "" {
		filter.Search = &input.search
	}

	body.Filter = &filter

	return body, nil
}

func (cli *console) bulks() *cobra.Command {
	var failed bool
	var key string

	list := listed(cli, "list", "List bulk operations, newest first.", 0, bulks,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListBulkOperationsParams{Limit: limit, Cursor: cursor}

				return api.ListBulkOperations(ctx, space, params)
			}, nil
		})

	outcomes := listed(cli, "results <bulk-id>", "List the result of each instance.", 1, results,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, found, err := cli.located(ctx, arguments[0])

			if err != nil {
				return nil, err
			}

			var state *client.BulkResultState

			if failed {
				state = new(client.ResultFailed)
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListBulkResults(ctx, space, found, &client.ListBulkResultsParams{
					Limit: limit, Cursor: cursor, State: state,
				})
			}, nil
		})

	outcomes.Flags().BoolVar(&failed, "failed", false, "only instances that failed")

	get := cli.steered("get <bulk-id>", "Show how many instances have which result.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.GetBulkOperation(ctx, space, found)
		})

	pause := cli.steered("pause <bulk-id>", "Start no further instances. Those already begun continue.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.PauseBulkOperation(ctx, space, found)
		})

	resume := cli.steered("resume <bulk-id>", "Continue a paused bulk operation.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.ResumeBulkOperation(ctx, space, found)
		})

	cancel := cli.steered("cancel <bulk-id>", "Cancel what has not begun.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			return api.CancelBulkOperation(ctx, space, found)
		})

	retry := cli.steered("retry <bulk-id>", "Repeat an ended bulk operation for the failed instances only.",
		func(ctx context.Context, api *client.Client, space, found uuid.UUID) (*http.Response, error) {
			token := keyed(key)

			return api.RetryBulkOperation(ctx, space, found, &client.RetryBulkOperationParams{IdempotencyKey: &token})
		})

	retry.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	return group("bulk", "Start, stop, restart, hold, or release many instances in the background.",
		cli.rehearsal(), cli.operate(client.BulkStart), cli.operate(client.BulkStop), cli.operate(client.BulkRestart),
		cli.operate(client.BulkHold), cli.operate(client.BulkRelease), cli.operate(client.BulkRunHooks),
		list, get, outcomes, pause, resume, cancel, retry)
}

func (cli *console) steered(use, short string, send dispatch) *cobra.Command {
	return shown(cli, use, short, 1, bulks, func(ctx context.Context, arguments []string) (*http.Response, error) {
		api, space, found, err := cli.located(ctx, arguments[0])

		if err != nil {
			return nil, err
		}

		return send(ctx, api, space, found)
	})
}

func (cli *console) rehearsal() *cobra.Command {
	var input aim

	cmd := listed(cli, "preview", "List the instances that a bulk operation would act on, and their digest.", 0, aims,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			selection, err := cli.aimed(ctx, space, &input)

			if err != nil {
				return nil, err
			}

			body := client.BulkPreviewCreate{Selection: selection, Limit: new(1)}

			item, err := fetch[client.BulkPreview](api.PreviewBulkOperation(ctx, space, body))

			if err != nil {
				return nil, err
			}

			cli.weigh(item.value)
			cli.note("Digest: %s", item.value.Digest)

			return func(limit *int, cursor *string) (*http.Response, error) {
				body.Limit, body.Cursor = limit, cursor

				return api.PreviewBulkOperation(ctx, space, body)
			}, nil
		})

	bindAim(cmd, &input)

	return cmd
}

func (cli *console) weigh(item client.BulkPreview) {
	cli.note("Instances: %d, in %d applications. %d of them would be refused.",
		item.Total, len(item.Applications), item.Refused)

	if item.Incomplete {
		cli.note("The selection has other instances that you cannot see. They are not targets.")
	}
}

func (cli *console) operate(verb client.BulkAction) *cobra.Command {
	var whole, confirmed, wait bool
	var input aim
	var digest, key, reason, expiresAt string
	var size, parallel, failures int
	var chosen choosing
	var cmd *cobra.Command

	short := strings.ToUpper(string(verb[:1])) + string(verb[1:]) + " the chosen instances in batches."

	if verb == client.BulkRunHooks {
		short = "Run change hooks of the chosen instances in batches, by default the pending ones."
	}

	cmd = leaf(string(verb), short, 0, func(ctx context.Context, _ []string) error {
		var hooks *client.HookSelection

		if verb == client.BulkRunHooks {
			selected, err := chosen.selection()

			if err != nil {
				return err
			}

			hooks = selected
		}

		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		selection, err := cli.aimed(ctx, space, &input)

		if err != nil {
			return err
		}

		if digest == "" {
			body := client.BulkPreviewCreate{Selection: selection, Limit: new(1)}

			item, err := fetch[client.BulkPreview](api.PreviewBulkOperation(ctx, space, body))

			if err != nil {
				return err
			}

			cli.weigh(item.value)

			if !confirmed {
				return usage("Repeat the command with --digest " + item.value.Digest +
					" to act on exactly these instances, or with --yes.")
			}

			digest = item.value.Digest
		}

		body := client.BulkOperationCreate{
			Action:       verb,
			Hooks:        hooks,
			Selection:    selection,
			Digest:       digest,
			BatchSize:    changed(cmd, "batch", &size),
			Parallel:     changed(cmd, "parallel", &parallel),
			FailureLimit: changed(cmd, "failure-limit", &failures),
			RequireAll:   changed(cmd, "require-all", &whole),
		}

		if verb == client.BulkHold || verb == client.BulkRelease {
			if changed(cmd, "reason", &reason) != nil {
				body.Reason = &reason
			}

			if changed(cmd, "expires-at", &expiresAt) != nil {
				parsed, err := time.Parse(time.RFC3339, expiresAt)

				if err != nil {
					return usage("--expires-at must be an RFC 3339 time.")
				}

				body.ExpiresAt = &parsed
			}
		}

		token := keyed(key)

		created, err := fetch[client.BulkOperation](api.CreateBulkOperation(ctx, space,
			&client.CreateBulkOperationParams{IdempotencyKey: &token}, body))

		if err != nil {
			return err
		}

		if !wait {
			return show(cli, bulks, created)
		}

		return cli.followBulk(ctx, space, created.value.ID)
	})

	bindAim(cmd, &input)

	cmd.Flags().BoolVar(&confirmed, "yes", false, "act on whatever is chosen now, without confirming a digest")
	cmd.Flags().StringVar(&digest, "digest", "", "act only if the targets are still those of this preview")
	cmd.Flags().IntVar(&size, "batch", 25, "instances in a batch, which ends before the next begins")
	cmd.Flags().IntVar(&parallel, "parallel", 5, "instances worked on at the same time")
	cmd.Flags().IntVar(&failures, "failure-limit", 3, "pause when more instances than this have failed")
	cmd.Flags().BoolVar(&whole, "require-all", false, "refuse everything if one instance would be refused")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 unless every instance succeeds or is skipped")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	if verb == client.BulkHold || verb == client.BulkRelease {
		cmd.Flags().StringVar(&reason, "reason", "", "why the hold is applied or released")
	}

	if verb == client.BulkHold {
		cmd.Flags().StringVar(&expiresAt, "expires-at", "", "when the hold ends on its own, as RFC 3339")

		if err := cmd.MarkFlagRequired("reason"); err != nil {
			panic(err)
		}
	}

	cmd.Example = "  runtime bulk " + string(verb) + " --scope asia --env production --yes --wait"

	return cmd
}

// followBulk waits for a bulk operation, prints it, and fails unless every instance succeeded or was skipped.
func (cli *console) followBulk(ctx context.Context, space, bulk uuid.UUID) error {
	var last record[client.BulkOperation]
	var reported string

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.BulkOperation](cli.api.GetBulkOperation(ctx, space, bulk))

		if err != nil {
			return err
		}

		last = current

		counts := current.value.Counts

		line := fmt.Sprintf("Bulk operation %s: %d of %d instances done, %d failed.",
			current.value.State, counts.Total-counts.Pending-counts.Running, counts.Total, counts.Failed)

		if line != reported {
			cli.note("%s", line)

			reported = line
		}

		if current.value.State == client.BulkRunning || counts.Running != 0 {
			return errUnfinished
		}

		return nil
	})

	if err != nil {
		return err
	}

	if err := show(cli, bulks, last); err != nil {
		return err
	}

	counts := last.value.Counts

	if last.value.State == client.BulkFinished && counts.Succeeded+counts.Skipped == counts.Total {
		return nil
	}

	message := fmt.Sprintf("Bulk operation %s is %s: %d failed, %d refused, %d cancelled, and %d not begun.",
		bulk, last.value.State, counts.Failed, counts.Refused, counts.Cancelled, counts.Pending)

	return &failure{Code: "operation_failed", Message: message, exit: exitFailed}
}
