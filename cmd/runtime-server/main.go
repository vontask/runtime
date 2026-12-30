// Command runtime-server runs the Vontask Runtime control plane.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/server"
	"github.com/vontask/runtime/internal/control/settings"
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

func run(ctx context.Context) error {
	if len(os.Args) > 1 {
		return errors.New("usage: runtime-server [version]")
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

	logger.Info("Server started.", "address", listener.Addr().String(), "version", build.Version())

	return control.Run(ctx, listener)
}
