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

var backups = view[client.Backup]{
	titles: []string{"ID", "INSTANCE", "OWNER", "SOURCE", "STATE", "RUNNING", "SIZE", "PROTECTED", "CREATED"},
	row: func(item client.Backup) []string {
		size := ""

		if item.ArchiveSize != nil {
			size = number(*item.ArchiveSize + valueInt64(item.ManifestSize))
		}

		return []string{
			item.ID.String(), item.InstanceID.String(), string(item.Owner), string(item.Source),
			string(item.State), fmt.Sprint(item.Running), size, fmt.Sprint(item.Protected), moment(item.CreatedAt),
		}
	},
	name: func(item client.Backup) string { return item.ID.String() },
}

func valueInt64(pointer *int64) int64 {
	if pointer == nil {
		return 0
	}

	return *pointer
}

var backupPolicies = view[client.BackupPolicy]{
	titles: []string{"ID", "NAME", "ENABLED", "DAYS", "COUNT", "PROTECT", "SCOPE", "INSTANCE", "SCHEDULE", "NEXT RUN"},
	row: func(item client.BackupPolicy) []string {
		scope, instance, scheduled, next := "", "", "", ""

		if item.ScopeID != nil {
			scope = item.ScopeID.String()
		}

		if item.InstanceID != nil {
			instance = item.InstanceID.String()
		}

		if item.Schedule != nil {
			scheduled = item.Schedule.Cron + " " + item.Schedule.TimeZone

			if !item.Schedule.Enabled {
				scheduled = "disabled"
			}

			if item.Schedule.NextRunAt != nil {
				next = moment(*item.Schedule.NextRunAt)
			}
		}

		return []string{
			item.ID.String(), item.Name, fmt.Sprint(item.Enabled), number(item.RetentionDays),
			number(item.RetentionCount), fmt.Sprint(item.Protect), scope, instance, scheduled, next,
		}
	},
	name: func(item client.BackupPolicy) string { return item.ID.String() },
}

var backupSchedules = view[client.BackupSchedule]{
	titles: []string{"ID", "POLICY", "CRON", "TIME ZONE", "ENABLED", "OVERLAP", "MISSED", "NEXT RUN"},
	row: func(item client.BackupSchedule) []string {
		next := ""

		if item.NextRunAt != nil {
			next = moment(*item.NextRunAt)
		}

		return []string{
			item.ID.String(), item.PolicyID.String(), item.Cron, item.TimeZone, fmt.Sprint(item.Enabled),
			string(item.Overlap), string(item.MissedRun), next,
		}
	},
	name: func(item client.BackupSchedule) string { return item.ID.String() },
}

var backupExemptions = view[client.BackupExemption]{
	titles: []string{"ID", "POLICY", "INSTANCE", "REASON", "ENDS", "AUTHOR"},
	row: func(item client.BackupExemption) []string {
		return []string{
			item.ID.String(), item.PolicyID.String(), item.InstanceName, item.Reason, optional(item.EndsAt), item.Author.Name,
		}
	},
	name: func(item client.BackupExemption) string { return item.ID.String() },
}

var backupRestores = view[client.BackupRestore]{
	titles: []string{"ID", "BACKUP", "INSTANCE", "STATE", "CODE", "CREATED", "DATA KEPT", "UNDO UNTIL"},
	row: func(item client.BackupRestore) []string {
		deadline := ""

		if item.UndoUntil != nil {
			deadline = moment(*item.UndoUntil)
		}

		return []string{
			item.ID.String(), item.BackupID.String(), item.InstanceID.String(), string(item.State),
			optional(item.Code), moment(item.CreatedAt), fmt.Sprint(item.DataKept), deadline,
		}
	},
	name: func(item client.BackupRestore) string { return item.ID.String() },
}

var backupBatches = view[client.BackupBatch]{
	titles: []string{"ID", "ACTION", "STATE", "TARGETS", "FAILED", "CREATED"},
	row: func(item client.BackupBatch) []string {
		failed := 0

		for _, entry := range item.Items {
			if entry.State == client.BackupBatchItemStateFailed || entry.State == client.BackupBatchItemStateRefused {
				failed++
			}
		}

		return []string{
			item.ID.String(), string(item.Action), string(item.State), number(len(item.Items)), number(failed),
			moment(item.CreatedAt),
		}
	},
	name: func(item client.BackupBatch) string { return item.ID.String() },
}

func (cli *console) backups() *cobra.Command {
	return group(
		"backup", "Manage backups, policies, restores, and bulk backup work.",
		cli.backupList(), cli.backupShow(), cli.backupCreate(), cli.backupDelete(),
		cli.backupProtectCommand(true), cli.backupProtectCommand(false), cli.backupRestore(),
		cli.backupImport(), cli.backupHandover(),
		cli.backupRestores(), cli.backupRestoreStatus(), cli.backupAccept(), cli.backupUndo(),
		cli.backupDiscard(), cli.backupSummary(),
		cli.backupPoliciesGroup(), cli.backupBatchesGroup(),
	)
}

func (cli *console) backupList() *cobra.Command {
	var instance, scope, state string
	var protected bool
	var protectedSet bool

	list := listed(cli, "list", "List backups.", 0, backups, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		params := client.ListBackupsParams{}

		if instance != "" {
			id, err := cli.instance(ctx, space, instance, "", "")

			if err != nil {
				return nil, err
			}

			filter := client.InstanceFilter(id)
			params.InstanceID = &filter
		}

		if scope != "" {
			id, err := cli.scope(ctx, space, scope)

			if err != nil {
				return nil, err
			}

			filter := client.ScopeFilter(id)
			params.ScopeID = &filter
		}

		if state != "" {
			chosen := client.ListBackupsParamsState(state)

			if !chosen.Valid() {
				return nil, usage("--state does not know " + state + ".")
			}

			params.State = &chosen
		}

		if protectedSet {
			filter := client.ProtectedFilter(protected)
			params.Protected = &filter
		}

		return func(limit *int, cursor *string) (*http.Response, error) {
			params.Limit, params.Cursor = limit, cursor

			return api.ListBackups(ctx, space, &params)
		}, nil
	})

	list.Flags().StringVar(&instance, "instance", "", "only backups of this instance")
	list.Flags().StringVar(&scope, "scope", "", "only backups of instances in this application, group, or workspace")
	list.Flags().StringVar(&state, "state", "", "only backups in this state")
	list.Flags().BoolVar(&protected, "protected", false, "only protected backups")
	list.PreRun = func(*cobra.Command, []string) {
		protectedSet = true
	}

	return list
}

func (cli *console) backupShow() *cobra.Command {
	return shown(cli, "show <backup>", "Show one backup.", 1, backups,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetBackup(ctx, space, id)
		})
}

func (cli *console) backupCreate() *cobra.Command {
	var label string
	var exclude []string
	var volumes []string
	var protect bool

	create := shown(cli, "create <instance>", "Back up one instance.", 1, backups,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := cli.instance(ctx, space, arguments[0], "", "")

			if err != nil {
				return nil, err
			}

			body := client.CreateInstanceBackupJSONRequestBody{Protect: &protect}

			if label != "" {
				body.Label = &label
			}

			if len(exclude) > 0 {
				body.Exclude = &exclude
			}

			if len(volumes) > 0 {
				body.Volumes = &volumes
			}

			return api.CreateInstanceBackup(ctx, space, id, body)
		})

	create.Flags().StringVar(&label, "label", "", "a note for this backup")
	create.Flags().StringSliceVar(&exclude, "exclude", nil, "path patterns to leave out")
	create.Flags().StringSliceVar(&volumes, "volume", nil, "volume names to include; empty includes every volume")
	create.Flags().BoolVar(&protect, "protect", false, "protect the backup from retention and removal")

	return create
}

func (cli *console) backupDelete() *cobra.Command {
	return removal("delete <backup>", "Delete an unprotected backup.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteBackup(ctx, space, id)
		})
}

func (cli *console) backupProtectCommand(protect bool) *cobra.Command {
	use, short := "protect <backup>", "Protect a backup from retention and removal."

	if !protect {
		use, short = "unprotect <backup>", "Remove protection from a backup."
	}

	return shown(cli, use, short, 1, backups, func(ctx context.Context, arguments []string) (*http.Response, error) {
		id, err := identifier(arguments[0])

		if err != nil {
			return nil, err
		}

		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return api.ProtectBackup(ctx, space, id, client.BackupProtection{Protected: protect})
	})
}

func (cli *console) backupRestore() *cobra.Command {
	var target, instance string
	var confirmUnverified bool

	restore := shown(cli, "restore <backup>", "Restore a backup to an instance.", 1, backupRestores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.BackupRestoreCreate{}

			if target != "" || instance != "" {
				chosen := first(target, instance)
				found, err := cli.instance(ctx, space, chosen, "", "")

				if err != nil {
					return nil, err
				}

				body.InstanceID = &found
			}

			if confirmUnverified {
				body.ConfirmUnverified = &confirmUnverified
			}

			return api.RestoreBackup(ctx, space, id, body)
		})

	restore.Flags().StringVar(&target, "target", "", "the instance that receives the backup")
	restore.Flags().StringVar(&instance, "instance", "", "the instance that receives the backup")
	restore.Flags().BoolVar(&confirmUnverified, "confirm-unverified", false,
		"restore an external backup whose panel record has no checksum")

	return restore
}

func (cli *console) backupImport() *cobra.Command {
	var panel, panelBackupID, serverID, name, checksum, completedAt, profile, key string
	var size int64
	var locked bool
	var ignoredFiles []string

	command := shown(cli, "import <instance>", "Import a Pterodactyl or Pelican backup by reference.", 1, backups,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			instanceID, err := cli.instance(ctx, space, arguments[0], "", "")

			if err != nil {
				return nil, err
			}

			backupID, err := identifier(panelBackupID)

			if err != nil {
				return nil, usage("--panel-backup-id must be a UUID.")
			}

			server, err := identifier(serverID)

			if err != nil {
				return nil, usage("--server-id must be a UUID.")
			}

			completed := time.Now().UTC()

			if completedAt != "" {
				parsed, err := time.Parse(time.RFC3339, completedAt)

				if err != nil {
					return nil, usage("--completed-at must be an RFC 3339 time.")
				}

				completed = parsed
			}

			chosen := client.BackupImportPanel(panel)

			if !chosen.Valid() {
				return nil, usage("--panel must be pterodactyl or pelican.")
			}

			if name == "" {
				name = "Panel backup"
			}

			source, err := cli.importSource(ctx, api, space, profile)

			if err != nil {
				return nil, err
			}

			body := client.BackupImport{
				InstanceID: instanceID, Panel: chosen, PanelBackupID: backupID, ServerID: server,
				Name: name, Size: size, CompletedAt: completed, Profile: source, Key: key,
			}

			if checksum != "" {
				body.Checksum = &checksum
			}

			if locked {
				body.Locked = &locked
			}

			if len(ignoredFiles) > 0 {
				body.IgnoredFiles = &ignoredFiles
			}

			return api.ImportBackup(ctx, space, body)
		})

	command.Flags().StringVar(&panel, "panel", "pterodactyl", "the panel product: pterodactyl or pelican")
	command.Flags().StringVar(&panelBackupID, "panel-backup-id", "", "the backup UUID recorded by the panel")
	command.Flags().StringVar(&serverID, "server-id", "", "the server UUID recorded by the panel")
	command.Flags().StringVar(&name, "name", "", "the backup name recorded by the panel")
	command.Flags().Int64Var(&size, "size", 0, "the archive size recorded by the panel")
	command.Flags().StringVar(&checksum, "checksum", "", "the panel checksum, prefixed sha1: or sha256:")
	command.Flags().StringVar(&completedAt, "completed-at", "", "the completion time in RFC 3339")
	command.Flags().BoolVar(&locked, "locked", false, "protect the record like a locked panel backup")
	command.Flags().StringSliceVar(&ignoredFiles, "ignored-file", nil, "an ignore pattern recorded by the panel")
	command.Flags().StringVar(&profile, "profile", "", "the import source, such as panel or workspace:panel")
	command.Flags().StringVar(&key, "key", "", "the key of the original archive in the import source")

	for _, required := range []string{"panel-backup-id", "server-id", "profile", "key"} {
		if err := command.MarkFlagRequired(required); err != nil {
			panic(err)
		}
	}

	return command
}

func (cli *console) backupHandover() *cobra.Command {
	var profile string

	command := shown(cli, "handover <backup>", "Copy an external panel backup into Runtime backup storage.", 1, backups,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body := client.BackupHandover{}

			if profile != "" {
				body.Profile = &profile
			}

			return api.HandoverBackup(ctx, space, id, body)
		})

	command.Flags().StringVar(&profile, "profile", "", "the backup profile that receives the copy")

	return command
}

func (cli *console) backupRestores() *cobra.Command {
	var instance, backup string

	list := listed(cli, "restores", "List restores.", 0, backupRestores, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		params := client.ListRestoresParams{}

		if instance != "" {
			id, err := cli.instance(ctx, space, instance, "", "")

			if err != nil {
				return nil, err
			}

			filter := client.InstanceFilter(id)
			params.InstanceID = &filter
		}

		if backup != "" {
			id, err := identifier(backup)

			if err != nil {
				return nil, err
			}

			params.BackupID = &id
		}

		return func(*int, *string) (*http.Response, error) {
			return api.ListRestores(ctx, space, &params)
		}, nil
	})

	list.Flags().StringVar(&instance, "instance", "", "only restores of this instance")
	list.Flags().StringVar(&backup, "backup", "", "only restores of this backup")

	return list
}

func (cli *console) backupRestoreStatus() *cobra.Command {
	return shown(cli, "restore-status <restore>", "Show one restore.", 1, backupRestores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetRestore(ctx, space, id)
		})
}

func (cli *console) backupAccept() *cobra.Command {
	return shown(cli, "accept <restore>", "Accept a restored instance and start its undo window.", 1, backupRestores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.AcceptRestore(ctx, space, id)
		})
}

func (cli *console) backupUndo() *cobra.Command {
	var reason string

	command := shown(cli, "undo <restore>", "Put back the data that a restore replaced.", 1, backupRestores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.UndoRestore(ctx, space, id, client.BackupRestoreUndo{Reason: reason})
		})

	command.Long = "Put back the data that a restore replaced, before or after the restore was accepted.\n\n" +
		"The instance stops, and its current data is put aside. Runtime keeps that data for the length\n" +
		"of the undo window and then deletes it."

	command.Flags().StringVar(&reason, "reason", "", "why the restore is undone, for the audit log")

	if err := command.MarkFlagRequired("reason"); err != nil {
		panic(err)
	}

	return command
}

func (cli *console) backupDiscard() *cobra.Command {
	var confirmed bool

	command := shown(cli, "delete-replaced <restore>", "Delete the data a restore or its undo put aside.", 1, backupRestores,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			if !confirmed {
				return nil, usage("This deletes the only copy of the data that was put aside. Repeat the command with --confirm.")
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteRestoreData(ctx, space, id)
		})

	command.Flags().BoolVar(&confirmed, "confirm", false, "confirm that the data cannot be recovered afterwards")

	return command
}

func (cli *console) backupSummary() *cobra.Command {
	var instance, scope string

	summary := leaf("summary", "Count backups and storage used.", 0, func(ctx context.Context, _ []string) error {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return err
		}

		params := client.GetBackupSummaryParams{}

		if instance != "" {
			id, err := cli.instance(ctx, space, instance, "", "")

			if err != nil {
				return err
			}

			filter := client.InstanceFilter(id)
			params.InstanceID = &filter
		}

		if scope != "" {
			id, err := cli.scope(ctx, space, scope)

			if err != nil {
				return err
			}

			filter := client.ScopeFilter(id)
			params.ScopeID = &filter
		}

		response, err := api.GetBackupSummary(ctx, space, &params)

		if err != nil {
			return err
		}

		content, err := receive(response, nil)

		if err != nil {
			return err
		}

		if done, err := cli.structured(content); done {
			return err
		}

		var result client.BackupSummary

		if err := decodeInto(content, &result); err != nil {
			return err
		}

		return cli.table(cli.streams.Output, []string{"METRIC", "VALUE"}, [][]string{
			{"instances", number(result.Instances)}, {"covered", number(result.Covered)},
			{"withoutBackup", number(result.WithoutBackup)}, {"available", number(result.Available)},
			{"failed", number(result.Failed)}, {"inProgress", number(result.InProgress)},
			{"protected", number(result.Protected)}, {"storageBytes", number(result.StorageBytes)},
		})
	})

	summary.Flags().StringVar(&instance, "instance", "", "summarise one instance")
	summary.Flags().StringVar(&scope, "scope", "", "summarise instances in this application, group, or workspace")

	return summary
}

func decodeInto(content []byte, target any) error {
	return json.Unmarshal(content, target)
}

func (cli *console) backupPoliciesGroup() *cobra.Command {
	return group("policies", "Manage shared backup policies, schedules, and exemptions.",
		cli.backupPolicyList(), cli.backupPolicyGet(), cli.backupPolicyCreate(),
		cli.backupPolicyUpdate(), cli.backupPolicyDelete(), cli.backupPolicyPreview(),
		cli.backupExemptionsGroup(), cli.backupSchedulesGroup(),
	)
}

func (cli *console) backupSchedulesGroup() *cobra.Command {
	var cron, timeZone, missedRun, overlap string
	var enabled bool

	get := shown(cli, "get <policy>", "Show a policy's schedule and its next run.", 1, backupSchedules,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetBackupPolicySchedule(ctx, space, id)
		})

	set := shown(cli, "set <policy>", "Set or replace a policy's schedule.", 1, backupSchedules,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			missed := client.BackupMissedRun(missedRun)

			if missedRun == "" {
				missed = client.BackupMissedRunSkip
			}

			shared := client.BackupOverlap(overlap)

			if overlap == "" {
				shared = client.BackupOverlapSkip
			}

			body := client.BackupScheduleInput{
				Cron: cron, TimeZone: timeZone, Enabled: &enabled, MissedRun: &missed, Overlap: &shared,
			}

			return api.PutBackupPolicySchedule(ctx, space, id, body)
		})

	flags := set.Flags()
	flags.StringVar(&cron, "cron", "", "five cron fields")
	flags.StringVar(&timeZone, "time-zone", "UTC", "IANA time zone name")
	flags.StringVar(&missedRun, "missed-run", "skip", "skip or run_once")
	flags.StringVar(&overlap, "overlap", "skip", "skip or cancel")
	flags.BoolVar(&enabled, "enabled", true, "whether the schedule creates backups")

	remove := removal("delete <policy>", "Remove a policy's schedule.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteBackupPolicySchedule(ctx, space, id)
		})

	var count int

	next := leaf("next <policy>", "Preview the next scheduled backups of a policy.", 1,
		func(ctx context.Context, arguments []string) error {
			id, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			result, err := fetch[client.BackupNextRuns](
				api.PreviewBackupPolicySchedule(ctx, space, id,
					&client.PreviewBackupPolicyScheduleParams{Count: &count}),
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

	next.Flags().IntVar(&count, "count", 5, "how many upcoming backups to preview")

	return group("schedule", "Manage a backup policy's schedule.", get, set, remove, next)
}

func (cli *console) backupExemptionsGroup() *cobra.Command {
	return group("exemptions", "Manage exemptions from a backup policy.",
		cli.backupExemptionList(), cli.backupExemptionAdd(), cli.backupExemptionRemove(),
	)
}

func (cli *console) backupPolicyList() *cobra.Command {
	var instance string

	list := listed(cli, "list", "List backup policies.", 0, backupPolicies,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			params := client.ListBackupPoliciesParams{}

			if instance != "" {
				id, err := cli.instance(ctx, space, instance, "", "")

				if err != nil {
					return nil, err
				}

				filter := client.InstanceFilter(id)
				params.InstanceID = &filter
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListBackupPolicies(ctx, space, &params)
			}, nil
		})

	list.Flags().StringVar(&instance, "instance", "", "only policies targeting this instance")

	return list
}

func (cli *console) backupPolicyGet() *cobra.Command {
	return shown(cli, "get <policy>", "Show one backup policy.", 1, backupPolicies,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetBackupPolicy(ctx, space, id)
		})
}

type policyFlags struct {
	name     string
	enabled  bool
	days     int
	count    int
	exclude  []string
	protect  bool
	scope    string
	instance string
	id       string
}

func (flags *policyFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&flags.name, "name", "", "policy name")
	cmd.Flags().BoolVar(&flags.enabled, "enabled", true, "whether the policy applies")
	cmd.Flags().IntVar(&flags.days, "days", 30, "keep backups for at least this many days")
	cmd.Flags().IntVar(&flags.count, "count", 10, "keep at least this many newest backups")
	cmd.Flags().StringSliceVar(&flags.exclude, "exclude", nil, "path patterns to leave out of backups")
	cmd.Flags().BoolVar(&flags.protect, "protect", false, "protect backups this policy creates")
	cmd.Flags().StringVar(&flags.scope, "scope", "", "application, group, or workspace the policy applies to, or . for the whole workspace")
	cmd.Flags().StringVar(&flags.instance, "instance", "", "one instance the policy applies to")
}

func (flags *policyFlags) body(ctx context.Context, cli *console, space uuid.UUID) (client.BackupPolicyInput, error) {
	body := client.BackupPolicyInput{
		Name: flags.name, Enabled: flags.enabled, RetentionDays: flags.days, RetentionCount: flags.count,
		Protect: &flags.protect,
	}

	if len(flags.exclude) > 0 {
		body.Exclude = &flags.exclude
	}

	if flags.instance != "" {
		id, err := cli.instance(ctx, space, flags.instance, "", "")

		if err != nil {
			return body, err
		}

		body.InstanceID = &id
	} else {
		reference := flags.scope

		if reference == "" || reference == "." || reference == "/" {
			workspace, err := fetch[client.Workspace](cli.api.GetWorkspace(ctx, space))

			if err != nil {
				return body, err
			}

			body.ScopeID = &workspace.value.RootScopeID
		} else {
			id, err := cli.scope(ctx, space, reference)

			if err != nil {
				return body, err
			}

			body.ScopeID = &id
		}
	}

	return body, nil
}

func (cli *console) backupPolicyCreate() *cobra.Command {
	flags := &policyFlags{}

	create := shown(cli, "create", "Create a shared backup policy.", 0, backupPolicies,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			body, err := flags.body(ctx, cli, space)

			if err != nil {
				return nil, err
			}

			return api.CreateBackupPolicy(ctx, space, body)
		})

	flags.add(create)

	return create
}

func (cli *console) backupPolicyUpdate() *cobra.Command {
	flags := &policyFlags{}

	update := shown(cli, "update <policy>", "Change a backup policy.", 1, backupPolicies,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			existing, err := fetch[client.BackupPolicy](api.GetBackupPolicy(ctx, space, id))

			if err != nil {
				return nil, err
			}

			body := client.BackupPolicyInput{
				Name: existing.value.Name, Enabled: existing.value.Enabled,
				RetentionDays: existing.value.RetentionDays, RetentionCount: existing.value.RetentionCount,
				Exclude: &existing.value.Exclude, Protect: &existing.value.Protect,
				ScopeID: existing.value.ScopeID, InstanceID: existing.value.InstanceID,
			}

			if flags.name != "" {
				body.Name = flags.name
			}

			if flags.days != 30 {
				body.RetentionDays = flags.days
			}

			if flags.count != 10 {
				body.RetentionCount = flags.count
			}

			if len(flags.exclude) > 0 {
				body.Exclude = &flags.exclude
			}

			if flags.instance != "" || flags.scope != "" {
				changed, err := flags.body(ctx, cli, space)

				if err != nil {
					return nil, err
				}

				body.ScopeID, body.InstanceID = changed.ScopeID, changed.InstanceID
			}

			return api.UpdateBackupPolicy(ctx, space, id, body)
		})

	flags.add(update)

	return update
}

func (cli *console) backupPolicyDelete() *cobra.Command {
	return removal("delete <policy>", "Delete a backup policy.", 1,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteBackupPolicy(ctx, space, id)
		})
}

func (cli *console) backupPolicyPreview() *cobra.Command {
	flags := &policyFlags{}

	preview := leaf("preview", "Preview which instances gain or lose a backup policy.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			body, err := flags.body(ctx, cli, space)

			if err != nil {
				return err
			}

			input := client.BackupPolicyPreviewInput{
				Name: body.Name, Enabled: body.Enabled, RetentionDays: body.RetentionDays,
				RetentionCount: body.RetentionCount, Exclude: body.Exclude, Protect: body.Protect,
				ScopeID: body.ScopeID, InstanceID: body.InstanceID,
			}

			if flags.id != "" {
				id, err := identifier(flags.id)

				if err != nil {
					return err
				}

				input.ID = &id
			}

			result, err := fetch[client.BackupPolicyPreview](api.PreviewBackupPolicy(ctx, space, input))

			if err != nil {
				return err
			}

			if done, err := cli.structured(result.raw); done {
				return err
			}

			rows := [][]string{}

			for _, item := range result.value.Gained {
				rows = append(rows, []string{"+", item.Name, item.ID.String()})
			}

			for _, item := range result.value.Lost {
				rows = append(rows, []string{"-", item.Name, item.ID.String()})
			}

			return cli.table(cli.streams.Output, []string{"CHANGE", "INSTANCE", "ID"}, rows)
		})

	flags.add(preview)
	preview.Flags().StringVar(&flags.id, "id", "", "the existing policy to compare")

	return preview
}

func (cli *console) backupExemptionList() *cobra.Command {
	return listed(cli, "list <policy>", "List exemptions of a backup policy.", 1, backupExemptions,
		func(ctx context.Context, arguments []string) (pager, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ListBackupPolicyExemptions(ctx, space, id)
			}, nil
		})
}

func (cli *console) backupExemptionAdd() *cobra.Command {
	var reason, until string

	add := leaf("add <policy> <instance>", "Excuse one instance from a policy.", 2,
		func(ctx context.Context, arguments []string) error {
			policy, err := identifier(arguments[0])

			if err != nil {
				return err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return err
			}

			instance, err := cli.instance(ctx, space, arguments[1], "", "")

			if err != nil {
				return err
			}

			body := client.BackupExemptionCreate{InstanceID: instance, Reason: reason}

			if until != "" {
				parsed, err := time.Parse(time.RFC3339, until)

				if err != nil {
					return usage("--until must be an RFC 3339 time.")
				}

				body.EndsAt = &parsed
			}

			item, err := fetch[client.BackupExemption](api.CreateBackupPolicyExemption(ctx, space, policy, body))

			if err != nil {
				return err
			}

			return show(cli, backupExemptions, item)
		})

	add.Flags().StringVar(&reason, "reason", "", "why the instance is exempt")
	add.Flags().StringVar(&until, "until", "", "when the exemption ends")

	if err := add.MarkFlagRequired("reason"); err != nil {
		panic(err)
	}

	return add
}

func (cli *console) backupExemptionRemove() *cobra.Command {
	return removal("remove <policy> <exemption>", "Remove a policy exemption.", 2,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			policy, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			exemption, err := identifier(arguments[1])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.DeleteBackupPolicyExemption(ctx, space, policy, exemption)
		})
}

func (cli *console) backupBatchesGroup() *cobra.Command {
	return group("batch", "Back up or restore many instances with a fixed selection.",
		cli.backupBatchCreate(client.BackupBatchCreateActionBackup),
		cli.backupBatchCreate(client.BackupBatchCreateActionRestore),
		cli.backupBatchList(), cli.backupBatchShow(), cli.backupBatchRetry(),
	)
}

func (cli *console) backupBatchCreate(action client.BackupBatchCreateAction) *cobra.Command {
	var scope, backup string
	var allOrNothing bool
	use := "backup <instance...>"
	short := "Back up several instances in one batch."

	if action == client.BackupBatchCreateActionRestore {
		use = "restore <backup> <instance...>"
		short = "Restore one backup onto several instances in one batch."
	}

	create := shown(cli, use, short, 0, backupBatches, func(ctx context.Context, arguments []string) (*http.Response, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		body := client.BackupBatchCreate{Action: action, AllOrNothing: &allOrNothing}
		references := arguments

		if action == client.BackupBatchCreateActionRestore {
			if len(arguments) < 2 {
				return nil, usage("A restore batch needs a backup and at least one instance.")
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			body.BackupID = &id
			references = arguments[1:]
		}

		if len(references) > 0 {
			ids := make([]uuid.UUID, len(references))

			for index, reference := range references {
				found, err := cli.instance(ctx, space, reference, "", "")

				if err != nil {
					return nil, err
				}

				ids[index] = found
			}

			body.InstanceIds = &ids
		}

		if scope != "" {
			id, err := cli.scope(ctx, space, scope)

			if err != nil {
				return nil, err
			}

			body.ScopeID = &id
		}

		if backup != "" && action == client.BackupBatchCreateActionBackup {
			return nil, usage("--backup is only for restore batches.")
		}

		return api.CreateBackupBatch(ctx, space, body)
	})

	create.Flags().StringVar(&scope, "scope", "", "also include every instance in this application, group, or workspace")
	create.Flags().BoolVar(&allOrNothing, "all-or-nothing", false, "refuse the whole batch if any instance fails preflight")

	if action == client.BackupBatchCreateActionRestore {
		create.Flags().StringVar(&backup, "backup", "", "the backup to restore")
	}

	minimum := 1

	if action == client.BackupBatchCreateActionRestore {
		minimum = 2
	}

	create.Args = func(cmd *cobra.Command, arguments []string) error {
		if len(arguments) < minimum {
			return usage("usage: " + cmd.UseLine())
		}

		return nil
	}

	return create
}

func (cli *console) backupBatchList() *cobra.Command {
	return listed(cli, "list", "List backup batches.", 0, backupBatches, func(ctx context.Context, _ []string) (pager, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return func(*int, *string) (*http.Response, error) {
			return api.ListBackupBatches(ctx, space)
		}, nil
	})
}

func (cli *console) backupBatchShow() *cobra.Command {
	return shown(cli, "show <batch>", "Show a batch and its per-instance results.", 1, backupBatches,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.GetBackupBatch(ctx, space, id)
		})
}

func (cli *console) backupBatchRetry() *cobra.Command {
	return shown(cli, "retry <batch>", "Retry the failed or refused items of a batch.", 1, backupBatches,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.RetryBackupBatch(ctx, space, id)
		})
}
