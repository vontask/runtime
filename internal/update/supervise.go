package update

import (
	"context"
	"io"
	"os"
)

// SupervisedVariable tells a program that its updater started it and that it has to stop when its input ends.
const SupervisedVariable = "RUNTIME_SUPERVISED"

// Supervise returns a context that ends when the updater asks this program to stop or dies itself. Windows has no
// signal for the former, and no system reports the latter.
func Supervise(ctx context.Context) (context.Context, context.CancelFunc) {
	supervised, cancel := context.WithCancel(ctx)

	if os.Getenv(SupervisedVariable) == "" {
		return supervised, cancel
	}

	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)

		cancel()
	}()

	return supervised, cancel
}
