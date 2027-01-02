package command

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var recoveryOverviews = view[client.RecoveryOverview]{
	titles: []string{"MODE", "SCHEDULE", "TIME ZONE", "NEXT", "KEEP", "RECOVERY KEYS", "DESTINATIONS", "OVERDUE"},
	row: func(item client.RecoveryOverview) []string {
		return []string{
			string(item.Settings.Mode), item.Settings.Schedule, item.Settings.TimeZone, elapsed(item.Settings.NextRunAt),
			number(item.Settings.Keep), number(len(item.Recipients)), number(len(item.Destinations)), fmt.Sprint(item.Overdue),
		}
	},
	name: func(item client.RecoveryOverview) string { return string(item.Settings.Mode) },
}

var recoveryRuns = view[client.RecoveryRun]{
	titles: []string{"RUN", "BACKUP", "DESTINATION", "CAUSE", "STATE", "TOTAL BYTES", "SENT BYTES", "CREATED", "MESSAGE"},
	row: func(item client.RecoveryRun) []string {
		return []string{
			item.ID.String(), optional(item.BackupID), string(item.Destination), string(item.Cause), string(item.State),
			optional(item.TotalBytes), optional(item.SentBytes), moment(item.CreatedAt), optional(item.Message),
		}
	},
	name: func(item client.RecoveryRun) string { return item.ID.String() },
}

func (cli *console) recoveryCommand() *cobra.Command {
	status := leaf("status", "Show the settings, the destinations, and what puts the backups at risk.", 0,
		func(ctx context.Context, _ []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			found, err := fetch[client.RecoveryOverview](api.GetRecovery(ctx))

			if err != nil {
				return err
			}

			for _, notice := range found.value.Notices {
				cli.note("%s: %s", notice.Code, notice.Message)
			}

			return show(cli, recoveryOverviews, found)
		})

	list := listed(cli, "list", "List past and present backups of the control plane, newest first.", 0, recoveryRuns,
		func(ctx context.Context, _ []string) (pager, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListRecoveryBackups(ctx, &client.ListRecoveryBackupsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	start := leaf("start", "Back up the control plane to every destination of the server now.", 0,
		func(ctx context.Context, _ []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			queued, err := collect[client.RecoveryRun](0, func(_ *int, _ *string) (*http.Response, error) {
				return api.StartRecoveryBackup(ctx)
			})

			if err != nil {
				return err
			}

			return present(cli, recoveryRuns, queued)
		})

	return group("recovery", "Back up the control plane itself. Needs an installation administrator.",
		status, list, start, cli.reportRecovery(), cli.changeRecovery())
}

func (cli *console) reportRecovery() *cobra.Command {
	var reference, message string
	var size int64

	cmd := shown(cli, "report <succeeded|failed>", "Report how a backup by another tool ended.", 1, recoveryRuns,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			body := client.RecoveryReport{Outcome: client.RecoveryReportOutcome(arguments[0])}

			if reference != "" {
				body.Reference = &reference
			}

			if message != "" {
				body.Message = &message
			}

			if size > 0 {
				body.SizeBytes = &size
			}

			return api.ReportRecoveryBackup(ctx, body)
		})

	cmd.Flags().StringVar(&reference, "reference", "", "what the tool calls the backup")
	cmd.Flags().StringVar(&message, "message", "", "why it failed, without secrets")
	cmd.Flags().Int64Var(&size, "size", 0, "size in bytes")

	return cmd
}

// changeRecovery changes only what is named. The revision that it has read protects what somebody else changes.
func (cli *console) changeRecovery() *cobra.Command {
	var mode, schedule, zone string
	var keep, overdue int

	cmd := leaf("set", "Change the settings that are named and keep the others.", 0,
		func(ctx context.Context, _ []string) error {
			api, err := cli.connect()

			if err != nil {
				return err
			}

			current, err := fetch[client.RecoveryOverview](api.GetRecovery(ctx))

			if err != nil {
				return err
			}

			known := current.value.Settings

			body := client.RecoverySettingsPut{
				Revision: known.Revision, Mode: known.Mode, Schedule: cmp.Or(schedule, known.Schedule),
				TimeZone: cmp.Or(zone, known.TimeZone), Keep: cmp.Or(keep, known.Keep),
				OverdueHours: cmp.Or(overdue, known.OverdueHours),
			}

			if mode != "" {
				body.Mode = client.RecoveryMode(mode)
			}

			changed, err := fetch[client.RecoveryOverview](api.SetRecoverySettings(ctx, body))

			if err != nil {
				return err
			}

			return show(cli, recoveryOverviews, changed)
		})

	flags := cmd.Flags()

	flags.StringVar(&mode, "mode", "", "managed, external, or disabled")
	flags.StringVar(&schedule, "cron", "", "cron expression with five fields")
	flags.StringVar(&zone, "time-zone", "", "IANA time zone of the schedule, such as Australia/Sydney")
	flags.IntVar(&keep, "keep", 0, "successful backups to keep at each destination")
	flags.IntVar(&overdue, "overdue-hours", 0, "hours after the last success when a backup counts as overdue")

	cmd.Example = "  runtime recovery set --mode managed --cron '0 3 * * 0' --time-zone Australia/Sydney --keep 3"

	return cmd
}
