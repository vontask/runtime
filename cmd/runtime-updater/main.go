// Command runtime-updater replaces one component of Runtime with a verified release and puts the previous version back
// when the new one does not work.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/trust"
	"github.com/vontask/runtime/internal/updater"
)

const usage = `Usage: runtime-updater [flags] <server | agent> [component flags]
       runtime-updater version

Without -container, the updater starts the component itself and keeps each version in a directory of its own. It begins
with the version beside the updater, and the component receives the environment of the updater.

With -container, the component runs in the container that has the label ` + updater.LabelUpdater + ` with this value.

Files of a release that are placed in <directory>/releases/<version> are used before those on GitHub, and are verified
in the same way.
`

// choice is how the operator configured the updater. Nothing in it can come from the component.
type choice struct {
	component update.Component
	directory string
	exchange  string
	container string
	settings  string
	arguments []string
	drain     time.Duration
	health    time.Duration
}

func main() {
	if len(os.Args) == 2 && slices.Contains([]string{"version", "-version", "--version"}, os.Args[1]) {
		fmt.Println(build.Version())

		return
	}

	chosen, err := parse(os.Args[1:], os.Getenv)

	if errors.Is(err, flag.ErrHelp) {
		return
	}

	if err == nil {
		err = serve(func(ctx context.Context) error { return run(ctx, chosen) })
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "runtime-updater:", err)
		os.Exit(1)
	}
}

// attend runs the work in a terminal or under a service manager that sends signals.
func attend(work func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	defer stop()

	return work(ctx)
}

func parse(arguments []string, lookup func(string) string) (choice, error) {
	var chosen choice
	var failures []error

	flags := flag.NewFlagSet("runtime-updater", flag.ContinueOnError)

	flags.Usage = func() {
		fmt.Fprint(flags.Output(), usage, "\nFlags:\n")
		flags.PrintDefaults()
	}

	text := func(target *string, name, variable, description string) {
		flags.StringVar(target, name, lookup(variable), description+" ($"+variable+")")
	}

	period := func(target *time.Duration, name, variable string, fallback time.Duration, description string) {
		if value := lookup(variable); value != "" {
			parsed, err := time.ParseDuration(value)

			if err != nil || parsed <= 0 {
				failures = append(failures, fmt.Errorf("%s must be a positive time such as 10m", variable))
			}

			fallback = parsed
		}

		flags.DurationVar(target, name, fallback, description+" ($"+variable+")")
	}

	text(&chosen.directory, "directory", "RUNTIME_UPDATER_DIRECTORY", "Directory that only the updater writes to")
	text(&chosen.exchange, "exchange", update.DirectoryVariable, "Directory shared with a container")
	text(&chosen.container, "container", "RUNTIME_UPDATER_CONTAINER", "Value of the label on the container to replace")
	text(&chosen.settings, "settings", "RUNTIME_UPDATER_SETTINGS", "The .env file of the Compose project, if there is one")
	period(&chosen.drain, "drain-limit", "RUNTIME_UPDATER_DRAIN_LIMIT", 10*time.Minute, "Time for running operations to end")
	period(&chosen.health, "health-limit", "RUNTIME_UPDATER_HEALTH_LIMIT", 3*time.Minute, "Time for a version to become healthy")

	if err := flags.Parse(arguments); err != nil {
		return choice{}, err
	}

	chosen.component = update.Component(flags.Arg(0))

	if !slices.Contains([]update.Component{update.ComponentServer, update.ComponentAgent}, chosen.component) {
		failures = append(failures, errors.New("name the component to keep up to date, which is server or agent"))
	} else {
		chosen.arguments = flags.Args()[1:]
	}

	if chosen.directory == "" {
		failures = append(failures, errors.New("set the directory of the updater with -directory or RUNTIME_UPDATER_DIRECTORY"))
	}

	if chosen.container != "" && (chosen.exchange == "" || len(chosen.arguments) > 0) {
		failures = append(failures, errors.New("a container needs -exchange, and its own configuration holds its flags"))
	}

	return chosen, errors.Join(failures...)
}

func run(ctx context.Context, chosen choice) error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	directory, err := filepath.Abs(chosen.directory)

	if err != nil {
		return fmt.Errorf("resolve directory: %w", err)
	}

	for _, name := range []string{"releases", "trust"} {
		if err := os.MkdirAll(filepath.Join(directory, name), 0o755); err != nil {
			return fmt.Errorf("create directory: %w", err)
		}
	}

	verifier, err := trust.NewVerifier(filepath.Join(directory, "trust"))

	if err != nil {
		return err
	}

	source := update.Sources{update.Folder(filepath.Join(directory, "releases")), update.NewRemote()}
	exchange := filepath.Join(directory, "exchange")

	var driver updater.Driver

	if chosen.container == "" {
		program, err := os.Executable()

		if err != nil {
			return fmt.Errorf("find the directory of the updater: %w", err)
		}

		process := updater.NewProcess(updater.ProcessOptions{
			Component: chosen.component, Directory: directory, Seed: filepath.Dir(program), Arguments: chosen.arguments,
			Environment: os.Environ(), Source: source, Logger: logger,
		})

		// The component must not outlive the program that looks after it.
		defer func() { _ = process.Stop(context.WithoutCancel(ctx)) }()

		driver = process
	} else {
		docker, err := updater.NewDocker(updater.DockerOptions{
			Component: chosen.component, Name: chosen.container, Settings: chosen.settings, Logger: logger,
		})

		if err != nil {
			return err
		}

		defer docker.Close()

		driver = docker
		exchange = cmp.Or(chosen.exchange, exchange)
	}

	logger.Info("The updater started.", "component", chosen.component, "version", build.Version(), "kind", driver.Kind())

	return updater.New(updater.Options{
		Component: chosen.component, Version: build.Version(), Source: source, Verifier: verifier, Driver: driver,
		Mailbox: update.NewMailbox(exchange), Logger: logger,
		Limits: updater.Limits{Drain: chosen.drain, Health: chosen.health},
	}).Run(ctx)
}
