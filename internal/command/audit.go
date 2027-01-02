package command

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
	"github.com/vontask/runtime/internal/ledger"
)

// forever is the retention argument that keeps every record.
const forever = "forever"

var audits = view[client.Audit]{
	titles: []string{"AT", "ACTOR", "ACTION", "OUTCOME", "RESOURCE", "RESOURCE ID"},
	row: func(item client.Audit) []string {
		return []string{
			moment(item.At), auditActor(item), item.Action, string(item.Outcome), item.ResourceKind,
			optional(item.ResourceID),
		}
	},
	name: func(item client.Audit) string { return item.ID.String() },
}

// auditActor names a plugin with its kind and, when present, the person whose call it was.
func auditActor(item client.Audit) string {
	if item.Actor.Kind != client.ActorKindPlugin {
		return item.Actor.Name
	}

	if item.Owner != nil {
		return item.Actor.Name + " (plugin called by " + item.Owner.Name + ")"
	}

	return item.Actor.Name + " (plugin)"
}

var checkpoints = view[client.AuditCheckpoint]{
	titles: []string{"CHAIN", "SEQUENCE", "HASH", "AT", "KEY ID"},
	row: func(item client.AuditCheckpoint) []string {
		return []string{item.Chain, number(item.Sequence), item.Hash, moment(item.At), item.KeyID}
	},
	name: func(item client.AuditCheckpoint) string { return item.Hash },
}

// keys names a key by its value so that --output name writes a file that verify-file accepts.
var keys = view[client.AuditKey]{
	titles: []string{"KEY ID", "ALGORITHM", "PUBLIC KEY"},
	row: func(item client.AuditKey) []string {
		return []string{item.KeyID, item.Algorithm, encodeKey(item)}
	},
	name: encodeKey,
}

var retentions = view[client.AuditRetention]{
	titles: []string{"KEEP DAYS", "CHANGED", "PRUNED THROUGH"},
	row: func(item client.AuditRetention) []string {
		pruned := ""

		if item.Pruned != nil {
			pruned = number(item.Pruned.Sequence)
		}

		return []string{limitName(item), elapsed(item.ChangedAt), pruned}
	},
	name: limitName,
}

var verifications = view[client.AuditVerification]{
	titles: []string{
		"VALID", "INTACT", "CHECKED", "PENDING", "UNPROVEN", "THROUGH", "PRUNED THROUGH", "BREAKS", "PROBLEM", "SEQUENCE",
	},
	row: func(item client.AuditVerification) []string {
		var through, pruned, problem, sequence string
		var breaks int

		if item.Checkpoint != nil {
			through = number(item.Checkpoint.Sequence)
		}

		if item.Pruned != nil {
			pruned = number(item.Pruned.Sequence)
		}

		if item.Problem != nil {
			problem = item.Problem.Code
			sequence = number(item.Problem.Sequence)
		}

		if item.Breaks != nil {
			breaks = len(*item.Breaks)
		}

		return []string{
			strconv.FormatBool(item.Valid), strconv.FormatBool(item.Intact), number(item.Checked), number(item.Pending),
			number(item.Unproven), through, pruned, number(breaks), problem, sequence,
		}
	},
	name: func(item client.AuditVerification) string { return strconv.FormatBool(item.Valid) },
}

var reports = view[ledger.Report]{
	titles: []string{
		"VALID", "INTACT", "COMPLETE", "CHAIN", "RECORDS", "UNPROVEN", "AFTER", "THROUGH", "BREAKS", "PROBLEM",
	},
	row: func(item ledger.Report) []string {
		problem := ""

		if item.Problem != nil {
			problem = item.Problem.Code
		}

		return []string{
			strconv.FormatBool(item.Valid), strconv.FormatBool(item.Intact), strconv.FormatBool(item.Complete), item.Chain,
			number(item.Records), number(item.Unproven), number(item.After), number(item.Through),
			number(len(item.Breaks)), problem,
		}
	},
	name: func(item ledger.Report) string { return strconv.FormatBool(item.Valid) },
}

var healths = view[client.AuditHealth]{
	titles: []string{"HEALTHY", "PENDING", "LAG SECONDS", "BROKEN CHAINS", "FAILED CHECKS", "LOST REFUSALS", "FAILING DESTINATIONS"},
	row: func(item client.AuditHealth) []string {
		return []string{
			strconv.FormatBool(item.Healthy), number(item.PendingRecords), number(item.SealingLagSeconds),
			number(item.BrokenChains), number(item.VerificationFailures), number(item.LostRefusals),
			number(item.FailingDestinations),
		}
	},
	name: func(item client.AuditHealth) string { return strconv.FormatBool(item.Healthy) },
}

// readKey accepts the key as audit key prints it, either on its own or as the JSON that describes it.
func readKey(content []byte) string {
	var item client.AuditKey

	if json.Unmarshal(content, &item) == nil && len(item.PublicKey) > 0 {
		return encodeKey(item)
	}

	return string(content)
}

func encodeKey(item client.AuditKey) string {
	return base64.StdEncoding.EncodeToString(item.PublicKey)
}

func limitName(item client.AuditRetention) string {
	if item.Days == nil {
		return forever
	}

	return number(*item.Days)
}

// selection holds the filters shared by listing and exporting.
type selection struct {
	installation bool

	principal, resource, scope string

	group, instance string

	env, kind, verb string

	outcome, request string

	from, to string
}

func (choice *selection) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	bindInstallation(cmd, &choice.installation)

	flags.StringVar(&choice.principal, "principal", "", "only actions by this principal ID or their tokens")
	flags.StringVar(&choice.kind, "actor-kind", "", "only user, token, agent, integration, plugin, system, or unknown")
	flags.StringVar(&choice.resource, "resource", "", "only actions on this resource ID")
	flags.StringVar(&choice.verb, "action", "", "only this action, such as grant.created")
	flags.StringVar(&choice.outcome, "outcome", "", "only succeeded, failed, or denied")
	flags.StringVar(&choice.scope, "scope", "", "only this application, group, or workspace and everything beneath it")
	flags.StringVar(&choice.group, "group", "", "only this group and everything in it, also what is included")
	flags.StringVar(&choice.instance, "instance", "", "only this instance ID and its operations")
	flags.StringVar(&choice.env, "env", "", "only this environment")
	flags.StringVar(&choice.request, "request", "", "only this request ID")
	flags.StringVar(&choice.from, "from", "", "earliest time, such as 2026-01-31T00:00:00Z")
	flags.StringVar(&choice.to, "to", "", "first time to leave out")
}

func bindInstallation(cmd *cobra.Command, target *bool) {
	cmd.Flags().BoolVar(target, "installation", false, "use the installation's records, such as sign-ins")
}

// resolve turns the flags into parameters. Listing and installation parameters are subsets of an export's.
func (choice *selection) resolve(
	ctx context.Context,
	cli *console,
	space uuid.UUID,
) (client.ExportAuditsParams, error) {
	params := client.ExportAuditsParams{}

	if choice.installation && (choice.scope != "" || choice.env != "" || choice.group != "" || choice.instance != "") {
		return params, usage("Installation records belong to no application, group, or workspace, and to no instance or environment.")
	}

	for _, flag := range []struct {
		value string

		target **uuid.UUID
	}{{choice.principal, &params.PrincipalID}, {choice.resource, &params.ResourceID}, {choice.instance, &params.InstanceID}} {
		if flag.value == "" {
			continue
		}

		found, err := identifier(flag.value)

		if err != nil {
			return params, err
		}

		*flag.target = &found
	}

	for _, flag := range []struct {
		name, value string

		target **time.Time
	}{{"from", choice.from, &params.From}, {"to", choice.to, &params.To}} {
		if flag.value == "" {
			continue
		}

		parsed, err := time.Parse(time.RFC3339, flag.value)

		if err != nil {
			return params, usage("--" + flag.name + " must be a time such as 2026-01-31T00:00:00Z")
		}

		*flag.target = &parsed
	}

	if choice.kind != "" {
		params.ActorKind = new(client.ActorKind(choice.kind))
	}

	if choice.outcome != "" {
		params.Outcome = new(client.AuditOutcome(choice.outcome))
	}

	if choice.verb != "" {
		params.Action = &choice.verb
	}

	if choice.request != "" {
		params.RequestID = &choice.request
	}

	var err error

	if choice.group != "" {
		if params.GroupID, _, err = cli.filters(ctx, space, choice.group, ""); err != nil {
			return params, err
		}
	}

	params.ScopeID, params.EnvironmentID, err = cli.filters(ctx, space, choice.scope, choice.env)

	return params, err
}

// ledgerSpace connects and returns the chosen workspace, or no workspace for the installation.
func (cli *console) ledgerSpace(ctx context.Context, installation bool) (*client.Client, uuid.UUID, error) {
	if !installation {
		return cli.scoped(ctx)
	}

	api, err := cli.connect()

	return api, uuid.Nil, err
}

func (cli *console) audit() *cobra.Command {
	return group(
		"audit", "Read, export, and verify the audit history.",
		cli.auditListing(), cli.auditExport(), cli.auditVerification(), cli.auditInspection(), cli.auditCheckpoint(),
		cli.auditKey(), cli.auditRetention(), cli.auditHealth(), cli.auditRestart(), cli.auditDestinations(),
	)
}

func (cli *console) auditListing() *cobra.Command {
	var choice selection

	cmd := listed(cli, "list", "List audit records, newest first.", 0, audits,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.ledgerSpace(ctx, choice.installation)

			if err != nil {
				return nil, err
			}

			chosen, err := choice.resolve(ctx, cli, space)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				if choice.installation {
					return api.ListInstallationAudits(ctx, &client.ListInstallationAuditsParams{
						Limit: limit, Cursor: cursor, PrincipalID: chosen.PrincipalID, ResourceID: chosen.ResourceID,
						ActorKind: chosen.ActorKind, Action: chosen.Action, Outcome: chosen.Outcome,
						RequestID: chosen.RequestID, From: chosen.From, To: chosen.To,
					})
				}

				return api.ListAudits(ctx, space, &client.ListAuditsParams{
					Limit: limit, Cursor: cursor, PrincipalID: chosen.PrincipalID, ResourceID: chosen.ResourceID,
					ActorKind: chosen.ActorKind, Action: chosen.Action, Outcome: chosen.Outcome,
					ScopeID: chosen.ScopeID, EnvironmentID: chosen.EnvironmentID, RequestID: chosen.RequestID,
					GroupID: chosen.GroupID, InstanceID: chosen.InstanceID, From: chosen.From, To: chosen.To,
				})
			}, nil
		})

	choice.bind(cmd)

	return cmd
}

func (cli *console) auditExport() *cobra.Command {
	var choice selection
	var after int64
	var path string

	var cmd *cobra.Command

	cmd = leaf("export", "Export sealed audit records as signed NDJSON.", 0,
		func(ctx context.Context, _ []string) error {
			api, space, err := cli.ledgerSpace(ctx, choice.installation)

			if err != nil {
				return err
			}

			chosen, err := choice.resolve(ctx, cli, space)

			if err != nil {
				return err
			}

			chosen.After = changed(cmd, "after", &after)

			return cli.saveStream(path, func() (*http.Response, error) {
				if choice.installation {
					return api.ExportInstallationAudits(ctx, &client.ExportInstallationAuditsParams{
						After: chosen.After, PrincipalID: chosen.PrincipalID, ResourceID: chosen.ResourceID,
						ActorKind: chosen.ActorKind, Action: chosen.Action, Outcome: chosen.Outcome,
						RequestID: chosen.RequestID, From: chosen.From, To: chosen.To,
					})
				}

				return api.ExportAudits(ctx, space, &chosen)
			})
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	choice.bind(cmd)
	cmd.Flags().Int64Var(&after, "after", 0, "continue after this sequence")
	cmd.Flags().StringVar(&path, "file", "", "new file to write (default standard output)")

	return cmd
}

// saveStream copies a response of any size to a new file, or to standard output without a path. It creates the file
// before sending, because the server records every export, and removes it when the response is cut short.
func (cli *console) saveStream(path string, send func() (*http.Response, error)) (result error) {
	output := cli.streams.Output

	if path != "" {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)

		if err != nil {
			return usage(err.Error())
		}

		output = file

		defer func() {
			result = errors.Join(result, file.Close())

			if result != nil {
				_ = os.Remove(path)
			}
		}()
	}

	response, err := send()

	if err != nil {
		return err
	}

	if response.StatusCode != http.StatusOK {
		return discard(response, nil)
	}

	defer response.Body.Close()

	if _, err := io.Copy(output, response.Body); err != nil {
		return fmt.Errorf("the output is incomplete: %w", err)
	}

	return nil
}

func (cli *console) auditVerification() *cobra.Command {
	var installation bool
	var path string

	cmd := leaf("verify", "Recalculate the audit chain on the server.", 0, func(ctx context.Context, _ []string) error {
		var sequence *int64
		var hash *string

		known, err := cli.savedCheckpoint(path)

		if err != nil {
			return err
		}

		api, space, err := cli.ledgerSpace(ctx, installation)

		if err != nil {
			return err
		}

		if known != nil {
			chain := ledger.Installation

			if !installation {
				chain = space.String()
			}

			if known.Chain != chain {
				return usage("The checkpoint belongs to another audit log.")
			}

			sequence, hash = &known.Sequence, new(known.Hash.String())
		}

		var result record[client.AuditVerification]

		if installation {
			result, err = fetch[client.AuditVerification](api.VerifyInstallationAudits(
				ctx, &client.VerifyInstallationAuditsParams{Sequence: sequence, Hash: hash},
			))
		} else {
			result, err = fetch[client.AuditVerification](api.VerifyAudits(
				ctx, space, &client.VerifyAuditsParams{Sequence: sequence, Hash: hash},
			))
		}

		if err != nil {
			return err
		}

		if err := show(cli, verifications, result); err != nil {
			return err
		}

		if result.value.Breaks != nil {
			for _, found := range *result.value.Breaks {
				cli.broken(found.Segment, found.Code, found.Sequence, found.Actor, found.At, optional(found.Reason))
			}
		}

		if result.value.Valid {
			return nil
		}

		problem := client.AuditProblem{Code: "unknown", Message: "The server gave no reason."}

		if result.value.Problem != nil {
			problem = *result.value.Problem
		}

		return unproven(problem.Code, problem.Sequence, problem.Message)
	})

	cmd.Annotations = map[string]string{annotationWatch: "true"}

	bindInstallation(cmd, &installation)
	bindCheckpoint(cmd, &path)

	return cmd
}

func bindCheckpoint(cmd *cobra.Command, target *string) {
	cmd.Flags().StringVar(target, "checkpoint", "", "file with a checkpoint saved earlier as JSON")
}

// broken says on standard error that an earlier break was accepted, because the log is valid in spite of it.
func (cli *console) broken(segment int64, code string, sequence int64, actor string, at time.Time, reason string) {
	if reason == "" {
		reason = "no reason was given"
	}

	cli.note("Segment %d starts after a break (%s at sequence %d), accepted by %s on %s: %s",
		segment, code, sequence, actor, moment(at), reason)
}

func unproven(code string, sequence int64, message string) error {
	if sequence > 0 {
		message = fmt.Sprintf("Sequence %d: %s", sequence, message)
	}

	return &failure{
		Code: "verification_failed", Message: "The audit history is not intact. " + message,
		Details: map[string]any{"problem": code, "sequence": sequence}, exit: exitFailed,
	}
}

// savedCheckpoint reads what the checkpoint command printed as JSON. It returns nil without a path.
func (cli *console) savedCheckpoint(path string) (*ledger.Checkpoint, error) {
	if path == "" {
		return nil, nil
	}

	var checkpoint ledger.Checkpoint

	content, err := cli.source(path)

	if err != nil {
		return nil, err
	}

	if json.Unmarshal(content, &checkpoint) != nil || checkpoint.Sequence <= 0 {
		return nil, usage("The checkpoint file must hold the JSON printed by audit checkpoint.")
	}

	return &checkpoint, nil
}

func (cli *console) auditInspection() *cobra.Command {
	var key, path string

	cmd := leaf("verify-file <file>", "Verify an export without a server.", 1,
		func(_ context.Context, arguments []string) error {
			if key == "" {
				return usage("Name the public key with --key-file. Save the output of audit key, with --output name or json.")
			}

			content, err := cli.source(key)

			if err != nil {
				return err
			}

			public, err := ledger.Parse(readKey(content))

			if err != nil {
				return usage(err.Error())
			}

			known, err := cli.savedCheckpoint(path)

			if err != nil {
				return err
			}

			if known != nil && !public.Accepts(*known, ledger.PurposeHead, known.Chain) {
				return usage("The key did not sign the checkpoint.")
			}

			file, err := os.Open(arguments[0])

			if err != nil {
				return usage(err.Error())
			}

			defer file.Close()

			report, err := ledger.Verify(file, public, known)

			if err != nil {
				return usage(err.Error())
			}

			if known != nil && (!report.Complete || report.Chain != known.Chain) {
				return usage("Only a complete export of the same audit log can be compared with the checkpoint.")
			}

			raw, err := encode(report)

			if err != nil {
				return err
			}

			if err := show(cli, reports, record[ledger.Report]{value: report, raw: raw}); err != nil {
				return err
			}

			for _, found := range report.Breaks {
				cli.broken(found.Segment, found.Code, found.Sequence, found.Actor.Name, found.At, found.Reason)
			}

			if report.Problem != nil {
				return unproven(report.Problem.Code, report.Problem.Sequence, report.Problem.Message)
			}

			if !report.Complete {
				cli.note("The file is unaltered, but it holds selected records and may leave others out.")
			}

			return nil
		})

	cmd.Annotations = map[string]string{annotationStream: "true"}

	bindCheckpoint(cmd, &path)
	cmd.Flags().StringVar(&key, "key-file", "", "file with the installation's public key")

	return cmd
}

func (cli *console) auditCheckpoint() *cobra.Command {
	var installation bool

	cmd := shown(cli, "checkpoint", "Show the signed checkpoint of the newest sealed record.", 0, checkpoints,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.ledgerSpace(ctx, installation)

			if err != nil {
				return nil, err
			}

			if installation {
				return api.GetInstallationCheckpoint(ctx)
			}

			return api.GetCheckpoint(ctx, space)
		})

	bindInstallation(cmd, &installation)

	return cmd
}

func (cli *console) auditKey() *cobra.Command {
	return shown(cli, "key", "Show the public key that verifies exports and checkpoints.", 0, keys,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, err := cli.connect()

			if err != nil {
				return nil, err
			}

			return api.GetAuditKey(ctx)
		})
}

func (cli *console) auditRetention() *cobra.Command {
	var installation bool

	get := shown(cli, "get", "Show how long audit records are kept.", 0, retentions,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			api, space, err := cli.ledgerSpace(ctx, installation)

			if err != nil {
				return nil, err
			}

			if installation {
				return api.GetInstallationRetention(ctx)
			}

			return api.GetRetention(ctx, space)
		})

	set := shown(cli, "set <days|forever>", "Set how long to keep records. Older ones are deleted.", 1, retentions,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			var body client.AuditRetentionPut

			if arguments[0] != forever {
				days, err := strconv.Atoi(arguments[0])

				if err != nil {
					return nil, usage("Give a number of days, or forever.")
				}

				body.Days = &days
			}

			api, space, err := cli.ledgerSpace(ctx, installation)

			if err != nil {
				return nil, err
			}

			if installation {
				return api.SetInstallationRetention(ctx, body)
			}

			return api.SetRetention(ctx, space, body)
		})

	bindInstallation(get, &installation)
	bindInstallation(set, &installation)

	return group("retention", "Manage how long audit records are kept.", get, set)
}

func (cli *console) auditHealth() *cobra.Command {
	return leaf("health", "Show whether auditing needs attention.", 0, func(ctx context.Context, _ []string) error {
		api, err := cli.connect()

		if err != nil {
			return err
		}

		result, err := fetch[client.AuditHealth](api.GetAuditHealth(ctx))

		if err != nil {
			return err
		}

		if err := show(cli, healths, result); err != nil || result.value.Healthy {
			return err
		}

		return &failure{Code: "audit_unhealthy", Message: "Auditing needs attention.", exit: exitFailed}
	})
}
