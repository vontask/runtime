package plugin

import (
	"context"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

// Context carries one invocation's metadata and typed host clients. It embeds
// the invocation context so cancellation and deadlines apply to host calls.
type Context struct {
	context.Context

	Invocation abi.Context

	host Host
}

// Log returns a client for log.write.
func (c *Context) Log() *LogClient {
	return &LogClient{ctx: c.Context, host: c.host}
}

// Storage returns a client for activation-private storage.
func (c *Context) Storage() *StorageClient {
	return &StorageClient{ctx: c.Context, host: c.host}
}

// Secrets returns a client for administrator-entered secret settings.
func (c *Context) Secrets() *SecretsClient {
	return &SecretsClient{ctx: c.Context, host: c.host}
}

// HTTP returns a client for approved outbound HTTP fetches.
func (c *Context) HTTP() *HTTPClient {
	return &HTTPClient{ctx: c.Context, host: c.host}
}

// API returns a client for Runtime public API requests.
func (c *Context) API() *APIClient {
	return &APIClient{ctx: c.Context, host: c.host}
}

// LogEntry is one log line recorded by a FakeHost.
type LogEntry struct {
	Level   string
	Message string
}
