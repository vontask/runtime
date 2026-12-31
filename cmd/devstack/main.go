// Command devstack runs and resets the local development environment. Run it from the repository root, normally
// through Task.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])

	stop()

	if err != nil {
		fmt.Fprintln(os.Stderr, "devstack:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, arguments []string) error {
	if len(arguments) == 0 {
		return errors.New("expected up, reset, logs, drift, or contract")
	}

	root, err := os.Getwd()

	if err != nil {
		return err
	}

	if _, err := os.Stat("compose.yaml"); err != nil {
		return errors.New("run from the repository root, where compose.yaml is")
	}

	switch arguments[0] {
	case "up":
		return up(ctx, root)
	case "reset":
		return reset(ctx, root)
	case "logs":
		return logs(ctx, root, arguments[1:])
	case "drift":
		return drift(ctx, arguments[1:])
	case "contract":
		return review(arguments[1:])
	}

	return fmt.Errorf("unknown command %q", arguments[0])
}
