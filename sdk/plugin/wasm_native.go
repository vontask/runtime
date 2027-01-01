//go:build !wasip1

package plugin

import (
	"context"
	"encoding/json"
)

// RunApp is a no-op outside a WASI guest; it exists so native builds can share
// the same initialisation code as guests.
func RunApp(_ *App) {}

type nativeHost struct{}

func defaultHost() Host {
	return nativeHost{}
}

func (nativeHost) Call(_ context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
	return nil, &Error{Code: CodeUnavailable, Message: "plugin: host calls are only available in a WASI guest; supply Options.Host for native tests"}
}
