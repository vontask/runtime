// Package command implements the runtime command-line client.
package command

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/vontask/runtime/internal/client"
)

// Streams carries the process boundaries a run uses.
type Streams struct {
	Input  io.Reader
	Output io.Writer
	Errors io.Writer

	Environment func(string) string

	// Interval is the first delay between polls and retries. Zero means one second.
	Interval time.Duration
}

const (
	annotationStream = "stream"
	annotationWatch  = "watch"

	defaultTimeout  = time.Minute
	watchingTimeout = 30 * time.Minute
)

const description = `Manage applications, configuration, and deployments on a Runtime server.

Credentials come from --token-file, then RUNTIME_TOKEN, then the selected context.
The server comes from --server, then RUNTIME_SERVER, then the context. A stored
credential is only sent to the server it was stored for. The workspace comes from
--workspace, then RUNTIME_WORKSPACE, then the context.

Applications and groups can be named by path, such as bukkit/practice/lobby.
Use "." for the workspace root.

Data is written to standard output. Progress and errors go to standard error.
Secrets and tokens are read from standard input, a file, or a hidden prompt.

Exit codes:
  0    success
  1    unexpected failure
  2    usage or invalid request
  3    authentication required or rejected
  4    forbidden
  5    not found
  6    conflict
  7    operation or deployment failed
  8    timed out
  9    server unavailable
  130  interrupted`

type options struct {
	server    string
	workspace string
	profile   string
	format    string
	timeout   time.Duration
	verbose   bool
	insecure  bool

	// secrets names the file holding a token, never the token itself.
	secrets string

	// public is the address of the dashboard, if the client reaches the server by another one.
	public string
}

type console struct {
	streams Streams
	flags   options
	reader  lineReader

	started bool
	cancel  context.CancelFunc

	// sensitive holds values that must be removed from anything written to standard error.
	sensitive []string

	api  *client.Client
	tree []record[client.Scope]
}

// Run executes one command line and returns its exit code.
func Run(ctx context.Context, arguments []string, streams Streams) int {
	if streams.Interval <= 0 {
		streams.Interval = time.Second
	}

	cli := &console{streams: streams, reader: lineReader{source: streams.Input}}

	root := cli.root()

	root.SetArgs(arguments)

	err := root.ExecuteContext(ctx)

	if cli.cancel != nil {
		defer cli.cancel()
	}

	if err == nil {
		return exitSuccess
	}

	return cli.report(err)
}

func (cli *console) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "runtime",
		Short:         "Vontask Runtime command-line client.",
		Long:          description,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args: func(_ *cobra.Command, arguments []string) error {
			if len(arguments) != 0 {
				return usage("unknown command, see runtime --help")
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		PersistentPreRunE: cli.prepare,
	}

	root.SetOut(cli.streams.Output)
	root.SetErr(cli.streams.Errors)

	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return usage(err.Error())
	})

	flags := root.PersistentFlags()

	flags.StringVar(&cli.flags.server, "server", "", "server URL, such as https://runtime.example.com")
	flags.StringVarP(&cli.flags.workspace, "workspace", "w", "", "workspace slug or ID")
	flags.StringVar(&cli.flags.profile, "context", "", "stored context to use")
	flags.StringVar(&cli.flags.public, "public-url", "", "address of the dashboard, if --server is another address")
	flags.StringVar(&cli.flags.secrets, "token-file", "", "file holding an API token")
	flags.StringVarP(&cli.flags.format, "output", "o", formatTable, "table, json, yaml, or name")
	flags.DurationVar(&cli.flags.timeout, "timeout", 0, "limit on the whole command (default 1m, 30m when waiting)")
	flags.BoolVarP(&cli.flags.verbose, "verbose", "v", false, "log each request to standard error")
	flags.BoolVar(&cli.flags.insecure, "allow-insecure-http", false, "send credentials over plain HTTP")

	_ = root.RegisterFlagCompletionFunc("output", cobra.FixedCompletions(formats, cobra.ShellCompDirectiveNoFileComp))

	root.AddCommand(
		cli.version(), cli.contract(), cli.setup(), cli.login(), cli.logout(), cli.me(), cli.password(), cli.account(), cli.contexts(),
		cli.users(), cli.providers(),
		cli.workspaces(), cli.members(), cli.roles(), cli.grants(), cli.mappings(), cli.tokens(), cli.environments(), cli.scopes(),
		cli.groups(), cli.instanceGrants(), cli.accessRequests(), cli.bulks(), cli.access(),
		cli.applications(), cli.entries(), cli.variables(), cli.drafts(), cli.apply(), cli.revisions(), cli.effective(),
		cli.templates(), cli.assets(), cli.uploads(), cli.imports(), cli.transfers(),
		cli.retention(), cli.storage(),
		cli.secrets(), cli.datastoresCommand(), cli.releases(), cli.targets(), cli.deploy(), cli.deployments(),
		cli.rollback(), cli.restart(), cli.instances(), cli.holds(), cli.quotas(), cli.agents(), cli.enrolments(),
		cli.operations(), cli.capacity(), cli.audit(), cli.masterKeys(), cli.webhooks(), cli.consoles(), cli.files(),
		cli.registries(), cli.retained(), cli.backups(), cli.metrics(), cli.discovery(), cli.policies(),
		cli.proposals(), cli.loops(), cli.events(), cli.protocol(), cli.workflows(), cli.monitoringCommand(),
		cli.panels(), cli.mirror(), cli.explorer(), cli.importProfiles(), cli.updates(), cli.recoveryCommand(), cli.branding(), cli.extension(),
		cli.plugins(),
	)

	return root
}

func (cli *console) prepare(cmd *cobra.Command, _ []string) error {
	cli.started = true

	if !slices.Contains(formats, cli.flags.format) {
		return usage("--output must be one of " + strings.Join(formats, ", "))
	}

	if cli.flags.timeout < 0 {
		return usage("--timeout must not be negative")
	}

	limit := cli.flags.timeout

	if limit == 0 {
		if cmd.Annotations[annotationStream] != "" {
			return nil
		}

		limit = defaultTimeout

		waiting, err := cmd.Flags().GetBool("wait")

		if cmd.Annotations[annotationWatch] != "" || (err == nil && waiting) {
			limit = watchingTimeout
		}
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), limit)

	cli.cancel = cancel

	cmd.SetContext(ctx)

	return nil
}

type action func(ctx context.Context, arguments []string) error

// accept rejects a wrong argument count without repeating the arguments, which may hold a mistyped secret.
func accept(count int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, arguments []string) error {
		if len(arguments) != count {
			return usage("usage: " + cmd.UseLine())
		}

		return nil
	}
}

func leaf(use, short string, count int, run action) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  accept(count),
		RunE: func(cmd *cobra.Command, arguments []string) error {
			return run(cmd.Context(), arguments)
		},
	}
}

func group(use, short string, children ...*cobra.Command) *cobra.Command {
	parent := &cobra.Command{
		Use:   use,
		Short: short,
		RunE: func(cmd *cobra.Command, arguments []string) error {
			if len(arguments) != 0 {
				return usage("unknown subcommand, see " + cmd.CommandPath() + " --help")
			}

			return cmd.Help()
		},
	}

	parent.AddCommand(children...)

	return parent
}
