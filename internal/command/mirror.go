package command

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

var mirrors = view[client.Mirror]{
	titles: []string{
		"URL", "BRANCH", "STATE", "MIRRORED", "PUBLISHED", "WITHHELD", "COMMIT", "CHECKED", "NEXT ATTEMPT", "PROBLEM",
		"PUBLIC KEY",
	},
	row: func(item client.Mirror) []string {
		problem, key := optional(item.Code), ""

		// The commit is what accepting a divergence has to name.
		if item.Divergence != nil {
			problem = string(item.Divergence.Code) + " " + item.Divergence.Commit
		}

		if item.Credential != nil {
			key = optional(item.Credential.PublicKey)
		}

		return []string{
			item.URL, item.Branch, string(item.State), number(item.MirroredRevision), number(item.PublishedRevision),
			number(item.WithheldEntries), optional(item.Commit), elapsed(item.CheckedAt), optional(item.NextAttemptAt),
			problem, key,
		}
	},
	name: func(item client.Mirror) string { return item.ID.String() },
}

// hostKeys prints the key as its name, so that a script can pass it on after a person has compared the fingerprints.
var hostKeys = view[client.MirrorHostKey]{
	titles: []string{"ALGORITHM", "FINGERPRINT", "PUBLIC KEY"},
	row: func(item client.MirrorHostKey) []string {
		return []string{item.Algorithm, item.Fingerprint, item.PublicKey}
	},
	name: func(item client.MirrorHostKey) string { return item.PublicKey },
}

var mirrorTests = view[client.MirrorTest]{
	titles: []string{"PASSED", "STEPS", "PROBLEM"},
	row: func(item client.MirrorTest) []string {
		var steps []string
		var problem string

		for _, step := range item.Steps {
			steps = append(steps, string(step.Name)+":"+string(step.Outcome))

			if step.Message != nil {
				problem = *step.Message
			}
		}

		return []string{strconv.FormatBool(item.Passed), strings.Join(steps, ","), problem}
	},
	name: func(item client.MirrorTest) string { return strconv.FormatBool(item.Passed) },
}

var mirrorOmissions = view[client.MirrorOmission]{
	titles: []string{"KIND", "PATH", "REASON", "SCOPE ID", "ENVIRONMENT ID", "ENTRY ID", "TEMPLATE ID", "VERSION"},
	row: func(item client.MirrorOmission) []string {
		return []string{
			string(item.Kind), item.Path, string(item.Reason), item.ScopeID.String(), optional(item.EnvironmentID),
			optional(item.EntryID), optional(item.TemplateID), optional(item.Version),
		}
	},
	name: func(item client.MirrorOmission) string { return item.Path },
}

var mirrorRecoveries = view[client.MirrorRecovery]{
	titles: []string{
		"ID", "STATE", "DRY RUN", "COMMIT", "TOTAL", "APPLIED", "MISSING", "SKIPPED", "FAILED", "DRAFT ID", "PROBLEM",
		"CREATED",
	},
	row: func(item client.MirrorRecovery) []string {
		return []string{
			item.ID.String(), string(item.State), strconv.FormatBool(item.DryRun), optional(item.Commit),
			number(item.Total), number(item.Applied), number(item.Missing), number(item.Skipped), number(item.Failed),
			optional(item.DraftID), optional(item.Message), moment(item.CreatedAt),
		}
	},
	name: func(item client.MirrorRecovery) string { return item.ID.String() },
}

var mirrorItems = view[client.MirrorRecoveryItem]{
	titles: []string{"KIND", "NAME", "SCOPE", "ENVIRONMENT", "ACTION", "STATUS", "USES", "DIGEST", "MESSAGE"},
	row: func(item client.MirrorRecoveryItem) []string {
		return []string{
			string(item.Kind), item.Name, item.ScopePath, optional(item.Environment), string(item.Action),
			string(item.Status), optional(item.Uses), optional(item.Digest), optional(item.Message),
		}
	},
	name: func(item client.MirrorRecoveryItem) string { return item.Name },
}

func (cli *console) mirror() *cobra.Command {
	get := shown(cli, "get", "Show the mirror and how far it has come.", 0, mirrors, cli.mirrored(
		func(ctx context.Context, api *client.Client, space uuid.UUID) (*http.Response, error) {
			return api.GetMirror(ctx, space)
		}))

	remove := removal("delete", "Stop mirroring and forget the repository. Its content stays.", 0, cli.mirrored(
		func(ctx context.Context, api *client.Client, space uuid.UUID) (*http.Response, error) {
			return api.DeleteMirror(ctx, space)
		}))

	test := shown(cli, "test", "Check the repository without writing to it.", 0, mirrorTests, cli.mirrored(
		func(ctx context.Context, api *client.Client, space uuid.UUID) (*http.Response, error) {
			return api.TestMirror(ctx, space)
		}))

	retry := shown(cli, "sync", "Try again now instead of waiting for the next attempt.", 0, mirrors, cli.mirrored(
		func(ctx context.Context, api *client.Client, space uuid.UUID) (*http.Response, error) {
			return api.SyncMirror(ctx, space)
		}))

	accept := shown(
		cli, "accept <commit>", "Continue on top of a commit that Runtime did not expect.", 1, mirrors,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.AcceptMirrorDivergence(ctx, space, client.MirrorAcceptance{Commit: arguments[0]})
		},
	)

	scan := listed(cli, "scan-host <url>", "Ask an SSH host for its keys without trusting them.", 1, hostKeys,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(*int, *string) (*http.Response, error) {
				return api.ScanMirrorHost(ctx, space, client.MirrorHostScan{URL: arguments[0]})
			}, nil
		})

	withheld := listed(cli, "withheld", "List what the newest commit names without its content.", 0, mirrorOmissions,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListMirrorOmissions(ctx, space, &client.ListMirrorOmissionsParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	return group(
		"mirror", "Copy published configuration to a Git repository, and recover from it.",
		get, cli.mirrorCreate(), cli.mirrorUpdate(), remove, scan, test, retry, accept, withheld, cli.mirrorRecovery(),
	)
}

// mirrored sends a request that needs nothing but the workspace.
func (cli *console) mirrored(
	send func(ctx context.Context, api *client.Client, space uuid.UUID) (*http.Response, error),
) request {
	return func(ctx context.Context, _ []string) (*http.Response, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		return send(ctx, api, space)
	}
}

// entrance holds the flags of a credential. Secrets come from files or standard input and never from an argument.
type entrance struct {
	username string

	token string

	key string

	generate bool
}

func (entrance *entrance) bind(cmd *cobra.Command) {
	flags := cmd.Flags()

	flags.StringVar(&entrance.token, "token-file", "", "file holding the token for an HTTPS address, or - for standard input")
	flags.StringVar(&entrance.username, "username", "", "user name that goes with the token (default git)")
	flags.StringVar(&entrance.key, "key-file", "", "file holding an SSH private key, or - for standard input")
	flags.BoolVar(&entrance.generate, "generate-key", false, "let Runtime generate the SSH key and print its public half")

	cmd.MarkFlagsMutuallyExclusive("token-file", "key-file", "generate-key")
}

// read returns nil when no flag chooses a credential.
func (cli *console) read(ctx context.Context, entrance *entrance) (*client.MirrorCredentialInput, error) {
	switch {
	case entrance.token != "":
		token, err := cli.payload(ctx, entrance.token)

		if err != nil {
			return nil, err
		}

		token = strings.TrimRight(token, "\r\n")
		input := &client.MirrorCredentialInput{Kind: client.MirrorCredentialToken, Token: &token}

		if entrance.username != "" {
			input.Username = &entrance.username
		}

		return input, nil
	case entrance.key != "":
		key, err := cli.payload(ctx, entrance.key)

		if err != nil {
			return nil, err
		}

		return &client.MirrorCredentialInput{Kind: client.MirrorCredentialSSHKey, PrivateKey: &key}, nil
	case entrance.generate:
		return &client.MirrorCredentialInput{Kind: client.MirrorCredentialSSHKey}, nil
	default:
		return nil, nil
	}
}

func (cli *console) mirrorCreate() *cobra.Command {
	var branch string
	var hosts []string
	var enabled, included bool

	entrance := &entrance{}

	cmd := shown(cli, "create <url>", "Copy the published configuration to a Git repository.", 1, mirrors,
		func(ctx context.Context, arguments []string) (*http.Response, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			credential, err := cli.read(ctx, entrance)

			if err != nil {
				return nil, err
			}

			if credential == nil {
				return nil, usage("Give --token-file for an HTTPS address, or --key-file or --generate-key for an SSH address.")
			}

			body := client.MirrorCreate{
				URL: arguments[0], Branch: &branch, Enabled: &enabled, IncludeAllowed: &included, Credential: *credential,
			}

			if len(hosts) > 0 {
				body.HostKeys = &hosts
			}

			return api.CreateMirror(ctx, space, body)
		})

	entrance.bind(cmd)

	cmd.Flags().StringVar(&branch, "branch", "main", "branch that nothing else writes to")
	cmd.Flags().StringArrayVar(&hosts, "host-key", nil, "key of the SSH host as printed by scan-host, for each one you trust")
	cmd.Flags().BoolVar(&enabled, "enabled", false, "begin to copy at once")
	cmd.Flags().BoolVar(&included, "include-allowed", false, "copy content whose credentials somebody allowed")

	cmd.Example = "  runtime mirror create git@github.com:studio/mirror.git --generate-key --host-key \"ssh-ed25519 AAAA...\""

	return cmd
}

func (cli *console) mirrorUpdate() *cobra.Command {
	var address, branch string
	var hosts []string
	var enabled, included bool

	var cmd *cobra.Command

	entrance := &entrance{}

	cmd = shown(cli, "update", "Enable, disable, or redirect the mirror, or replace its credential.", 0, mirrors,
		func(ctx context.Context, _ []string) (*http.Response, error) {
			credential, err := cli.read(ctx, entrance)

			if err != nil {
				return nil, err
			}

			body := client.MirrorUpdate{
				URL: changed(cmd, "url", &address), Branch: changed(cmd, "branch", &branch),
				HostKeys: changed(cmd, "host-key", &hosts), Enabled: changed(cmd, "enabled", &enabled),
				IncludeAllowed: changed(cmd, "include-allowed", &included), Credential: credential,
			}

			if body == (client.MirrorUpdate{}) {
				return nil, usage("Give at least one property to change.")
			}

			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return api.UpdateMirror(ctx, space, body)
		})

	entrance.bind(cmd)

	cmd.Flags().StringVar(&address, "url", "", "new address, which discards a stored token")
	cmd.Flags().StringVar(&branch, "branch", "", "new branch, which gets the whole history")
	cmd.Flags().StringArrayVar(&hosts, "host-key", nil, "keys of the SSH host, replacing the stored ones")
	cmd.Flags().BoolVar(&enabled, "enabled", false, "whether configuration is copied, as --enabled or --enabled=false")
	cmd.Flags().BoolVar(&included, "include-allowed", false, "whether content with an allowed credential is copied")

	return cmd
}

// recovery sends a request about one recovery.
func (cli *console) recovery(
	send func(ctx context.Context, api *client.Client, space uuid.UUID, id uuid.UUID) (*http.Response, error),
) request {
	return func(ctx context.Context, arguments []string) (*http.Response, error) {
		api, space, err := cli.scoped(ctx)

		if err != nil {
			return nil, err
		}

		id, err := identifier(arguments[0])

		if err != nil {
			return nil, err
		}

		return send(ctx, api, space, id)
	}
}

func (cli *console) mirrorRecovery() *cobra.Command {
	var skipMissing bool

	list := listed(cli, "list", "List recoveries, newest first.", 0, mirrorRecoveries,
		func(ctx context.Context, _ []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				return api.ListMirrorRecoveries(ctx, space, &client.ListMirrorRecoveriesParams{Limit: limit, Cursor: cursor})
			}, nil
		})

	get := shown(cli, "get <recovery>", "Show a recovery and its counts.", 1, mirrorRecoveries, cli.recovery(
		func(ctx context.Context, api *client.Client, space uuid.UUID, id uuid.UUID) (*http.Response, error) {
			return api.GetMirrorRecovery(ctx, space, id)
		}))

	execute := shown(cli, "execute <recovery>", "Carry out a finished plan.", 1, mirrorRecoveries, cli.recovery(
		func(ctx context.Context, api *client.Client, space uuid.UUID, id uuid.UUID) (*http.Response, error) {
			return api.ExecuteMirrorRecovery(ctx, space, id)
		}))

	resume := shown(
		cli, "resume <recovery>", "Continue after the missing secrets and assets were supplied, or after a failure.", 1,
		mirrorRecoveries, cli.recovery(
			func(ctx context.Context, api *client.Client, space uuid.UUID, id uuid.UUID) (*http.Response, error) {
				return api.ResumeMirrorRecovery(ctx, space, id, client.MirrorRecoveryResume{SkipMissing: &skipMissing})
			}),
	)

	resume.Flags().BoolVar(&skipMissing, "skip-missing", false, "leave out every entry that needs something missing")

	cancel := shown(
		cli, "cancel <recovery>", "End a recovery. What it has created stays.", 1, mirrorRecoveries, cli.recovery(
			func(ctx context.Context, api *client.Client, space uuid.UUID, id uuid.UUID) (*http.Response, error) {
				return api.CancelMirrorRecovery(ctx, space, id)
			}),
	)

	return group(
		"recovery", "Rebuild an empty workspace from the repository of its mirror.",
		list, get, cli.recoveryItems(), cli.recoveryStart("plan", "Plan a recovery and change nothing.", true),
		cli.recoveryStart("apply", "Recover without reviewing a plan first.", false), execute, resume, cancel,
	)
}

func (cli *console) recoveryItems() *cobra.Command {
	var kind, status string

	cmd := listed(
		cli, "items <recovery>", "List what a recovery creates, and what has to be supplied for it.", 1, mirrorItems,
		func(ctx context.Context, arguments []string) (pager, error) {
			api, space, err := cli.scoped(ctx)

			if err != nil {
				return nil, err
			}

			id, err := identifier(arguments[0])

			if err != nil {
				return nil, err
			}

			return func(limit *int, cursor *string) (*http.Response, error) {
				params := &client.ListMirrorRecoveryItemsParams{Limit: limit, Cursor: cursor}

				if kind != "" {
					params.Kind = new(client.MirrorRecoveryItemKind(kind))
				}

				if status != "" {
					params.Status = new(client.MirrorRecoveryItemStatus(status))
				}

				return api.ListMirrorRecoveryItems(ctx, space, id, params)
			}, nil
		},
	)

	cmd.Flags().StringVar(&kind, "kind", "", "only items of this kind, such as secret or asset")
	cmd.Flags().StringVar(&status, "status", "", "only items in this status, such as missing")

	return cmd
}

func (cli *console) recoveryStart(use string, short string, dryRun bool) *cobra.Command {
	var commit string

	cmd := shown(cli, use, short, 0, mirrorRecoveries, cli.mirrored(
		func(ctx context.Context, api *client.Client, space uuid.UUID) (*http.Response, error) {
			body := client.MirrorRecoveryCreate{DryRun: &dryRun}

			if commit != "" {
				body.Commit = &commit
			}

			return api.CreateMirrorRecovery(ctx, space, body)
		}))

	cmd.Flags().StringVar(&commit, "commit", "", "complete hash of the commit to recover, or the end of the branch")

	return cmd
}
