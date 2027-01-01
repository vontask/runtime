package plugin

import (
	"context"
	"encoding/json"
)

// Host carries host calls from the SDK to Runtime. In a WASI guest the SDK
// supplies the real host. Native tests pass a FakeHost or their own
// implementation in Options.Host.
type Host interface {
	Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error)
}
