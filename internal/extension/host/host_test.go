package host

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

func TestABIJSON(t *testing.T) {
	requestJSON := `{
		"type":"http",
		"context":{
			"pluginId":"acme/test",
			"pluginVersion":"1.2.0",
			"activationId":"act-1",
			"workspaceId":"ws-1",
			"invocationId":"inv-1",
			"settings":{"refreshSeconds":"30"},
			"principal":{"id":"person-1","name":"Avery"}
		},
		"payload":{"method":"GET","path":"/status/alpha","query":"a=1","headers":{"X-Test":["one"]},"body":"aGVsbG8="}
	}`

	var request abi.Request
	if err := json.Unmarshal([]byte(requestJSON), &request); err != nil {
		t.Fatalf("decode request: %v", err)
	}

	if request.Type != abi.TypeHTTP || request.Context.ActivationID != "act-1" ||
		request.Context.PluginID != "acme/test" || request.Context.Principal == nil ||
		request.Context.Principal.Name != "Avery" || request.Context.Settings["refreshSeconds"] != "30" {
		t.Fatalf("unexpected context: %+v", request.Context)
	}

	var payload abi.HTTPRequest
	if err := json.Unmarshal(request.Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	if payload.Method != "GET" || payload.Path != "/status/alpha" || string(payload.Body) != "hello" {
		t.Fatalf("unexpected payload: %+v", payload)
	}

	encoded, err := json.Marshal(abi.Context{
		PluginID:      "acme/test",
		PluginVersion: "1.2.0",
		ActivationID:  "act-1",
		WorkspaceID:   "ws-1",
		InvocationID:  "inv-1",
		Settings:      map[string]string{"refreshSeconds": "30"},
		Principal:     &abi.Principal{ID: "person-1", Name: "Avery"},
	})
	if err != nil {
		t.Fatalf("encode context: %v", err)
	}

	assertJSONKeys(t, encoded, "pluginId", "pluginVersion", "activationId", "workspaceId", "invocationId", "settings", "principal")

	callJSON := `{"method":"log.write","params":{"level":"info","message":"hello"}}`
	var call abi.HostCall
	if err := json.Unmarshal([]byte(callJSON), &call); err != nil {
		t.Fatalf("decode host call: %v", err)
	}

	if call.Method != abi.MethodLogWrite {
		t.Fatalf("unexpected host method %q", call.Method)
	}

	var logParams abi.LogParams
	if err := json.Unmarshal(call.Params, &logParams); err != nil {
		t.Fatalf("decode log params: %v", err)
	}

	if logParams.Level != "info" || logParams.Message != "hello" {
		t.Fatalf("unexpected log params: %+v", logParams)
	}

	responseJSON := `{"result":{"ok":true}}`
	var response abi.Response
	if err := json.Unmarshal([]byte(responseJSON), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if response.Error != nil || string(response.Result) != `{"ok":true}` {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func assertJSONKeys(t *testing.T, data []byte, keys ...string) {
	t.Helper()

	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatalf("decode JSON object: %v", err)
	}

	for _, key := range keys {
		if _, ok := object[key]; !ok {
			t.Fatalf("JSON %s is missing key %q", data, key)
		}
	}
}

func TestSDKGuest(t *testing.T) {
	runtime := sharedRuntime(t)
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())
	caller := newTestCaller()
	caller.secrets["apiKey"] = "s3cr3t"

	first, err := httpInvoke(t, module, caller, "GET", "/counter", nil)
	if err != nil {
		t.Fatalf("counter first: %v", err)
	}

	second, err := httpInvoke(t, module, caller, "GET", "/counter", nil)
	if err != nil {
		t.Fatalf("counter second: %v", err)
	}

	firstResult := decodeHTTPResult(t, first)
	secondResult := decodeHTTPResult(t, second)
	if !strings.Contains(string(firstResult.Body), `"count":1`) || !strings.Contains(string(secondResult.Body), `"count":1`) {
		t.Fatalf("fresh instances must each start at one: first=%s second=%s", firstResult.Body, secondResult.Body)
	}

	infoRaw, err := httpInvoke(t, module, caller, "GET", "/info/alpha", []byte("hello"))
	if err != nil {
		t.Fatalf("info: %v", err)
	}

	infoHTTP := decodeHTTPResult(t, infoRaw)
	if infoHTTP.Status != 200 || infoHTTP.Headers["Content-Type"][0] != "application/json" {
		t.Fatalf("unexpected HTTP metadata: %+v", infoHTTP)
	}

	var info struct {
		Name       string      `json:"name"`
		Path       string      `json:"path"`
		Body       string      `json:"body"`
		Invocation abi.Context `json:"invocation"`
	}
	if err := json.Unmarshal(infoHTTP.Body, &info); err != nil {
		t.Fatalf("decode info: %v", err)
	}

	expected := testContext()
	if info.Name != "alpha" || info.Body != "hello" || info.Invocation.PluginID != expected.PluginID ||
		info.Invocation.PluginVersion != expected.PluginVersion || info.Invocation.ActivationID != expected.ActivationID ||
		info.Invocation.WorkspaceID != expected.WorkspaceID || info.Invocation.InvocationID != expected.InvocationID ||
		info.Invocation.Principal == nil || info.Invocation.Principal.ID != expected.Principal.ID || info.Invocation.Principal.Name != expected.Principal.Name {
		t.Fatalf("unexpected invocation: %+v", info)
	}

	clientsRaw, err := httpInvoke(t, module, caller, "POST", "/clients", []byte("echo-body"))
	if err != nil {
		t.Fatalf("clients: %v", err)
	}

	clientsHTTP := decodeHTTPResult(t, clientsRaw)
	var clients struct {
		Value        string   `json:"value"`
		Found        bool     `json:"found"`
		Keys         []string `json:"keys"`
		Secret       string   `json:"secret"`
		SecretFound  bool     `json:"secretFound"`
		MissingFound bool     `json:"missingFound"`
		API          struct {
			Status int    `json:"status"`
			Body   []byte `json:"body"`
		} `json:"api"`
		Fetch struct {
			Status int    `json:"status"`
			Body   []byte `json:"body"`
		} `json:"fetch"`
		LogErrors []bool `json:"logErrors"`
		Echo      string `json:"echo"`
	}
	if err := json.Unmarshal(clientsHTTP.Body, &clients); err != nil {
		t.Fatalf("decode clients result %s: %v", clientsHTTP.Body, err)
	}

	if clients.Value != "one" || !clients.Found || len(clients.Keys) != 1 || clients.Keys[0] != "alpha" ||
		clients.Secret != "s3cr3t" || !clients.SecretFound || clients.MissingFound || clients.Echo != "echo-body" ||
		string(clients.API.Body) != "api:/api/v1/ping" || string(clients.Fetch.Body) != "fetch:https://status.example.com/check" ||
		clients.LogErrors[0] || clients.LogErrors[1] || clients.LogErrors[2] {
		t.Fatalf("unexpected clients result: %+v", clients)
	}

	logs := caller.snapshotLogs()
	if len(logs) != 4 || logs[0].Message != "client log" || logs[1].Level != "warn" || logs[2].Level != "debug" || logs[3].Level != "error" {
		t.Fatalf("unexpected logs: %+v", logs)
	}

	eventRequest := abi.Request{
		Type:    abi.TypeEvent,
		Context: testContext(),
		Payload: json.RawMessage(`{"type":"deployment.finished","data":{"id":1}}`),
	}
	if _, err := module.Invoke(context.Background(), eventRequest, caller); err != nil {
		t.Fatalf("event: %v", err)
	}

	scheduleRequest := abi.Request{
		Type:    abi.TypeSchedule,
		Context: testContext(),
		Payload: json.RawMessage(`{"id":"s1","name":"refresh"}`),
	}
	if _, err := module.Invoke(context.Background(), scheduleRequest, caller); err != nil {
		t.Fatalf("schedule: %v", err)
	}

	lifecycleRequest := abi.Request{
		Type:    abi.TypeLifecycle,
		Context: testContext(),
		Payload: json.RawMessage(`{"event":"activate"}`),
	}
	if _, err := module.Invoke(context.Background(), lifecycleRequest, caller); err != nil {
		t.Fatalf("lifecycle: %v", err)
	}

	logs = caller.snapshotLogs()
	joined := make([]string, len(logs))
	for i, entry := range logs {
		joined[i] = entry.Message
	}

	allLogs := strings.Join(joined, "\n")
	if !strings.Contains(allLogs, "event:deployment.finished:{\"id\":1}") ||
		!strings.Contains(allLogs, "schedule:refresh:s1") ||
		!strings.Contains(allLogs, "lifecycle:activate") {
		t.Fatalf("missing event, schedule or lifecycle log: %s", allLogs)
	}

	if _, err := module.Invoke(context.Background(), abi.Request{
		Type:    abi.TypeEvent,
		Context: testContext(),
		Payload: json.RawMessage(`{"type":"missing.event"}`),
	}, caller); KindOf(err) != KindGuest {
		t.Fatalf("unknown event kind = %v, err = %v", KindOf(err), err)
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/guest-error", nil); KindOf(err) != KindGuest {
		t.Fatalf("guest error kind = %v, err = %v", KindOf(err), err)
	} else {
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != abi.CodePermissionDenied {
			t.Fatalf("guest error = %+v", typed)
		}
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/panic", nil); KindOf(err) != KindGuest || !strings.Contains(err.Error(), "panicked") {
		t.Fatalf("handler panic kind = %v, err = %v", KindOf(err), err)
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/missing", nil); err != nil {
		t.Fatalf("missing route should return 404: %v", err)
	} else {
		result := decodeHTTPResult(t, mustHTTPResult(t, module, caller, "GET", "/missing", nil))
		if result.Status != 404 {
			t.Fatalf("missing route status = %d", result.Status)
		}
	}

	notAllowed, err := httpInvoke(t, module, caller, "POST", "/counter", nil)
	if err != nil {
		t.Fatalf("method not allowed: %v", err)
	}

	if decodeHTTPResult(t, notAllowed).Status != 405 {
		t.Fatalf("expected 405 for wrong method")
	}
}

func mustHTTPResult(t *testing.T, module *Module, caller Caller, method, path string, body []byte) json.RawMessage {
	t.Helper()

	raw, err := httpInvoke(t, module, caller, method, path, body)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, path, err)
	}

	return raw
}

func TestIsolation(t *testing.T) {
	t.Setenv("RUNTIME_MASTER_KEY", "host-only-secret")
	t.Setenv("PATH", "/host/path")

	runtime := sharedRuntime(t)
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())
	caller := newTestCaller()

	raw, err := httpInvoke(t, module, caller, "GET", "/isolation", nil)
	if err != nil {
		t.Fatalf("isolation: %v", err)
	}

	body := decodeHTTPResult(t, raw).Body
	var result struct {
		FileRead  string   `json:"fileRead"`
		FileErr   string   `json:"fileErr"`
		LocalRead string   `json:"localRead"`
		LocalErr  string   `json:"localErr"`
		StatErr   string   `json:"statErr"`
		MkdirErr  string   `json:"mkdirErr"`
		PathEnv   string   `json:"pathEnv"`
		SecretEnv string   `json:"secretEnv"`
		Args      []string `json:"args"`
		DialErr   string   `json:"dialErr"`
		ExecErr   string   `json:"execErr"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatalf("decode isolation result %s: %v", body, err)
	}

	if result.FileRead != "" || result.FileErr == "" || result.LocalRead != "" || result.LocalErr == "" ||
		result.StatErr == "" || result.MkdirErr == "" || result.PathEnv != "" || result.SecretEnv != "" ||
		result.DialErr == "" || result.ExecErr == "" || len(result.Args) != 0 {
		t.Fatalf("guest escaped its sandbox: %+v", result)
	}
}

func TestGuestFailures(t *testing.T) {
	runtime := sharedRuntime(t)
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())
	caller := newTestCaller()

	if _, err := httpInvoke(t, module, caller, "GET", "/exit", nil); KindOf(err) != KindExit {
		t.Fatalf("exit kind = %v, err = %v", KindOf(err), err)
	} else if !strings.Contains(err.Error(), "code 3") {
		t.Fatalf("exit error should name the code: %v", err)
	}

	allocLimits := DefaultLimits()
	allocLimits.MemoryBytes = 64 << 20
	allocModule := openGuest(t, runtime, "sdkguest", allocLimits)
	if _, err := httpInvoke(t, allocModule, caller, "GET", "/allocate", nil); KindOf(err) != KindMemory {
		t.Fatalf("allocation kind = %v, err = %v", KindOf(err), err)
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/recursion", nil); KindOf(err) == "" {
		t.Fatalf("recursion should return a typed error, got %v", err)
	} else {
		t.Logf("recursion error: %v", err)
	}

	panicCaller := newTestCaller()
	panicCaller.writeLog = func(context.Context, LogEntry) error {
		panic("host logger exploded")
	}

	if _, err := httpInvoke(t, module, panicCaller, "GET", "/hostpanic", nil); KindOf(err) != KindHostPanic {
		t.Fatalf("host panic kind = %v, err = %v", KindOf(err), err)
	}

	// The runtime and module survive a host panic and the next call gets a fresh instance.
	if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); err != nil {
		t.Fatalf("call after host panic: %v", err)
	}
}

func TestLimits(t *testing.T) {
	runtime := sharedRuntime(t)
	caller := newTestCaller()

	t.Run("request", func(t *testing.T) {
		limits := DefaultLimits()
		limits.RequestBytes = 600
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/big", []byte(strings.Repeat("r", 2048)))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "request size") {
			t.Fatalf("request limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("response", func(t *testing.T) {
		limits := DefaultLimits()
		limits.ResponseBytes = 200
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/big", []byte(`{"size":300}`))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "response size") {
			t.Fatalf("response limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("log line", func(t *testing.T) {
		limits := DefaultLimits()
		limits.LogBytes = 1000
		limits.LineBytes = 100
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/log", []byte(`{"count":1,"size":200}`))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "log line") {
			t.Fatalf("log line limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("log total", func(t *testing.T) {
		limits := DefaultLimits()
		limits.LogBytes = 100
		limits.LineBytes = 80
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/log", []byte(`{"count":3,"size":50}`))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "log output") {
			t.Fatalf("log total limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("stdout line", func(t *testing.T) {
		limits := DefaultLimits()
		limits.LogBytes = 1000
		limits.LineBytes = 20
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/output", []byte(`{"stdout":40,"lines":1}`))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "log line") {
			t.Fatalf("stdout line limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("stdout total", func(t *testing.T) {
		limits := DefaultLimits()
		limits.LogBytes = 100
		limits.LineBytes = 80
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/output", []byte(`{"stdout":30,"lines":5}`))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "log output") {
			t.Fatalf("stdout total limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("streams become logs", func(t *testing.T) {
		limits := DefaultLimits()
		module := openGuest(t, runtime, "sdkguest", limits)
		streamCaller := newTestCaller()
		if _, err := httpInvoke(t, module, streamCaller, "POST", "/output", []byte(`{"stdout":3,"stderr":2,"lines":1}`)); err != nil {
			t.Fatalf("output: %v", err)
		}

		logs := streamCaller.snapshotLogs()
		if len(logs) != 2 || logs[0].Level != "info" || logs[0].Message != "ooo" || logs[1].Level != "error" || logs[1].Message != "ee" {
			t.Fatalf("unexpected stream logs: %+v", logs)
		}
	})

	t.Run("host calls", func(t *testing.T) {
		limits := DefaultLimits()
		limits.HostCalls = 2
		module := openGuest(t, runtime, "sdkguest", limits)
		_, err := httpInvoke(t, module, caller, "POST", "/log", []byte(`{"count":3,"size":5}`))
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "host call limit") {
			t.Fatalf("host call limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("host response", func(t *testing.T) {
		limits := DefaultLimits()
		limits.ResponseBytes = 200
		module := openGuest(t, runtime, "sdkguest", limits)
		bigCaller := newTestCaller()
		bigCaller.api = func(context.Context, APIRequest) (HTTPResponse, error) {
			return HTTPResponse{Status: 200, Body: []byte(strings.Repeat("a", 512))}, nil
		}

		_, err := httpInvoke(t, module, bigCaller, "POST", "/clients", []byte("body"))
		if KindOf(err) != KindLimit {
			t.Fatalf("host response limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("deadline", func(t *testing.T) {
		limits := DefaultLimits()
		limits.CallDeadline = 200 * time.Millisecond
		module := openGuest(t, runtime, "sdkguest", limits)
		start := time.Now()
		_, err := httpInvoke(t, module, caller, "GET", "/loop", nil)
		elapsed := time.Since(start)

		if KindOf(err) != KindDeadline {
			t.Fatalf("deadline kind = %v, err = %v", KindOf(err), err)
		}

		if elapsed > 5*time.Second {
			t.Fatalf("deadline took %s", elapsed)
		}

		if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); err != nil {
			t.Fatalf("call after deadline: %v", err)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		limits := DefaultLimits()
		limits.CallDeadline = 5 * time.Second
		module := openGuest(t, runtime, "sdkguest", limits)
		started := make(chan struct{})
		blocking := newTestCaller()
		blocking.writeLog = func(ctx context.Context, _ LogEntry) error {
			close(started)
			<-ctx.Done()

			return ctx.Err()
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type outcome struct {
			err error
		}

		done := make(chan outcome, 1)
		go func() {
			_, err := module.Invoke(ctx, abi.Request{
				Type:    abi.TypeHTTP,
				Context: testContext(),
				Payload: httpPayload(t, "POST", "/block", nil),
			}, blocking)
			done <- outcome{err: err}
		}()

		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("invocation did not reach the host call")
		}

		cancel()

		select {
		case result := <-done:
			if KindOf(result.err) != KindCancelled {
				t.Fatalf("cancel kind = %v, err = %v", KindOf(result.err), result.err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancelled invocation did not return")
		}
	})
}

func TestLimitsNormalize(t *testing.T) {
	defaults := DefaultLimits()
	normalized, err := Limits{}.Normalize()
	if err != nil || normalized != defaults {
		t.Fatalf("zero limits normalized to %+v, %v", normalized, err)
	}

	normalized, err = Limits{MemoryBytes: 1}.Normalize()
	if err != nil || normalized.MemoryBytes != 64<<10 {
		t.Fatalf("memory should round up to a page: %+v, %v", normalized, err)
	}

	tooLarge := []Limits{
		{MemoryBytes: MaxMemoryBytes + 1},
		{CallDeadline: MaxCallDeadline + 1},
		{ConcurrentCalls: MaxConcurrentCalls + 1},
		{QueuedCalls: MaxQueuedCalls + 1},
		{RequestBytes: MaxRequestBytes + 1},
		{ResponseBytes: MaxResponseBytes + 1},
		{LogBytes: MaxLogBytes + 1},
		{LineBytes: MaxLineBytes + 1},
		{HostCalls: MaxHostCalls + 1},
	}

	for _, limits := range tooLarge {
		if _, err := limits.Normalize(); err == nil {
			t.Fatalf("limits %+v should be refused", limits)
		}
	}

	if _, err := (Config{MaxConcurrentCalls: MaxGlobalConcurrency + 1}).Normalize(); err == nil {
		t.Fatal("global concurrency above maximum should be refused")
	}

	if _, err := (BreakerConfig{Failures: MaxFailureThreshold + 1}).Normalize(); err == nil {
		t.Fatal("breaker failures above maximum should be refused")
	}
}

func TestConcurrencyAndQueue(t *testing.T) {
	runtime := sharedRuntime(t)
	limits := DefaultLimits()
	limits.ConcurrentCalls = 1
	limits.QueuedCalls = 1
	limits.CallDeadline = 5 * time.Second
	module := openGuest(t, runtime, "sdkguest", limits)

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	blocking := newTestCaller()
	blocking.writeLog = func(ctx context.Context, _ LogEntry) error {
		started <- struct{}{}

		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	runBlock := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := module.Invoke(ctx, abi.Request{
				Type:    abi.TypeHTTP,
				Context: testContext(),
				Payload: httpPayload(t, "POST", "/block", nil),
			}, blocking)
			done <- err
		}()

		return done
	}

	firstDone := runBlock(context.Background())
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first call did not start")
	}

	secondDone := runBlock(context.Background())
	waitFor(t, "second call to queue", 5*time.Second, func() bool {
		return limiterWaiting(module.limiter) == 1
	})

	if _, err := httpInvoke(t, module, blocking, "POST", "/block", nil); KindOf(err) != KindBusy {
		t.Fatalf("third call kind = %v, err = %v", KindOf(err), err)
	}

	close(release)

	for index, done := range []<-chan error{firstDone, secondDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("queued call %d failed: %v", index, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("queued call %d did not finish", index)
		}
	}
}

func limiterWaiting(l *limiter) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.waiting
}

func TestGlobalConcurrencyAndQueue(t *testing.T) {
	runtime := newTestRuntime(t, Config{MaxConcurrentCalls: 1, MaxQueuedCalls: 1})
	moduleA := openGuest(t, runtime, "sdkguest", DefaultLimits())

	limitsB := DefaultLimits()
	limitsB.ConcurrentCalls = 2
	limitsB.QueuedCalls = 2
	limitsB.CallDeadline = 5 * time.Second
	moduleB := openGuest(t, runtime, "sdkguest", limitsB)

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	blocking := newTestCaller()
	blocking.writeLog = func(ctx context.Context, _ LogEntry) error {
		started <- struct{}{}

		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	invokeBlock := func(module *Module) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := module.Invoke(context.Background(), abi.Request{
				Type:    abi.TypeHTTP,
				Context: testContext(),
				Payload: httpPayload(t, "POST", "/block", nil),
			}, blocking)
			done <- err
		}()

		return done
	}

	firstDone := invokeBlock(moduleA)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("module A call did not start")
	}

	secondDone := invokeBlock(moduleB)
	waitFor(t, "module B call to wait for the global slot", 5*time.Second, func() bool {
		return limiterWaiting(runtime.global) == 1
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := moduleB.Invoke(ctx, abi.Request{
		Type:    abi.TypeHTTP,
		Context: testContext(),
		Payload: httpPayload(t, "POST", "/block", nil),
	}, blocking)
	if KindOf(err) != KindBusy {
		t.Fatalf("third global call kind = %v, err = %v", KindOf(err), err)
	}

	close(release)

	for index, done := range []<-chan error{firstDone, secondDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("global queued call %d failed: %v", index, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("global queued call %d did not finish", index)
		}
	}
}

func TestShutdownWaitsAndRefuses(t *testing.T) {
	runtime := newTestRuntime(t, Config{})
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())

	started := make(chan struct{})
	release := make(chan struct{})
	blocking := newTestCaller()
	blocking.writeLog = func(ctx context.Context, _ LogEntry) error {
		close(started)

		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	invokeDone := make(chan error, 1)
	go func() {
		_, err := module.Invoke(context.Background(), abi.Request{
			Type:    abi.TypeHTTP,
			Context: testContext(),
			Payload: httpPayload(t, "POST", "/block", nil),
		}, blocking)
		invokeDone <- err
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("call did not start")
	}

	shutdownDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		shutdownDone <- runtime.Shutdown(ctx)
	}()

	waitFor(t, "runtime to close for new calls", 5*time.Second, func() bool {
		runtime.mu.Lock()
		defer runtime.mu.Unlock()

		return runtime.closed
	})

	select {
	case err := <-shutdownDone:
		t.Fatalf("shutdown returned before the running call finished: %v", err)
	default:
	}

	close(release)

	select {
	case err := <-invokeDone:
		if err != nil {
			t.Fatalf("running call failed during graceful shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("running call did not finish")
	}

	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("graceful shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not return")
	}

	if _, err := httpInvoke(t, module, blocking, "GET", "/counter", nil); KindOf(err) != KindClosed {
		t.Fatalf("call after shutdown kind = %v, err = %v", KindOf(err), err)
	}

	if _, err := runtime.Open(context.Background(), handModule([]byte(`{"result":null}`)), DefaultLimits()); KindOf(err) != KindClosed {
		t.Fatalf("open after shutdown kind = %v, err = %v", KindOf(err), err)
	}
}

func TestShutdownLimitCancelsRunningCall(t *testing.T) {
	runtime := newTestRuntime(t, Config{})
	limits := DefaultLimits()
	limits.CallDeadline = 10 * time.Second
	module := openGuest(t, runtime, "sdkguest", limits)

	started := make(chan struct{})
	blocking := newTestCaller()
	blocking.writeLog = func(ctx context.Context, _ LogEntry) error {
		close(started)
		<-ctx.Done()

		return ctx.Err()
	}

	invokeDone := make(chan error, 1)
	go func() {
		_, err := module.Invoke(context.Background(), abi.Request{
			Type:    abi.TypeHTTP,
			Context: testContext(),
			Payload: httpPayload(t, "POST", "/block", nil),
		}, blocking)
		invokeDone <- err
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("call did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := runtime.Shutdown(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown error = %v, want deadline exceeded", err)
	}

	select {
	case err := <-invokeDone:
		if KindOf(err) != KindCancelled {
			t.Fatalf("cancelled call kind = %v, err = %v", KindOf(err), err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled call did not return after shutdown limit")
	}
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *testClock) Set(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *testClock) Advance(duration time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(duration)
	c.mu.Unlock()
}

func TestCircuitBreaker(t *testing.T) {
	clock := breakerClock
	clock.Set(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	runtime := sharedBreakerRuntime(t)
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())
	caller := newTestCaller()

	failExit := func() {
		if _, err := httpInvoke(t, module, caller, "GET", "/exit", nil); KindOf(err) != KindExit {
			t.Fatalf("exit kind = %v, err = %v", KindOf(err), err)
		}
	}

	for i := 0; i < 4; i++ {
		failExit()
	}

	status := module.Circuit()
	if status.State != BreakerClosed || status.Failures != 4 || status.Total != 4 {
		t.Fatalf("status after four failures: %+v", status)
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); err != nil {
		t.Fatalf("success before opening: %v", err)
	}

	status = module.Circuit()
	if status.State != BreakerClosed || status.Failures != 0 || status.Total != 4 {
		t.Fatalf("success should clear the failure window: %+v", status)
	}

	for i := 0; i < 5; i++ {
		failExit()
	}

	status = module.Circuit()
	if status.State != BreakerOpen || status.Failures != 5 || status.Total != 9 || status.Reason == "" ||
		!status.Retry.Equal(clock.Now().Add(time.Minute)) {
		t.Fatalf("status after five failures: %+v", status)
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); KindOf(err) != KindCircuitOpen {
		t.Fatalf("open circuit call kind = %v, err = %v", KindOf(err), err)
	}

	clock.Advance(30 * time.Second)
	if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); KindOf(err) != KindCircuitOpen {
		t.Fatalf("call during cool-down kind = %v, err = %v", KindOf(err), err)
	}

	clock.Advance(31 * time.Second)
	failExit()

	status = module.Circuit()
	if status.State != BreakerOpen || status.Total != 10 || !status.Retry.Equal(clock.Now().Add(2*time.Minute)) {
		t.Fatalf("status after failed half-open trial: %+v", status)
	}

	clock.Advance(2 * time.Minute)
	if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); err != nil {
		t.Fatalf("half-open trial success: %v", err)
	}

	status = module.Circuit()
	if status.State != BreakerClosed || status.Failures != 0 || status.Total != 10 {
		t.Fatalf("status after recovery: %+v", status)
	}

	// A successful call resets exponential cool-down back to the base.
	for i := 0; i < 5; i++ {
		failExit()
	}

	status = module.Circuit()
	if !status.Retry.Equal(clock.Now().Add(time.Minute)) {
		t.Fatalf("cool-down should reset to the base: %+v", status)
	}

	module.Reset()
	status = module.Circuit()
	if status.State != BreakerClosed || status.Failures != 0 || status.Total != 15 {
		t.Fatalf("status after reset: %+v", status)
	}

	if _, err := httpInvoke(t, module, caller, "GET", "/counter", nil); err != nil {
		t.Fatalf("call after reset: %v", err)
	}
}

func TestCircuitFailureWindow(t *testing.T) {
	clock := breakerClock
	clock.Set(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	runtime := sharedBreakerRuntime(t)
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())
	caller := newTestCaller()

	for i := 0; i < 3; i++ {
		_, _ = httpInvoke(t, module, caller, "GET", "/exit", nil)
	}

	clock.Advance(61 * time.Second)
	for i := 0; i < 2; i++ {
		_, _ = httpInvoke(t, module, caller, "GET", "/exit", nil)
	}

	status := module.Circuit()
	if status.State != BreakerClosed || status.Failures != 2 {
		t.Fatalf("old failures should leave the window: %+v", status)
	}

	for i := 0; i < 3; i++ {
		_, _ = httpInvoke(t, module, caller, "GET", "/exit", nil)
	}

	status = module.Circuit()
	if status.State != BreakerOpen || status.Failures != 5 {
		t.Fatalf("five failures inside the window should open the circuit: %+v", status)
	}
}

func TestCircuitCoolDownCap(t *testing.T) {
	clock := breakerClock
	clock.Set(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	runtime := sharedBreakerRuntime(t)
	module := openGuest(t, runtime, "sdkguest", DefaultLimits())
	caller := newTestCaller()

	for round := 0; round < 12; round++ {
		for i := 0; i < 5; i++ {
			_, _ = httpInvoke(t, module, caller, "GET", "/exit", nil)
		}

		status := module.Circuit()
		if status.State != BreakerOpen {
			t.Fatalf("round %d should be open: %+v", round, status)
		}

		coolDown := status.Retry.Sub(clock.Now())
		if coolDown > time.Hour {
			t.Fatalf("round %d cool-down %s exceeds one hour", round, coolDown)
		}

		clock.Advance(coolDown)
		_, _ = httpInvoke(t, module, caller, "GET", "/exit", nil)
	}

	status := module.Circuit()
	if status.State != BreakerOpen {
		t.Fatalf("final status: %+v", status)
	}

	coolDown := status.Retry.Sub(clock.Now())
	if coolDown != time.Hour {
		t.Fatalf("cool-down should cap at one hour, got %s", coolDown)
	}
}

func TestModuleCacheBound(t *testing.T) {
	runtime := newTestRuntime(t, Config{MaxCacheBytes: 6000})
	responseA := []byte(`{"result":"a"}`)
	responseB := []byte(`{"result":"b"}`)
	moduleA := openGuestModule(t, runtime, handModule(responseA), DefaultLimits())
	moduleB := openGuestModule(t, runtime, handModule(responseB), DefaultLimits())
	caller := newTestCaller()

	keyCount := runtime.cacheEntries()
	if keyCount > 1 {
		t.Fatalf("cache holds %d entries, bound allows one", keyCount)
	}

	resultA, err := moduleA.Invoke(context.Background(), abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: json.RawMessage(`{}`)}, caller)
	if err != nil || string(resultA) != `"a"` {
		t.Fatalf("module A result = %s, %v", resultA, err)
	}

	resultB, err := moduleB.Invoke(context.Background(), abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: json.RawMessage(`{}`)}, caller)
	if err != nil || string(resultB) != `"b"` {
		t.Fatalf("module B result = %s, %v", resultB, err)
	}
}

func TestModuleCacheRetainsClosedModule(t *testing.T) {
	runtime := newTestRuntime(t, Config{})
	source := resultModule(`"cached"`)
	caller := newTestCaller()

	module := openGuestModule(t, runtime, source, DefaultLimits())
	if _, err := module.Invoke(context.Background(), abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: json.RawMessage(`{}`)}, caller); err != nil {
		t.Fatalf("first invoke: %v", err)
	}

	if err := module.Close(context.Background()); err != nil {
		t.Fatalf("close: %v", err)
	}

	if runtime.cacheEntries() != 1 {
		t.Fatalf("closed module should remain cached, entries = %d", runtime.cacheEntries())
	}

	reopened := openGuestModule(t, runtime, source, DefaultLimits())
	result, err := reopened.Invoke(context.Background(), abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: json.RawMessage(`{}`)}, caller)
	if err != nil || string(result) != `"cached"` {
		t.Fatalf("cached reopen result = %s, err = %v", result, err)
	}

	if runtime.cacheEntries() != 1 {
		t.Fatalf("reopened module should reuse cache, entries = %d", runtime.cacheEntries())
	}
}

func TestGlobalMemoryBudget(t *testing.T) {
	const perCall = 16 << 20

	runtime := newTestRuntime(t, Config{MaxConcurrentCalls: 4, MaxQueuedCalls: 4, MaxActiveMemoryBytes: 2*perCall + 2<<20})
	limits := DefaultLimits()
	limits.MemoryBytes = perCall
	limits.ConcurrentCalls = 4
	limits.QueuedCalls = 4
	limits.CallDeadline = 5 * time.Second
	module := openGuest(t, runtime, "sdkguest", limits)

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	blocking := newTestCaller()
	blocking.writeLog = func(ctx context.Context, _ LogEntry) error {
		started <- struct{}{}

		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	runBlock := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := module.Invoke(ctx, abi.Request{
				Type:    abi.TypeHTTP,
				Context: testContext(),
				Payload: httpPayload(t, "POST", "/block", nil),
			}, blocking)
			done <- err
		}()

		return done
	}

	firstDone := runBlock(context.Background())
	secondDone := runBlock(context.Background())

	for index := 0; index < 2; index++ {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("call did not start")
		}
	}

	queuedCtx, cancelQueued := context.WithTimeout(context.Background(), 100*time.Millisecond)

	_, err := module.Invoke(queuedCtx, abi.Request{
		Type:    abi.TypeHTTP,
		Context: testContext(),
		Payload: httpPayload(t, "POST", "/block", nil),
	}, blocking)
	cancelQueued()

	if KindOf(err) != KindDeadline {
		t.Fatalf("call over the memory budget kind = %v, err = %v", KindOf(err), err)
	}

	small := newTestRuntime(t, Config{MaxActiveMemoryBytes: perCall / 2})
	tooLarge := openGuestModule(t, small, handModule([]byte(`{"result":null}`)), DefaultLimits())

	if _, err := httpInvoke(t, tooLarge, newTestCaller(), "GET", "/counter", nil); KindOf(err) != KindBusy {
		t.Fatalf("single call larger than the budget kind = %v, err = %v", KindOf(err), err)
	}

	close(release)

	for index, done := range []<-chan error{firstDone, secondDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("call %d failed: %v", index, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("call %d did not finish", index)
		}
	}
}

func TestOpenRefusesOversizedModuleShapes(t *testing.T) {
	runtime := newTestRuntime(t, Config{})

	largeSource := make([]byte, MaxModuleBytes+1)
	copy(largeSource, []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})

	if _, err := runtime.Open(context.Background(), largeSource, DefaultLimits()); KindOf(err) != KindLimit {
		t.Fatalf("oversized source kind = %v, err = %v", KindOf(err), err)
	}

	tooManyFunctions := append([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
		encodeSection(3, encodeULEB(MaxModuleFunctions+1))...)

	if _, err := runtime.Open(context.Background(), tooManyFunctions, DefaultLimits()); KindOf(err) != KindLimit {
		t.Fatalf("too many functions kind = %v, err = %v", KindOf(err), err)
	}

	largeTableSection := append(encodeULEB(1), 0x70, 0x00)
	largeTableSection = append(largeTableSection, encodeULEB(MaxModuleTableEntries+1)...)
	largeTable := append([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
		encodeSection(4, largeTableSection)...)

	if _, err := runtime.Open(context.Background(), largeTable, DefaultLimits()); KindOf(err) != KindLimit {
		t.Fatalf("large table kind = %v, err = %v", KindOf(err), err)
	}

	multipleMemories := append([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00},
		encodeSection(5, []byte{0x02, 0x00, 0x01, 0x00, 0x01})...)

	if _, err := runtime.Open(context.Background(), multipleMemories, DefaultLimits()); KindOf(err) != KindInvalidModule {
		t.Fatalf("multiple memories kind = %v, err = %v", KindOf(err), err)
	}
}

func TestCompileDeadlineStopsLargeModule(t *testing.T) {
	runtime := newTestRuntime(t, Config{CompileDeadline: time.Millisecond})
	builder := &wasmBuilder{memoryPages: 1}
	builder.types = append(builder.types, []byte{0x60, 0x00, 0x00})

	for index := 0; index < 20000; index++ {
		builder.funcs = append(builder.funcs, wasmFunc{typeIdx: 0, body: []byte{0x0b}})
	}

	builder.exports = append(builder.exports,
		wasmExport{name: "_initialize", kind: 0, index: 0},
		wasmExport{name: "vontask_alloc", kind: 0, index: 1},
		wasmExport{name: "vontask_handle", kind: 0, index: 2},
		wasmExport{name: "memory", kind: 2, index: 0},
	)

	started := time.Now()
	_, err := runtime.Open(context.Background(), builder.build(), DefaultLimits())
	elapsed := time.Since(started)

	if KindOf(err) != KindDeadline {
		t.Fatalf("compile over the deadline kind = %v, err = %v", KindOf(err), err)
	}

	if elapsed > 5*time.Second {
		t.Fatalf("compile ignored the deadline for %s", elapsed)
	}
}

func TestConcurrentCompilationIsSharedAndBounded(t *testing.T) {
	sharedRuntime := newTestRuntime(t, Config{})
	builder := minimalModule(nil)
	builder.types = append(builder.types, []byte{0x60, 0x00, 0x00})
	emptyType := uint32(len(builder.types) - 1)

	for range 12000 {
		builder.funcs = append(builder.funcs, wasmFunc{typeIdx: emptyType, body: []byte{0x0b}})
	}

	source := builder.build()
	const callers = 12
	start := make(chan struct{})
	failures := make(chan error, callers)

	for range callers {
		go func() {
			<-start
			module, err := sharedRuntime.Open(context.Background(), source, DefaultLimits())
			if err == nil {
				_ = module.Close(context.Background())
			}

			failures <- err
		}()
	}

	close(start)

	for range callers {
		if err := <-failures; err != nil {
			t.Fatalf("concurrent open: %v", err)
		}
	}

	if attempts := sharedRuntime.compileAttempts.Load(); attempts != 1 {
		t.Fatalf("compiled %d times for one digest, want 1", attempts)
	}

	for range maxConcurrentCompiles {
		sharedRuntime.compiles <- struct{}{}
	}

	defer func() {
		for range maxConcurrentCompiles {
			<-sharedRuntime.compiles
		}
	}()

	other := resultModule(`"other"`)
	_, err := sharedRuntime.Open(context.Background(), other, DefaultLimits())
	if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "compilation refused") {
		t.Fatalf("refused compilation kind = %v, err = %v", KindOf(err), err)
	}
}

func openGuestModule(t *testing.T, runtime *Runtime, source []byte, limits Limits) *Module {
	t.Helper()

	module, err := runtime.Open(context.Background(), source, limits)
	if err != nil {
		t.Fatalf("open module: %v", err)
	}

	t.Cleanup(func() {
		_ = module.Close(context.Background())
	})

	return module
}

func (r *Runtime) cacheEntries() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.entries)
}
