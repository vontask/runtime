package host

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

type testCaller struct {
	mu sync.Mutex

	logs    []LogEntry
	storage map[string][]byte
	secrets map[string]string

	writeLog func(ctx context.Context, entry LogEntry) error
	api      func(ctx context.Context, request APIRequest) (HTTPResponse, error)
	fetch    func(ctx context.Context, request FetchRequest) (HTTPResponse, error)
}

func newTestCaller() *testCaller {
	return &testCaller{
		storage: make(map[string][]byte),
		secrets: make(map[string]string),
	}
}

func (c *testCaller) WriteLog(ctx context.Context, entry LogEntry) error {
	if c.writeLog != nil {
		return c.writeLog(ctx, entry)
	}

	c.mu.Lock()
	c.logs = append(c.logs, entry)
	c.mu.Unlock()

	return nil
}

func (c *testCaller) StorageGet(_ context.Context, key string) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	value, ok := c.storage[key]
	if !ok {
		return nil, false, nil
	}

	return append([]byte(nil), value...), true, nil
}

func (c *testCaller) StoragePut(_ context.Context, key string, value []byte) error {
	c.mu.Lock()
	c.storage[key] = append([]byte(nil), value...)
	c.mu.Unlock()

	return nil
}

func (c *testCaller) StorageDelete(_ context.Context, key string) error {
	c.mu.Lock()
	delete(c.storage, key)
	c.mu.Unlock()

	return nil
}

func (c *testCaller) StorageList(_ context.Context, prefix string, limit int) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var keys []string
	for key := range c.storage {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}

	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}

	return keys, nil
}

func (c *testCaller) SecretsGet(_ context.Context, name string) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	value, ok := c.secrets[name]

	return value, ok, nil
}

func (c *testCaller) APIRequest(ctx context.Context, request APIRequest) (HTTPResponse, error) {
	if c.api != nil {
		return c.api(ctx, request)
	}

	return HTTPResponse{Status: 200, Body: []byte("api:" + request.Path)}, nil
}

func (c *testCaller) HTTPFetch(ctx context.Context, request FetchRequest) (HTTPResponse, error) {
	if c.fetch != nil {
		return c.fetch(ctx, request)
	}

	return HTTPResponse{Status: 200, Body: []byte("fetch:" + request.URL)}, nil
}

func (c *testCaller) snapshotLogs() []LogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]LogEntry(nil), c.logs...)
}

var (
	sharedOnce sync.Once
	shared     *Runtime
	sharedErr  error
)

func sharedRuntime(t *testing.T) *Runtime {
	t.Helper()

	sharedOnce.Do(func() {
		shared, sharedErr = NewRuntime(context.Background(), Config{})
	})
	if sharedErr != nil {
		t.Fatalf("new shared runtime: %v", sharedErr)
	}

	return shared
}

var (
	breakerClock = &testClock{}
	breakerOnce  sync.Once
	breakerHost  *Runtime
	breakerErr   error
)

func sharedBreakerRuntime(t *testing.T) *Runtime {
	t.Helper()

	breakerOnce.Do(func() {
		breakerHost, breakerErr = NewRuntime(context.Background(), Config{Clock: breakerClock})
	})
	if breakerErr != nil {
		t.Fatalf("new breaker runtime: %v", breakerErr)
	}

	return breakerHost
}

func newTestRuntime(t *testing.T, config Config) *Runtime {
	t.Helper()

	runtime, err := NewRuntime(context.Background(), config)
	if err != nil {
		t.Fatalf("new runtime: %v", err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_ = runtime.Shutdown(ctx)
	})

	return runtime
}

func openGuest(t *testing.T, runtime *Runtime, name string, limits Limits) *Module {
	t.Helper()

	module, err := runtime.Open(context.Background(), guestBytes(t, name), limits)
	if err != nil {
		t.Fatalf("open guest %s: %v", name, err)
	}

	t.Cleanup(func() {
		_ = module.Close(context.Background())
	})

	return module
}

func httpPayload(t *testing.T, method, path string, body []byte) json.RawMessage {
	t.Helper()

	data, err := json.Marshal(abi.HTTPRequest{Method: method, Path: path, Body: body})
	if err != nil {
		t.Fatalf("encode http payload: %v", err)
	}

	return data
}

func httpInvoke(t *testing.T, module *Module, caller Caller, method, path string, body []byte) (json.RawMessage, error) {
	t.Helper()

	request := abi.Request{
		Type:    abi.TypeHTTP,
		Context: testContext(),
		Payload: httpPayload(t, method, path, body),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	return module.Invoke(ctx, request, caller)
}

func testContext() abi.Context {
	return abi.Context{
		PluginID:      "acme/test",
		PluginVersion: "1.2.0",
		ActivationID:  "8b8a2e1e-3cf0-4d2b-9d36-2f8a2f3f4b5a",
		WorkspaceID:   "a1b2c3d4",
		InvocationID:  "inv-1",
		Settings:      map[string]string{"refreshSeconds": "30"},
		Principal:     &abi.Principal{ID: "person-1", Name: "Avery"},
	}
}

type httpResult struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    []byte              `json:"body"`
}

func decodeHTTPResult(t *testing.T, raw json.RawMessage) httpResult {
	t.Helper()

	var result httpResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode HTTP result %s: %v", raw, err)
	}

	return result
}

func waitFor(t *testing.T, description string, timeout time.Duration, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}

		runtime.Gosched()
	}
}
