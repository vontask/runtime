// Command runtime is the command-line client for the Vontask Runtime API.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/vontask/runtime/internal/command"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	// Restoring the default handler lets a second interrupt end a process that is slow to unwind.
	context.AfterFunc(ctx, stop)

	code := command.Run(ctx, os.Args[1:], command.Streams{
		Input:       os.Stdin,
		Output:      os.Stdout,
		Errors:      os.Stderr,
		Environment: os.Getenv,
	})

	stop()

	os.Exit(code)
}
