package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vontask/runtime/sdk/plugin"
)

func newTestApp() (*plugin.App, *plugin.FakeHost) {
	host := plugin.NewFakeHost()
	return newApp(plugin.Options{Host: host}), host
}

func requestContext() plugin.Invocation {
	return plugin.Invocation{
		PluginID: "examples/maintenance-notes", PluginVersion: "1.0.0", ActivationID: "act-1",
		WorkspaceID: "ws-1", InvocationID: "inv-1",
		Principal: &plugin.Principal{ID: "user-1", Name: "Ada"},
		Settings:  map[string]string{"authorName": "Maintenance", "defaultSeverity": "warn"},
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
		Context: requestContext(),
		Payload: encoded,
	})
}

func httpCall(
	t *testing.T,
	app *plugin.App,
	method, path, query string,
	body any,
) (plugin.HTTPResponse, *plugin.Error) {
	t.Helper()

	request := plugin.HTTPRequest{Method: method, Path: path, Query: query}
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode body: %v", err)
		}

		request.Body = encoded
	}

	response := call(t, app, plugin.TypeHTTP, request)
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

func TestLifecycleWritesLog(t *testing.T) {
	app, host := newTestApp()

	response := call(t, app, plugin.TypeLifecycle, plugin.Lifecycle{Event: plugin.LifecycleDeactivate})
	if response.Error != nil {
		t.Fatalf("unexpected error: %+v", response.Error)
	}

	if len(host.Logs) != 1 || !strings.Contains(host.Logs[0].Message, "deactivate") {
		t.Fatalf("unexpected logs: %+v", host.Logs)
	}
}

func TestHealthAndSettings(t *testing.T) {
	app, _ := newTestApp()

	response, failure := httpCall(t, app, http.MethodGet, "/health", "", nil)
	if failure != nil {
		t.Fatalf("unexpected error: %+v", failure)
	}

	body := decodeBody(t, response)
	if body["status"] != "ok" {
		t.Fatalf("unexpected body: %v", body)
	}

	settings := body["settings"].(map[string]any)
	if settings["authorName"] != "Maintenance" || settings["defaultSeverity"] != "warn" {
		t.Fatalf("settings were not passed through: %v", settings)
	}
}

func TestCreateListUpdateDelete(t *testing.T) {
	app, host := newTestApp()

	created, failure := httpCall(t, app, http.MethodPost, "/notes", "", map[string]any{
		"scopeKind": "instance", "scopeId": "inst-1", "title": "Disk swap", "body": "Replace the failing disk.",
	})
	if failure != nil {
		t.Fatalf("create failed: %+v", failure)
	}

	if created.Status != http.StatusCreated {
		t.Fatalf("status = %d", created.Status)
	}

	note := decodeBody(t, created)
	if note["severity"] != "warn" || note["author"] != "Ada" {
		t.Fatalf("defaults were not applied: %v", note)
	}

	id := note["id"].(string)

	listed, failure := httpCall(t, app, http.MethodGet, "/notes", "scopeKind=instance&scopeId=inst-1", nil)
	if failure != nil {
		t.Fatalf("list failed: %+v", failure)
	}

	if listed.Status != http.StatusOK || !strings.Contains(string(listed.Body), "Disk swap") {
		t.Fatalf("list response: %d %s", listed.Status, listed.Body)
	}

	updated, failure := httpCall(t, app, http.MethodPatch, "/notes/"+id, "", map[string]any{
		"severity": "critical", "title": "Disk swapped",
	})
	if failure != nil {
		t.Fatalf("update failed: %+v", failure)
	}

	if decodeBody(t, updated)["severity"] != "critical" {
		t.Fatalf("update was not applied: %s", updated.Body)
	}

	summary, failure := httpCall(t, app, http.MethodGet, "/summary", "scopeKind=instance&scopeId=inst-1", nil)
	if failure != nil {
		t.Fatalf("summary failed: %+v", failure)
	}

	if decodeBody(t, summary)["total"].(float64) != 1 {
		t.Fatalf("summary: %s", summary.Body)
	}

	deleted, failure := httpCall(t, app, http.MethodDelete, "/notes/"+id, "", nil)
	if failure != nil {
		t.Fatalf("delete failed: %+v", failure)
	}

	if deleted.Status != http.StatusNoContent {
		t.Fatalf("delete status = %d", deleted.Status)
	}

	empty, failure := httpCall(t, app, http.MethodGet, "/notes", "", nil)
	if failure != nil {
		t.Fatalf("list after delete failed: %+v", failure)
	}

	if decodeBody(t, empty)["count"].(float64) != 0 {
		t.Fatalf("notes remain: %s", empty.Body)
	}

	logged := false
	for _, line := range host.Logs {
		if strings.Contains(line.Message, "note created") || strings.Contains(line.Message, "note updated") {
			logged = true
		}
	}

	if !logged {
		t.Fatalf("expected change logs, got %+v", host.Logs)
	}
}

func TestValidationAndMissingNote(t *testing.T) {
	app, _ := newTestApp()

	cases := []struct {
		name string
		body map[string]any
		code string
	}{
		{
			"bad scope",
			map[string]any{"scopeKind": "planet", "scopeId": "x", "title": "t", "body": "b"},
			plugin.CodeInvalidRequest,
		},
		{
			"missing title",
			map[string]any{"scopeKind": "workspace", "scopeId": "ws-1", "body": "b"},
			plugin.CodeInvalidRequest,
		},
		{
			"bad severity",
			map[string]any{
				"scopeKind": "workspace", "scopeId": "ws-1", "title": "t", "body": "b", "severity": "loud",
			},
			plugin.CodeInvalidRequest,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, failure := httpCall(t, app, http.MethodPost, "/notes", "", testCase.body)
			if failure == nil || failure.Code != testCase.code {
				t.Fatalf("failure = %+v", failure)
			}
		})
	}

	_, failure := httpCall(t, app, http.MethodDelete, "/notes/unknown", "", nil)
	if failure == nil || failure.Code != plugin.CodeNotFound {
		t.Fatalf("missing note failure = %+v", failure)
	}
}

func TestInstancesUsesRuntimeAPI(t *testing.T) {
	app, host := newTestApp()
	calls := 0
	host.APIHandler = func(_ context.Context, request plugin.APIRequest) (plugin.APIResponse, error) {
		calls++
		if request.Method != http.MethodGet || request.Path != "/api/v1/workspaces/ws-1/instances?limit=50" {
			t.Fatalf("unexpected API request: %+v", request)
		}

		return plugin.APIResponse{
			Status: http.StatusOK,
			Body:   []byte(`{"items":[{"id":"inst-1","name":"Survival"}]}`),
		}, nil
	}

	response, failure := httpCall(t, app, http.MethodGet, "/instances", "", nil)
	if failure != nil {
		t.Fatalf("unexpected error: %+v", failure)
	}

	body := decodeBody(t, response)
	if calls != 1 || body["count"].(float64) != 1 {
		t.Fatalf("calls = %d, body = %v", calls, body)
	}
}

func TestInstancesReportsPermissionFailure(t *testing.T) {
	app, host := newTestApp()
	host.APIHandler = func(context.Context, plugin.APIRequest) (plugin.APIResponse, error) {
		return plugin.APIResponse{Status: http.StatusForbidden, Body: []byte(`{"code":"forbidden"}`)}, nil
	}

	_, failure := httpCall(t, app, http.MethodGet, "/instances", "", nil)
	if failure == nil || failure.Code != plugin.CodePermissionDenied {
		t.Fatalf("failure = %+v", failure)
	}
}
