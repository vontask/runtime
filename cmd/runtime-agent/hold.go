//go:build !e2e

package main

import "github.com/vontask/runtime/internal/agent"

// hold does nothing in an agent that is released.
func hold(*agent.Settings) {}
