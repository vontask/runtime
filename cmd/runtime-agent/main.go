// Command runtime-agent carries out operations on one machine for a Vontask Runtime server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/netip"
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
	"github.com/vontask/runtime/internal/update"
)

const usage = `Usage: runtime-agent <command> [flags]

Commands:
  run      Connect to the Runtime server and carry out operations
  orphans  List containers and panel servers that another agent left on this machine
  adopt    Take over one of them for an instance of this agent
  version  Print the build version

Run "runtime-agent <command> -help" for a command's flags.

The pterodactyl and pelican integrations read their settings only from the environment. With the prefix
RUNTIME_PTERODACTYL_ or RUNTIME_PELICAN_, these are URL, APPLICATION_KEY or APPLICATION_KEY_FILE,
CLIENT_KEY or CLIENT_KEY_FILE, NODE, USER, EGG, VOLUMES, CREATE, and INSTALL_LIMIT.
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
	case "run", "orphans", "adopt":
		var err error

		if arguments[0] == "run" {
			err = run(arguments[1:])
		} else {
			err = adopt(arguments[1:], arguments[0] == "adopt")
		}

		if err != nil {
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
	settings, chosen, err := parse(arguments, os.Getenv)

	if err != nil {
		return err
	}

	settings.Logger = logger

	hold(&settings)

	for _, name := range chosen.providers {
		provider, release, err := connect(name, settings.Directory, chosen.probe, chosen.networks, os.Getenv)

		if err != nil {
			return err
		}

		defer func() { _ = release() }()

		if name == "docker" && runtime.GOOS == "linux" && os.Geteuid() != 0 {
			logger.Warn("The agent does not run as root, so it cannot change or delete every file that containers create.")
		}

		settings.Providers = append(settings.Providers, provider)
	}

	if strings.HasPrefix(settings.Address, "http://") {
		logger.Warn("The Runtime server address uses HTTP, so credentials and secrets are sent without encryption.")
	}

	process, err := agent.New(settings)

	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	defer stop()

	// A second signal ends the process at once. The journal makes that safe.
	context.AfterFunc(ctx, stop)

	supervised, release := update.Supervise(ctx)

	defer release()

	return process.Run(supervised)
}

// choice is what parse returns for the providers.
type choice struct {
	providers []string
	networks  []netip.Prefix
	probe     string
}

// parse reads each flag's default from its environment variable. The enrolment token has no flag because other users
// can read a process's arguments.
func parse(arguments []string, lookup func(string) string) (agent.Settings, choice, error) {
	settings := agent.Settings{
		Token:      lookup("RUNTIME_ENROLMENT_TOKEN"),
		Build:      build.Version(),
		Substitute: resolve.Substitute,
		Mailbox:    update.NewMailbox(lookup(update.DirectoryVariable)),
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

	var labels, providers, grace, retention, exposure, idle, ports, networks, imports string
	var commands, destinations string
	var chosen choice
	var concurrency int64
	var transfers int64
	var entries int64

	hostname, _ := os.Hostname()

	text(&settings.Address, "server", "RUNTIME_SERVER_URL", "", "Runtime server address")
	text(&settings.Directory, "data", "RUNTIME_DATA_DIRECTORY", defaultDirectory(), "Directory for instances and state")
	text(&settings.Name, "name", "RUNTIME_AGENT_NAME", hostname, "Name shown for this machine")
	text(&labels, "labels", "RUNTIME_AGENT_LABELS", "", "Placement labels, such as region=au,disk=ssd")
	text(&settings.Location, "address", "RUNTIME_MACHINE_ADDRESS", "", "Address of this machine, or empty to detect")
	text(&ports, "ports", "RUNTIME_PORT_RANGE", "20000-29999", "Host ports for workload ports that name none")
	text(&networks, "networks", "RUNTIME_NETWORK_RANGES", networkRanges,
		"Private ranges to divide into one Docker network for each instance")
	text(&providers, "providers", "RUNTIME_PROVIDERS", "docker,files", "What instances may run with")
	text(&chosen.probe, "probe-address", "RUNTIME_PROBE_ADDRESS", "", probeUsage)
	text(&retention, "retention", "RUNTIME_RETENTION", "720h", "Time to keep a removed instance's files, or never")
	text(&exposure, "secret-retention", "RUNTIME_SECRET_RETENTION", "168h",
		"Time to keep rendered files of superseded releases, or never")
	text(&idle, "image-retention", "RUNTIME_IMAGE_RETENTION", "168h",
		"Time to keep an unused image that this agent pulled, or never")
	text(&commands, "hook-commands", "RUNTIME_HOOK_COMMANDS", "",
		"Programs that release hooks may run, such as drain=/usr/local/bin/drain")
	text(&destinations, "hook-destinations", "RUNTIME_HOOK_DESTINATIONS", "",
		"Loopback, link-local, or metadata addresses that HTTP hooks may reach, such as 127.0.0.1:8404")
	text(&imports, "import-roots", "RUNTIME_IMPORT_ROOTS", "",
		"Absolute directories, separated by commas, whose subdirectories may be imported into instances")
	text(&settings.Metrics, "metrics", "RUNTIME_AGENT_METRICS_LISTEN", "",
		"Address that serves Prometheus metrics without authentication, such as 127.0.0.1:9465, or empty for none")
	text(&grace, "grace", "RUNTIME_SHUTDOWN_GRACE", "1m", "Time allowed for running operations at shutdown")

	number(&concurrency, "concurrency", "RUNTIME_CONCURRENCY", 4, "Operations to run at once")
	number(&settings.Capacity.MemoryBytes, "memory", "RUNTIME_CAPACITY_MEMORY_BYTES", 0, "Bytes, or 0 to detect")
	number(&settings.Capacity.CPUMillis, "cpu", "RUNTIME_CAPACITY_CPU_MILLIS", 0, "CPU to offer, or 0 to detect")
	number(&settings.Cache, "cache", "RUNTIME_CACHE_BYTES", 4<<30, "Space for downloaded objects")

	number(&transfers, "transfer-active", "RUNTIME_TRANSFER_ACTIVE", 4, "Large files to move at once")
	number(&settings.Pace, "transfer-rate", "RUNTIME_TRANSFER_RATE_BYTES", 0, "Bytes per second for them, or 0")

	number(&entries, "archive-entries", "RUNTIME_ARCHIVE_ENTRIES", 50_000, "Files and folders in one archive")
	number(&settings.Archive.Bytes, "archive-bytes", "RUNTIME_ARCHIVE_BYTES", 16<<30, "Unpacked size of one archive")

	number(&settings.Evidence, "evidence", "RUNTIME_EVIDENCE_BYTES", 16<<20, "Space reserved for the audit journal")

	if err := flags.Parse(arguments); err != nil {
		return agent.Settings{}, choice{}, err
	}

	if flags.NArg() > 0 {
		failures = append(failures, fmt.Errorf("unexpected argument %q", flags.Arg(0)))
	}

	if settings.Address == "" {
		failures = append(failures, errors.New("set the Runtime server address with -server or RUNTIME_SERVER_URL"))
	}

	if min(settings.Capacity.MemoryBytes, settings.Capacity.CPUMillis) < 0 ||
		min(settings.Cache, settings.Evidence, concurrency) < 1 ||
		min(transfers, entries, settings.Archive.Bytes, settings.Pace+1) < 1 {
		failures = append(failures, errors.New("limits must be positive"))
	}

	settings.Concurrency = int(concurrency)
	settings.Transfers = int(transfers)
	settings.Archive.Entries = int(entries)

	var err error

	if settings.Grace, err = time.ParseDuration(grace); err != nil || settings.Grace <= 0 {
		failures = append(failures, errors.New("the shutdown grace must be a positive duration such as 90s"))
	}

	if settings.Retention, err = parsePeriod(retention); err != nil {
		failures = append(failures, fmt.Errorf("the retention %w", err))
	}

	if settings.Exposure, err = parsePeriod(exposure); err != nil {
		failures = append(failures, fmt.Errorf("the secret retention %w", err))
	}

	if settings.Idle, err = parsePeriod(idle); err != nil {
		failures = append(failures, fmt.Errorf("the image retention %w", err))
	}

	if settings.Ports, err = parseRange(ports); err != nil {
		failures = append(failures, err)
	}

	if settings.Commands, err = agent.ParseCommands(commands); err != nil {
		failures = append(failures, err)
	}

	if settings.Destinations, err = agent.ParseDestinations(destinations); err != nil {
		failures = append(failures, err)
	}

	for root := range strings.SplitSeq(imports, ",") {
		if root = strings.TrimSpace(root); root != "" {
			settings.Imports = append(settings.Imports, root)
		}
	}

	if chosen.networks, err = splitRanges(networks); err != nil {
		failures = append(failures, err)
	}

	if strings.ContainsFunc(settings.Location, func(letter rune) bool { return letter <= ' ' || letter == '/' }) {
		failures = append(failures, errors.New("the machine address must be a host name or an IP address"))
	}

	if settings.Labels, err = splitLabels(labels); err != nil {
		failures = append(failures, err)
	}

	for name := range strings.SplitSeq(providers, ",") {
		if name = strings.TrimSpace(name); name != "" {
			chosen.providers = append(chosen.providers, name)
		}
	}

	return settings, chosen, errors.Join(failures...)
}

func splitRanges(text string) ([]netip.Prefix, error) {
	var ranges []netip.Prefix

	for part := range strings.SplitSeq(text, ",") {
		item, err := netip.ParsePrefix(strings.TrimSpace(part))

		if err != nil {
			return nil, fmt.Errorf("network range %q must have the form 10.213.0.0/16", part)
		}

		ranges = append(ranges, item)
	}

	return ranges, agent.CheckNetworks(ranges)
}

// parsePeriod returns a negative duration for never.
func parsePeriod(text string) (time.Duration, error) {
	if text == "never" {
		return -1, nil
	}

	period, err := time.ParseDuration(text)

	if err != nil || period <= 0 {
		return 0, errors.New("must be a positive duration such as 720h, or never")
	}

	return period, nil
}

func parseRange(text string) (agent.Range, error) {
	first, last, _ := strings.Cut(text, "-")
	low, failure := strconv.ParseUint(first, 10, 16)
	high, err := strconv.ParseUint(last, 10, 16)

	if failure != nil || err != nil || low == 0 || low > high {
		return agent.Range{}, errors.New("the port range must have the form 20000-29999")
	}

	return agent.Range{First: int(low), Last: int(high)}, nil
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
