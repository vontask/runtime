package host

import "context"

// LogEntry is one bounded log line produced by a backend. Level is one of
// debug, info, warn or error.
type LogEntry struct {
	Level   string
	Message string
}

// APIRequest is a request to one operation of Runtime's public API. Path may
// include a query string.
type APIRequest struct {
	Method  string
	Path    string
	Headers map[string][]string
	Body    []byte
}

// FetchRequest is an outbound HTTP request to an approved host.
type FetchRequest struct {
	Method  string
	URL     string
	Headers map[string][]string
	Body    []byte
}

// HTTPResponse is the response of api.request or http.fetch.
type HTTPResponse struct {
	Status  int
	Headers map[string][]string
	Body    []byte
}

// Caller receives every host call a backend makes. Implementations enforce
// activation-specific rules such as storage quotas, approved hosts, plugin
// permissions and secret settings. The context is the invocation context and
// is cancelled when its deadline expires or the runtime shuts down.
//
// Return a *CodedError to give the guest a stable ABI error code. Any other
// error is reported to the guest as an internal failure and counts against the
// circuit breaker.
type Caller interface {
	WriteLog(ctx context.Context, entry LogEntry) error
	StorageGet(ctx context.Context, key string) ([]byte, bool, error)
	StoragePut(ctx context.Context, key string, value []byte) error
	StorageDelete(ctx context.Context, key string) error
	StorageList(ctx context.Context, prefix string, limit int) ([]string, error)
	SecretsGet(ctx context.Context, name string) (string, bool, error)
	APIRequest(ctx context.Context, request APIRequest) (HTTPResponse, error)
	HTTPFetch(ctx context.Context, request FetchRequest) (HTTPResponse, error)
}
