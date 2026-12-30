// Command runtime-agent carries out operations on one machine for a Vontask Runtime control plane.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/resolve"
)

const usage = `Usage: runtime-agent <command> [flags]

Commands:
  run      Connect to the control plane and carry out operations
  version  Print the build version

Run "runtime-agent run -help" for its flags.
`

func main() {
	os.Exit(execute(os.Args[1:]))
}

func execute(arguments []string) int {
	if len(arguments) == 0 {
		fmt.Fprint(os.Stderr, usage)

		return 2
	}

	switch arguments[0] {
	case "run":
		if err := run(arguments[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}

			fmt.Fprintln(os.Stderr, "runtime-agent:", err)

			return 1
		}

		return 0
	case "version", "-version", "--version":
		fmt.Println(build.Version())

		return 0
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)

		return 0
	default:
		fmt.Fprint(os.Stderr, usage)

		return 2
	}
}

func run(arguments []string) error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	settings, selected, err := parse(arguments, os.Getenv)

	if err != nil {
		return err
	}

	settings.Logger = logger

	for _, name := range selected {
		switch name {
		case "docker":
			docker, err := agent.NewDocker()

			if err != nil {
				return err
			}

			defer docker.Close()

			settings.Providers = append(settings.Providers, docker)
		case "files":
			settings.Providers = append(settings.Providers, agent.Files{})
		default:
			return fmt.Errorf("unknown provider %q", name)
		}
	}

	if strings.HasPrefix(settings.Address, "http://") {
		logger.Warn("The control plane address uses HTTP, so credentials and secrets are sent without encryption.")
	}

	process, err := agent.New(settings)

	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	defer stop()

	// A second signal ends the process at once. The journal makes that safe.
	context.AfterFunc(ctx, stop)

	return process.Run(ctx)
}

// parse reads each flag's default from its environment variable. The enrolment token has no flag because other users
// can read a process's arguments.
func parse(arguments []string, lookup func(string) string) (agent.Settings, []string, error) {
	settings := agent.Settings{
		Token:      lookup("RUNTIME_ENROLMENT_TOKEN"),
		Build:      build.Version(),
		Substitute: resolve.Substitute,
	}

	flags := flag.NewFlagSet("runtime-agent run", flag.ContinueOnError)

	var failures []error

	text := func(target *string, name, variable, fallback, description string) {
		if value := lookup(variable); value != "" {
			fallback = value
		}

		flags.StringVar(target, name, fallback, description+" ($"+variable+")")
	}

	number := func(target *int64, name, variable string, fallback int64, description string) {
		if value := lookup(variable); value != "" {
			parsed, err := strconv.ParseInt(value, 10, 64)

			if err != nil {
				failures = append(failures, fmt.Errorf("%s must be a whole number", variable))
			}

			fallback = parsed
		}

		flags.Int64Var(target, name, fallback, description+" ($"+variable+")")
	}

	var labels, providers, grace string
	var concurrency int64

	hostname, _ := os.Hostname()

	text(&settings.Address, "server", "RUNTIME_SERVER_URL", "", "Control plane address")
	text(&settings.Directory, "data", "RUNTIME_DATA_DIRECTORY", defaultDirectory(), "Directory for instances and state")
	text(&settings.Name, "name", "RUNTIME_AGENT_NAME", hostname, "Name shown for this agent")
	text(&labels, "labels", "RUNTIME_AGENT_LABELS", "", "Placement labels, such as region=au,disk=ssd")
	text(&providers, "providers", "RUNTIME_PROVIDERS", "docker,files", "Providers to enable")
	text(&grace, "grace", "RUNTIME_SHUTDOWN_GRACE", "1m", "Time allowed for running operations at shutdown")

	number(&concurrency, "concurrency", "RUNTIME_CONCURRENCY", 4, "Operations to run at once")
	number(&settings.Capacity.MemoryBytes, "memory", "RUNTIME_CAPACITY_MEMORY_BYTES", 0, "Bytes, or 0 to detect")
	number(&settings.Capacity.CPUMillis, "cpu", "RUNTIME_CAPACITY_CPU_MILLIS", 0, "CPU to offer, or 0 to detect")
	number(&settings.Cache, "cache", "RUNTIME_CACHE_BYTES", 4<<30, "Space for downloaded objects")

	number(&settings.Evidence, "evidence", "RUNTIME_EVIDENCE_BYTES", 16<<20, "Space reserved for the audit journal")

	if err := flags.Parse(arguments); err != nil {
		return agent.Settings{}, nil, err
	}

	if flags.NArg() > 0 {
		failures = append(failures, fmt.Errorf("unexpected argument %q", flags.Arg(0)))
	}

	if settings.Address == "" {
		failures = append(failures, errors.New("set the control plane address with -server or RUNTIME_SERVER_URL"))
	}

	if min(settings.Capacity.MemoryBytes, settings.Capacity.CPUMillis) < 0 ||
		min(settings.Cache, settings.Evidence, concurrency) < 1 {
		failures = append(failures, errors.New("limits must be positive"))
	}

	settings.Concurrency = int(concurrency)

	var err error

	if settings.Grace, err = time.ParseDuration(grace); err != nil || settings.Grace <= 0 {
		failures = append(failures, errors.New("the shutdown grace must be a positive duration such as 90s"))
	}

	if settings.Labels, err = splitLabels(labels); err != nil {
		failures = append(failures, err)
	}

	var selected []string

	for name := range strings.SplitSeq(providers, ",") {
		if name = strings.TrimSpace(name); name != "" {
			selected = append(selected, name)
		}
	}

	return settings, selected, errors.Join(failures...)
}

func splitLabels(text string) (map[string]string, error) {
	labels := make(map[string]string)

	if strings.TrimSpace(text) == "" {
		return labels, nil
	}

	for pair := range strings.SplitSeq(text, ",") {
		name, value, found := strings.Cut(pair, "=")
		name = strings.TrimSpace(name)

		if !found || name == "" {
			return nil, fmt.Errorf("label %q must have the form name=value", pair)
		}

		labels[name] = strings.TrimSpace(value)
	}

	return labels, nil
}

// defaultDirectory is private to the service account. On Windows that means the account's own profile, because
// ProgramData is readable by every user.
func defaultDirectory() string {
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		return "/var/lib/runtime-agent"
	}

	parent, err := os.UserConfigDir()

	if err != nil {
		return "runtime-agent"
	}

	return filepath.Join(parent, "runtime-agent")
}
