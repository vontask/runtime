package command

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// updateOutage is how long a server may be away while its own replacement runs.
const updateOutage = 15 * time.Minute

var updateOverviews = view[client.UpdateOverview]{
	titles: []string{"VERSION", "CHANNEL", "AVAILABLE", "UPDATER", "AGENTS BEHIND", "ACTIVE RUN"},
	row: func(item client.UpdateOverview) []string {
		available, active := "", ""

		if item.Available != nil {
			available = item.Available.Version
		}

		if item.ActiveRun != nil {
			active = item.ActiveRun.ID.String()
		}

		return []string{
			item.Version, string(item.Channel), available, string(item.Updater.State),
			fmt.Sprintf("%d of %d", item.Agents.Behind, item.Agents.Total), active,
		}
	},
	name: func(item client.UpdateOverview) string { return item.Version },
}

var updateReleases = view[client.UpdateRelease]{
	titles: []string{"VERSION", "CHANNEL", "STATE", "PUBLISHED", "REASON"},
	row: func(item client.UpdateRelease) []string {
		reason := ""

		if item.Reason != nil {
			reason = item.Reason.Message
		}

		return []string{item.Version, string(item.Channel), string(item.State), moment(item.PublishedAt), reason}
	},
	name: func(item client.UpdateRelease) string { return item.Version },
}

var updateDetails = view[client.UpdateReleaseDetail]{
	titles: []string{"VERSION", "STATE", "UPDATES FROM", "MIGRATIONS", "ARTIFACTS"},
	row: func(item client.UpdateReleaseDetail) []string {
		return []string{
			item.Release.Version, string(item.Release.State), optional(item.MinimumSource),
			optional(item.PendingMigrations), number(len(item.Artifacts)),
		}
	},
	name: func(item client.UpdateReleaseDetail) string { return item.Release.Version },
}

var updateAgents = view[client.UpdateAgent]{
	titles: []string{"AGENT", "NAME", "WORKSPACE", "VERSION", "STANDING", "STATE", "UPDATER"},
	row: func(item client.UpdateAgent) []string {
		return []string{
			item.AgentID.String(), item.Name, item.WorkspaceName, optional(item.Version), string(item.Standing),
			string(item.State), string(item.Updater.State),
		}
	},
	name: func(item client.UpdateAgent) string { return item.AgentID.String() },
}

var updatePlans = view[client.UpdatePlan]{
	titles: []string{"FROM", "TO", "CONTROL PLANE", "AGENTS", "BATCHES", "MIGRATIONS", "BLOCKERS", "DIGEST"},
	row: func(item client.UpdatePlan) []string {
		return []string{
			item.FromVersion, item.ToVersion, fmt.Sprint(item.ServerChanges), number(item.Agents), number(item.Batches),
			number(item.PendingMigrations), number(len(item.Blockers)), item.Digest,
		}
	},
	name: func(item client.UpdatePlan) string { return item.Digest },
}

var updateRuns = view[client.UpdateRun]{
	titles: []string{"RUN", "STATE", "STAGE", "FROM", "TO", "AGENTS DONE", "FAILED", "CREATED", "MESSAGE"},
	row: func(item client.UpdateRun) []string {
		done := item.Agents.Total - item.Agents.Pending - item.Agents.Running

		return []string{
			item.ID.String(), string(item.State), string(item.Stage), item.FromVersion, item.ToVersion,
			fmt.Sprintf("%d of %d", done, item.Agents.Total), number(item.Agents.Failed + item.Agents.Restored),
			moment(item.CreatedAt), optional(item.Message),
		}
	},
	name: func(item client.UpdateRun) string { return item.ID.String() },
}

var updateResults = view[client.UpdateResult]{
	titles: []string{"AGENT", "NAME", "STATE", "STAGE", "FROM", "TO", "MESSAGE"},
	row: func(item client.UpdateResult) []string {
		return []string{
			optional(item.AgentID), optional(item.Name), string(item.State), optional(item.Stage),
			optional(item.FromVersion), item.ToVersion, optional(item.Message),
		}
	},
	name: func(item client.UpdateResult) string { return optional(item.AgentID) },
}

var updateSteps = view[client.UpdateStep]{
	titles: []string{"TIME", "COMPONENT", "AGENT", "STAGE", "OUTCOME", "MESSAGE"},
	row: func(item client.UpdateStep) []string {
		return []string{
			moment(item.At), string(item.Component), optional(item.AgentID), string(item.Stage), string(item.Outcome),
			item.Message,
		}
	},
	name: func(item client.UpdateStep) string { return item.ID },
}

var updateSettings = view[client.UpdateSettings]{
	titles: []string{
		"REVISION", "CHANNEL", "AUTOMATIC", "PIN", "WINDOWS", "TIME ZONE", "BATCH", "FAILURE LIMIT",
		"SETTLE SECONDS", "SNAPSHOT DAYS"},
	row: func(item client.UpdateSettings) []string {
		pin := ""

		if item.Pin != nil {
			pin = item.Pin.Version
		}

		windows := make([]string, len(item.Windows))

		for index, window := range item.Windows {
			windows[index] = describeWindow(window)
		}

		return []string{
			number(item.Revision), string(item.Channel), string(item.Automatic), pin, strings.Join(windows, " "),
			item.TimeZone, number(item.BatchSize), number(item.FailureLimit),
			number(item.SettleSeconds), number(item.SnapshotDays),
		}
	},
	name: func(item client.UpdateSettings) string { return number(item.Revision) },
}

func (cli *console) updates() *cobra.Command {
	status := shown(cli, "status", "Show the installed version, what is available, and the active run.", 0, updateOverviews,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetUpdates(ctx)
		})

	check := shown(cli, "check", "Look for published releases now.", 0, updateOverviews,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.CheckUpdates(ctx)
		})

	release := shown(cli, "release <version>", "Show one release and what it needs.", 1, updateDetails,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetUpdateRelease(ctx, arguments[0])
		})

	return group("update", "Update the control plane and its agents. Needs an installation administrator.",
		status, check, cli.listReleases(), release, cli.listStandings(), cli.previewUpdate(), cli.startUpdate(),
		cli.updateHistory(),
		cli.decideUpdate("pause <run>", "Begin no further replacement in a run.",
			func(ctx context.Context, api *client.Client, run uuid.UUID) (*http.Response, error) {
				return api.PauseUpdate(ctx, run)
			}),
		cli.resumeUpdate(),
		cli.decideUpdate("cancel <run>", "End a run without touching what is left.",
			func(ctx context.Context, api *client.Client, run uuid.UUID) (*http.Response, error) {
				return api.CancelUpdate(ctx, run)
			}),
		cli.updatePreferences(),
	)
}

func (cli *console) listReleases() *cobra.Command {
	var channel string

	cmd := listed(cli, "releases", "List published releases, the highest version first.", 0, updateReleases,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			params := &client.ListUpdateReleasesParams{}

			if channel != "" {
				params.Channel = new(client.UpdateChannel(channel))
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListUpdateReleases(ctx, params)
			}, nil
		})

	cmd.Flags().StringVar(&channel, "channel", "", "only what this channel offers: stable, beta, or alpha")

	return cmd
}

func (cli *console) listStandings() *cobra.Command {
	var standing string
	var only bool

	cmd := listed(cli, "agents", "List the version of every agent and whether it can be updated.", 0, updateAgents,
		func(ctx context.Context, _ []string) (pager, error) {
			params := &client.ListUpdateAgentsParams{}
			api, err := cli.connect()

			if only {
				var space uuid.UUID

				api, space, err = cli.scoped(ctx)
				params.WorkspaceID = &space
			}

			if err != nil {
				return nil, err
			}

			if standing != "" {
				params.Standing = new(client.UpdateStanding(standing))
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListUpdateAgents(ctx, params)
			}, nil
		})

	cmd.Flags().StringVar(&standing, "standing", "", "only agents that are current, behind, ahead, or unknown")
	cmd.Flags().BoolVar(&only, "only-workspace", false, "only agents of the selected workspace")

	return cmd
}

// wish is what both the preview and the start of an update take.
type wish struct {
	version   string
	selection string
	snapshot  string
	agents    []string
	workspace bool
}

func (wish *wish) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&wish.version, "version", "", "version to install (default the available one)")
	flags.StringVar(&wish.selection, "only", "", "server, or agents to bring agents to the version of the control plane")
	flags.StringVar(&wish.snapshot, "snapshot", "", "automatic (default), or external when you have taken a backup")
	flags.StringSliceVar(&wish.agents, "agent", nil, "only these agents, by ID")
	flags.BoolVar(&wish.workspace, "only-workspace", false, "only agents of the selected workspace")
}

func (cli *console) devise(ctx context.Context, wish *wish) (*client.Client, client.UpdatePreviewRequest, error) {
	var body client.UpdatePreviewRequest

	api, err := cli.connect()

	if wish.workspace {
		var space uuid.UUID

		api, space, err = cli.scoped(ctx)
		body.WorkspaceID = &space
	}

	if err != nil {
		return nil, body, err
	}

	if wish.version != "" {
		body.Version = &wish.version
	}

	if wish.selection != "" {
		body.Selection = new(client.UpdateSelection(wish.selection))
	}

	if wish.snapshot != "" {
		body.Snapshot = new(client.UpdateSnapshot(wish.snapshot))
	}

	if len(wish.agents) > 0 {
		chosen := make([]uuid.UUID, len(wish.agents))

		for index, reference := range wish.agents {
			if chosen[index], err = identifier(reference); err != nil {
				return nil, body, err
			}
		}

		body.AgentIds = &chosen
	}

	return api, body, nil
}

func (cli *console) previewUpdate() *cobra.Command {
	var wanted wish

	cmd := leaf("preview", "Show what an update would do and what prevents it, without changing anything.", 0,
		func(ctx context.Context, _ []string) error {
			api, body, err := cli.devise(ctx, &wanted)

			if err != nil {
				return err
			}

			plan, err := fetch[client.UpdatePlan](api.PreviewUpdate(ctx, body))

			if err != nil {
				return err
			}

			cli.explainPlan(plan.value)

			return show(cli, updatePlans, plan)
		})

	wanted.bind(cmd)

	return cmd
}

// explainPlan writes what no table can hold where it does not disturb a script.
func (cli *console) explainPlan(plan client.UpdatePlan) {
	for _, notice := range plan.Blockers {
		cli.note("Blocked (%s): %s", notice.Code, notice.Message)
	}

	for _, notice := range plan.Warnings {
		cli.note("Note: %s", notice.Message)
	}

	for _, assurance := range plan.Assurances {
		label := "needs a person"

		if assurance.Automatic {
			label = "automatic"
		}

		cli.note("Recovery at %s (%s): %s", assurance.Stage, label, assurance.Message)
	}
}

func (cli *console) startUpdate() *cobra.Command {
	var wanted wish
	var digest, reason, key string
	var confirmed, windowed, wait bool

	cmd := leaf("start", "Update the control plane, its agents, or both.", 0, func(ctx context.Context, _ []string) error {
		api, body, err := cli.devise(ctx, &wanted)

		if err != nil {
			return err
		}

		if digest == "" {
			plan, err := fetch[client.UpdatePlan](api.PreviewUpdate(ctx, body))

			if err != nil {
				return err
			}

			cli.explainPlan(plan.value)

			server := "is replaced"

			if !plan.value.ServerChanges {
				server = "stays"
			}

			cli.note(
				"Update from %s to %s: the control plane %s, agents to update: %d, database migrations: %d.",
				plan.value.FromVersion, plan.value.ToVersion, server, plan.value.Agents, plan.value.PendingMigrations,
			)

			if !confirmed {
				return usage(
					"Repeat the command with --version " + plan.value.ToVersion + " --digest " + plan.value.Digest +
						" to do exactly this, or with --yes.",
				)
			}

			digest, body.Version = plan.value.Digest, &plan.value.ToVersion
		}

		if body.Version == nil {
			return usage("--digest needs the --version that was previewed.")
		}

		request := client.UpdateStart{
			Version: *body.Version, Digest: digest, Selection: body.Selection, Snapshot: body.Snapshot,
			AgentIds: body.AgentIds, WorkspaceID: body.WorkspaceID,
		}

		if reason != "" {
			request.Reason = &reason
		}

		if windowed {
			request.Timing = new(client.UpdateTimingWindow)
		}

		token := keyed(key)

		created, err := fetch[client.UpdateRun](
			api.StartUpdate(ctx, &client.StartUpdateParams{IdempotencyKey: &token}, request),
		)

		if err != nil {
			return err
		}

		if !wait {
			return show(cli, updateRuns, created)
		}

		return cli.followUpdate(ctx, created.value.ID)
	})

	wanted.bind(cmd)

	cmd.Flags().StringVar(&digest, "digest", "", "act only if the outcome is still that of this preview")
	cmd.Flags().BoolVar(&confirmed, "yes", false, "do whatever the preview shows now, without confirming a digest")
	cmd.Flags().BoolVar(&windowed, "in-window", false, "begin in the next maintenance window")
	cmd.Flags().StringVar(&reason, "reason", "", "why, for the history")
	cmd.Flags().BoolVar(&wait, "wait", false, "wait, and exit 7 unless the run succeeds")
	cmd.Flags().StringVar(&key, "idempotency-key", "", "repeat safely across invocations")

	cmd.Example = "  runtime update start --yes --wait\n  runtime update start --only agents --yes"

	return cmd
}

// followUpdate waits for a run. The server that answers is replaced in the meantime, so it may be away for a while.
func (cli *console) followUpdate(ctx context.Context, run uuid.UUID) error {
	var last record[client.UpdateRun]
	var reported string

	answered := time.Now()

	err := cli.poll(ctx, func() error {
		current, err := fetch[client.UpdateRun](cli.api.GetUpdateRun(ctx, run))

		if err != nil {
			away := ctx.Err() == nil && cli.classify(err).exit == exitUnavailable

			if away && time.Since(answered) < updateOutage {
				return errUnfinished
			}

			return err
		}

		last, answered = current, time.Now()

		value := current.value
		done := value.Agents.Total - value.Agents.Pending - value.Agents.Running
		line := fmt.Sprintf("Update %s at %s: %d of %d agents done.", value.State, value.Stage, done, value.Agents.Total)

		if line != reported {
			cli.note("%s", line)

			reported = line
		}

		// A run that waits for a person would otherwise hold the command for ever.
		halted := value.State == client.UpdateRunStopped || value.State == client.UpdateRunPaused

		if value.FinishedAt == nil && !halted {
			return errUnfinished
		}

		return nil
	})

	if err != nil {
		return err
	}

	if err := show(cli, updateRuns, last); err != nil {
		return err
	}

	if last.value.State == client.UpdateRunSucceeded {
		return nil
	}

	for _, remedy := range []*client.UpdateRemedy{last.value.Remedy, serverRemedy(last.value)} {
		cli.explainRemedy(remedy)
	}

	message := fmt.Sprintf("Update %s is %s. %s", run, last.value.State, optional(last.value.Message))

	return &failure{Code: "update_failed", Message: message, exit: exitFailed}
}

func serverRemedy(run client.UpdateRun) *client.UpdateRemedy {
	if run.Server == nil {
		return nil
	}

	return run.Server.Remedy
}

func (cli *console) explainRemedy(remedy *client.UpdateRemedy) {
	if remedy == nil {
		return
	}

	cli.note("%s", remedy.Message)

	for index, instruction := range remedy.Instructions {
		cli.note("%d. %s", index+1, instruction.Text)

		if instruction.Command != nil {
			cli.note("   %s", *instruction.Command)
		}
	}
}

func (cli *console) updateHistory() *cobra.Command {
	var state string

	list := listed(cli, "list", "List past and present update runs, newest first.", 0, updateRuns,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			params := &client.ListUpdateRunsParams{}

			if state != "" {
				params.State = new(client.UpdateRunState(state))
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params.Limit, params.Cursor = limit, cursor

				return api.ListUpdateRuns(ctx, params)
			}, nil
		})

	list.Flags().StringVar(&state, "state", "", "only runs in this state")

	get := leaf("get <run>", "Show a run, and how to recover when it failed.", 1,
		func(ctx context.Context, arguments []string) error {
			run, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			found, err := fetch[client.UpdateRun](api.GetUpdateRun(ctx, run))

			if err != nil {
				return err
			}

			cli.explainRemedy(found.value.Remedy)
			cli.explainRemedy(serverRemedy(found.value))

			return show(cli, updateRuns, found)
		})

	results := listed(cli, "agents <run>", "List the result for each agent of a run, failures first.", 1, updateResults,
		func(ctx context.Context, arguments []string) (pager, error) {
			run, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListUpdateResults(ctx, run, &client.ListUpdateResultsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	steps := listed(cli, "steps <run>", "List what the updaters did in a run, oldest first.", 1, updateSteps,
		func(ctx context.Context, arguments []string) (pager, error) {
			run, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListUpdateSteps(ctx, run, &client.ListUpdateStepsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	return group("run", "Read update runs.", list, get, results, steps)
}

func (cli *console) decideUpdate(
	use, short string, send func(context.Context, *client.Client, uuid.UUID) (*http.Response, error),
) *cobra.Command {
	return shown(cli, use, short, 1, updateRuns,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			run, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return send(ctx, api, run)
		})
}

func (cli *console) resumeUpdate() *cobra.Command {
	var again bool

	cmd := cli.decideUpdate("resume <run>", "Continue a run that was paused or that stopped after failures.",
		func(ctx context.Context, api *client.Client, run uuid.UUID) (*http.Response, error) {
			return api.ResumeUpdate(ctx, run, client.UpdateResume{RetryFailed: &again})
		})

	cmd.Flags().BoolVar(&again, "retry-failed", false, "try the agents that failed once more")

	return cmd
}

func (cli *console) updatePreferences() *cobra.Command {
	get := shown(cli, "get", "Show the channel, pin, automatic policy, and maintenance windows.", 0, updateSettings,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetUpdateSettings(ctx)
		})

	return group("settings", "Manage how updates are found and installed.", get, cli.changePreferences())
}

// changePreferences changes only what is named. The revision that it has read protects what somebody else changes.
func (cli *console) changePreferences() *cobra.Command {
	var channel, automatic, pin, zone string
	var until, unpin, always bool
	var windows []string
	var batch, failures, settle, days int
	var cmd *cobra.Command

	cmd = leaf("set", "Change the settings that are named and keep the others.", 0,
		func(ctx context.Context, _ []string) error {
			if pin != "" && unpin {
				return usage("Use either --pin or --no-pin.")
			}

			if until && pin == "" {
				return usage("--until-channel-release needs --pin.")
			}

			if len(windows) > 0 && always {
				return usage("Use either --window or --no-windows.")
			}

			api, err := cli.connect()

			if err != nil {
				return err
			}

			current, err := fetch[client.UpdateSettings](api.GetUpdateSettings(ctx))

			if err != nil {
				return err
			}

			known := current.value

			body := client.UpdateSettingsPut{
				Revision: known.Revision, Channel: known.Channel, Automatic: known.Automatic, Pin: known.Pin,
				TimeZone: known.TimeZone, Windows: known.Windows, BatchSize: &known.BatchSize,
				FailureLimit: &known.FailureLimit, SettleSeconds: &known.SettleSeconds, SnapshotDays: &known.SnapshotDays,
			}

			if channel != "" {
				body.Channel = client.UpdateChannel(channel)
			}

			if automatic != "" {
				body.Automatic = client.UpdatePolicy(automatic)
			}

			if zone != "" {
				body.TimeZone = zone
			}

			if pin != "" {
				body.Pin = &client.UpdatePin{Version: pin, UntilChannelRelease: until}
			}

			if unpin {
				body.Pin = nil
			}

			if len(windows) > 0 || always {
				body.Windows = make([]client.UpdateWindow, len(windows))
			}

			for index, text := range windows {
				if body.Windows[index], err = parseWindow(text); err != nil {
					return err
				}
			}

			for name, target := range map[string]struct {
				given *int
				field **int
			}{
				"batch": {&batch, &body.BatchSize}, "failure-limit": {&failures, &body.FailureLimit},
				"settle-seconds": {&settle, &body.SettleSeconds}, "snapshot-days": {&days, &body.SnapshotDays},
			} {
				if cmd.Flags().Changed(name) {
					*target.field = target.given
				}
			}

			changed, err := fetch[client.UpdateSettings](api.SetUpdateSettings(ctx, body))

			if err != nil {
				return err
			}

			return show(cli, updateSettings, changed)
		})

	flags := cmd.Flags()

	flags.StringVar(&channel, "channel", "", "stable, beta, or alpha")
	flags.StringVar(&automatic, "automatic", "", "off, patch, minor, or all")
	flags.StringVar(&pin, "pin", "", "offer and install only this version")
	flags.BoolVar(&until, "until-channel-release", false, "end the pin once the channel has a higher release")
	flags.BoolVar(&unpin, "no-pin", false, "remove the pin")
	flags.StringVar(&zone, "time-zone", "", "IANA time zone of the windows, such as Australia/Sydney")
	flags.StringArrayVar(&windows, "window", nil, "maintenance window as days@start/length, replacing all windows")
	flags.BoolVar(&always, "no-windows", false, "allow automatic updates at any time")
	flags.IntVar(&batch, "batch", 1, "agents that are replaced at the same time")
	flags.IntVar(&failures, "failure-limit", 1, "failed agents after which a run stops")
	flags.IntVar(&settle, "settle-seconds", 60, "how long updated agents have to stay healthy")
	flags.IntVar(&days, "snapshot-days", 7, "how long database copies are kept")

	cmd.Example = "  runtime update settings set --automatic minor --time-zone Australia/Sydney --window sunday@03:00/2h\n" +
		"  runtime update settings set --window daily@02:30/90m"

	return cmd
}

var weekdays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

// parseWindow reads days@start/length, such as saturday,sunday@03:00/2h. The server checks the time.
func parseWindow(text string) (client.UpdateWindow, error) {
	names, rest, found := strings.Cut(text, "@")
	start, length, limited := strings.Cut(rest, "/")
	duration, err := time.ParseDuration(length)

	if !found || !limited || err != nil || duration < time.Minute {
		return client.UpdateWindow{}, usage("A window looks like saturday,sunday@03:00/2h or daily@03:00/90m.")
	}

	chosen := strings.Split(names, ",")

	if names == "daily" {
		chosen = weekdays
	}

	window := client.UpdateWindow{Start: start, DurationMinutes: int(duration.Minutes())}

	for _, name := range chosen {
		if !slices.Contains(weekdays, name) {
			return client.UpdateWindow{}, usage("The days of a window are daily or names such as monday,thursday.")
		}

		window.Days = append(window.Days, client.UpdateWeekday(name))
	}

	return window, nil
}

func describeWindow(window client.UpdateWindow) string {
	names := make([]string, len(window.Days))

	for index, day := range window.Days {
		names[index] = string(day)
	}

	days := strings.Join(names, ",")

	if len(names) == len(weekdays) {
		days = "daily"
	}

	return fmt.Sprintf("%s@%s/%dm", days, window.Start, window.DurationMinutes)
}
