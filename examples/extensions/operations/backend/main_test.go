package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/vontask/runtime/sdk/plugin"
)

func newTestApp() (*plugin.App, *plugin.FakeHost) {
	host := plugin.NewFakeHost()
	return newApp(plugin.Options{Host: host}), host
}

func invocation() plugin.Invocation {
	return plugin.Invocation{
		PluginID: "examples/operations", PluginVersion: "1.0.0", ActivationID: "act-1",
		WorkspaceID: "ws-1", InvocationID: "inv-1",
		Settings: map[string]string{
			"statusURL":          "https://status.example.com/api/health",
			"alertOnDeployments": "true",
		},
	}
}

func call(t *testing.T, app *plugin.App, requestType plugin.RequestType, payload any) plugin.Response {
	t.Helper()

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}

	return app.HandleRequest(context.Background(), plugin.Request{
		Type:    requestType,
		Context: invocation(),
		Payload: encoded,
	})
}

func httpCall(t *testing.T, app *plugin.App, method, path string) (plugin.HTTPResponse, *plugin.Error) {
	t.Helper()

	response := call(t, app, plugin.TypeHTTP, plugin.HTTPRequest{Method: method, Path: path})
	if response.Error != nil {
		return plugin.HTTPResponse{}, response.Error
	}

	var decoded plugin.HTTPResponse
	if err := json.Unmarshal(response.Result, &decoded); err != nil {
		t.Fatalf("decode response %s: %v", response.Result, err)
	}

	return decoded, nil
}

func decodeBody(t *testing.T, response plugin.HTTPResponse) map[string]any {
	t.Helper()

	var decoded map[string]any
	if err := json.Unmarshal(response.Body, &decoded); err != nil {
		t.Fatalf("decode body %s: %v", response.Body, err)
	}

	return decoded
}

func TestLifecycleSeedsCountersAndLogs(t *testing.T) {
	app, host := newTestApp()

	for _, lifecycle := range []string{plugin.LifecycleActivate, plugin.LifecycleDeactivate} {
		response := call(t, app, plugin.TypeLifecycle, plugin.Lifecycle{Event: lifecycle})
		if response.Error != nil {
			t.Fatalf("unexpected error: %+v", response.Error)
		}
	}

	if len(host.Logs) != 2 {
		t.Fatalf("logs = %+v", host.Logs)
	}

	response, failure := httpCall(t, app, http.MethodGet, "/status")
	if failure != nil {
		t.Fatalf("status failed: %+v", failure)
	}

	body := decodeBody(t, response)
	if body["counters"].(map[string]any)["checks"].(float64) != 0 {
		t.Fatalf("counters were not seeded: %v", body)
	}
}

func TestEventsRecordCountsAndAlerts(t *testing.T) {
	app, host := newTestApp()

	events := []struct {
		kind  string
		alert bool
	}{
		{"deployment.finished", false},
		{"deployment.failed", true},
		{"attention.raised", true},
		{"attention.resolved", false},
		{"agent.offline", true},
		{"agent.online", false},
		{"operation.updated", false},
	}

	for index, event := range events {
		data := `{"type":"` + event.kind + `","resourceId":"res-1","state":"ready","time":"2027-01-02T00:00:00Z"}`
		response := call(t, app, plugin.TypeEvent, plugin.Event{
			Type: event.kind,
			Data: json.RawMessage(data),
		})
		if response.Error != nil {
			t.Fatalf("%s failed: %+v", event.kind, response.Error)
		}

		_ = index
	}

	status, failure := httpCall(t, app, http.MethodGet, "/status")
	if failure != nil {
		t.Fatalf("status failed: %+v", failure)
	}

	body := decodeBody(t, status)
	counters := body["counters"].(map[string]any)
	if counters["events"].(float64) != 7 || counters["alerts"].(float64) != 3 {
		t.Fatalf("counters = %v", counters)
	}

	recent := body["events"].([]any)
	if len(recent) != 7 {
		t.Fatalf("events = %v", recent)
	}

	if recent[0].(map[string]any)["type"] != "operation.updated" {
		t.Fatalf("events are not newest first: %v", recent[0])
	}

	warned := false
	for _, line := range host.Logs {
		if line.Level == "warn" {
			warned = true
		}
	}

	if !warned {
		t.Fatalf("expected warning logs for alerts: %+v", host.Logs)
	}
}

func TestScheduleFetchesWithSecretToken(t *testing.T) {
	app, host := newTestApp()
	host.Secrets["apiToken"] = "test-token-value"
	fetches := 0
	host.FetchHandler = func(_ context.Context, request plugin.FetchRequest) (plugin.FetchResponse, error) {
		fetches++
		if request.Method != http.MethodGet || request.URL != "https://status.example.com/api/health" {
			t.Fatalf("unexpected fetch request: %+v", request)
		}

		if request.Headers["Authorization"][0] != "Bearer test-token-value" {
			t.Fatalf("missing bearer token: %+v", request.Headers)
		}

		if request.Headers["Accept"][0] != "application/json" {
			t.Fatalf("missing accept header: %+v", request.Headers)
		}

		return plugin.FetchResponse{Status: http.StatusOK, Body: []byte(`{"ok":true}`)}, nil
	}

	response := call(t, app, plugin.TypeSchedule, plugin.Schedule{ID: "sched-1", Name: "health-check"})
	if response.Error != nil {
		t.Fatalf("schedule failed: %+v", response.Error)
	}

	if fetches != 1 {
		t.Fatalf("fetches = %d", fetches)
	}

	status, failure := httpCall(t, app, http.MethodGet, "/status")
	if failure != nil {
		t.Fatalf("status failed: %+v", failure)
	}

	body := decodeBody(t, status)
	check := body["lastCheck"].(map[string]any)
	if check["ok"] != true || check["tokenUsed"] != true || check["status"].(float64) != 200 {
		t.Fatalf("last check = %v", check)
	}

	for _, line := range host.Logs {
		if line.Message == "test-token-value" {
			t.Fatalf("secret value leaked into logs: %+v", host.Logs)
		}
	}
}

func TestCheckWithoutSecretAndFailure(t *testing.T) {
	app, host := newTestApp()
	host.FetchHandler = func(_ context.Context, request plugin.FetchRequest) (plugin.FetchResponse, error) {
		if _, present := request.Headers["Authorization"]; present {
			t.Fatalf("authorization header sent without a secret: %+v", request.Headers)
		}

		return plugin.FetchResponse{Status: http.StatusServiceUnavailable}, nil
	}

	_, failure := httpCall(t, app, http.MethodPost, "/check")
	if failure == nil || failure.Code != plugin.CodeUnavailable {
		t.Fatalf("failure = %+v", failure)
	}

	config, failure := httpCall(t, app, http.MethodGet, "/config")
	if failure != nil {
		t.Fatalf("config failed: %+v", failure)
	}

	body := decodeBody(t, config)
	if body["apiTokenConfigured"] != false || body["statusURL"] != "https://status.example.com/api/health" {
		t.Fatalf("config = %v", body)
	}
}

func TestAcknowledgeResetsAlerts(t *testing.T) {
	app, _ := newTestApp()
	call(t, app, plugin.TypeEvent, plugin.Event{Type: "attention.raised"})

	response, failure := httpCall(t, app, http.MethodPost, "/acknowledge")
	if failure != nil {
		t.Fatalf("acknowledge failed: %+v", failure)
	}

	if decodeBody(t, response)["alerts"].(float64) != 0 {
		t.Fatalf("alerts were not reset: %s", response.Body)
	}

	unknown := call(t, app, plugin.TypeEvent, plugin.Event{Type: "unknown.event"})
	if unknown.Error == nil || unknown.Error.Code != plugin.CodeNotFound {
		t.Fatalf("unhandled event response = %+v", unknown)
	}
}
