// Command runtime-server runs the Vontask Runtime control plane.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/server"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/telemetry"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(build.Version())

		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)

	stop()

	if err != nil {
		fmt.Fprintln(os.Stderr, "runtime-server:", err)
		os.Exit(1)
	}
}

// reset prints a one-time code for an account. It needs only the database, so it works when nobody can sign in and
// without the master key.
func reset(ctx context.Context, arguments []string) error {
	flags := flag.NewFlagSet("reset-account", flag.ContinueOnError)
	clear := flags.Bool("clear-second-factors", false, "also remove second factors and recovery codes")

	if err := flags.Parse(arguments); err != nil {
		return err
	}

	if flags.NArg() != 1 {
		return errors.New("usage: runtime-server reset-account [--clear-second-factors] <email>")
	}

	address := os.Getenv("RUNTIME_DATABASE_URL")

	if address == "" {
		return errors.New("RUNTIME_DATABASE_URL is required")
	}

	pool, err := database.Open(ctx, address)

	if err != nil {
		return err
	}

	defer pool.Close()

	issued, err := identity.ResetAccount(ctx, pool, flags.Arg(0), *clear)

	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "Enter this code at /-/reset or with runtime account recover before %s:\n",
		issued.ExpiresAt.Format(time.RFC3339))
	fmt.Println(issued.Code)

	return nil
}

func run(ctx context.Context) error {
	if len(os.Args) > 1 {
		if os.Args[1] == "reset-account" {
			return reset(ctx, os.Args[2:])
		}

		return errors.New("usage: runtime-server [version | reset-account [--clear-second-factors] <email>]")
	}

	configured, err := settings.Load(os.Getenv)

	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: configured.Level}))

	slog.SetDefault(logger)

	pool, err := database.Open(ctx, configured.Database)

	if err != nil {
		return err
	}

	defer pool.Close()

	if err := database.Migrate(ctx, pool); err != nil {
		return err
	}

	vacant, err := identity.Vacant(ctx, pool)

	if err != nil {
		return err
	}

	if vacant && configured.Setup == "" {
		configured.Setup, _ = credential.Generate("")

		// Written outside the log so that log collection does not retain it.
		fmt.Fprintf(os.Stderr, "\nCreate the first administrator with this setup token:\n\n  %s\n\n", configured.Setup)
	}

	control, err := server.New(ctx, pool, configured, logger)

	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", configured.Listen)

	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	if configured.Metrics != "" {
		stop, err := telemetry.Serve(configured.Metrics, control.Metrics(), logger)

		if err != nil {
			return err
		}

		defer stop()
	}

	logger.Info("Server started.", "address", listener.Addr().String(), "version", build.Version())

	return control.Run(ctx, listener)
}
