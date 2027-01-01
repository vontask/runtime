//go:build e2e

package main

import (
	"context"
	"os"
	"time"

	"github.com/vontask/runtime/internal/agent"
)

// hold keeps file jobs unfinished while the file exists that RUNTIME_TEST_HOLD names, so that an end-to-end test decides
// how long one lasts. Only the agent that these tests build contains it.
func hold(settings *agent.Settings) {
	path := os.Getenv("RUNTIME_TEST_HOLD")

	if path == "" {
		return
	}

	settings.Hold = func(ctx context.Context) {
		for ctx.Err() == nil {
			if _, err := os.Stat(path); err != nil {
				return
			}

			select {
			case <-ctx.Done():
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
}
