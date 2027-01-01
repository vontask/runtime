package plugin_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vontask/runtime/sdk/plugin"
)

func request(t *testing.T, requestType plugin.RequestType, payload any) plugin.Request {
	t.Helper()

	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}

	return plugin.Request{
		Type: requestType,
		Context: plugin.Invocation{
			PluginID:      "acme/test",
			PluginVersion: "1.2.0",
			ActivationID:  "act-1",
			WorkspaceID:   "ws-1",
			InvocationID:  "inv-1",
		},
		Payload: data,
	}
}

func decodeHTTP(t *testing.T, response plugin.Response) plugin.HTTPResponse {
	t.Helper()

	if response.Error != nil {
		t.Fatalf("unexpected error response: %+v", response.Error)
	}

	var result plugin.HTTPResponse
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatalf("decode HTTP response %s: %v", response.Result, err)
	}

	return result
}

func TestHTTPRouter(t *testing.T) {
	app := plugin.NewApp(plugin.Options{Host: plugin.NewFakeHost()})
	app.HandleHTTP("GET", "/status/{name}", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return plugin.HTTPResponse{
			Status:  201,
			Headers: map[string][]string{"X-Name": {request.Params["name"]}},
			Body:    []byte(request.Path + "?" + request.Query + ":" + string(request.Body)),
		}, nil
	})
	app.HandleHTTP("*", "/any", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return plugin.HTTPResponse{Body: []byte(request.Method)}, nil
	})

	response := app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{
		Method: "GET",
		Path:   "/status/alpha",
		Query:  "a=1",
		Body:   []byte("body"),
	}))

	result := decodeHTTP(t, response)
	if result.Status != 201 || result.Headers["X-Name"][0] != "alpha" || string(result.Body) != "/status/alpha?a=1:body" {
		t.Fatalf("unexpected status response: %+v", result)
	}

	wildcard := decodeHTTP(t, app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "PATCH", Path: "/any"})))
	if wildcard.Status != 200 || string(wildcard.Body) != "PATCH" {
		t.Fatalf("unexpected wildcard response: %+v", wildcard)
	}

	notFound := decodeHTTP(t, app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "GET", Path: "/missing"})))
	if notFound.Status != 404 {
		t.Fatalf("missing route status = %d", notFound.Status)
	}

	notAllowed := decodeHTTP(t, app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "POST", Path: "/status/alpha"})))
	if notAllowed.Status != 405 || notAllowed.Headers["Allow"][0] != "GET" {
		t.Fatalf("method not allowed response: %+v", notAllowed)
	}
}

func TestClientsWithFakeHost(t *testing.T) {
	fake := plugin.NewFakeHost()
	fake.Secrets["apiKey"] = "s3cr3t"
	fake.Values["existing/key"] = []byte("value")

	fake.APIHandler = func(ctx context.Context, request plugin.APIRequest) (plugin.APIResponse, error) {
		return plugin.APIResponse{
			Status:  200,
			Headers: map[string][]string{"X-API": {request.Method}},
			Body:    []byte(request.Path + ":" + string(request.Body)),
		}, nil
	}

	fake.FetchHandler = func(ctx context.Context, request plugin.FetchRequest) (plugin.FetchResponse, error) {
		return plugin.FetchResponse{Status: 202, Body: []byte(request.URL + ":" + string(request.Body))}, nil
	}

	app := plugin.NewApp(plugin.Options{Host: fake})
	app.HandleHTTP("POST", "/clients", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		if c.Invocation.ActivationID != "act-1" {
			return plugin.HTTPResponse{}, errors.New("missing invocation metadata")
		}

		if err := c.Log().Debug("debug line"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		if err := c.Log().Info("info line"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		if err := c.Storage().Put("new/key", []byte("data")); err != nil {
			return plugin.HTTPResponse{}, err
		}

		value, found, err := c.Storage().Get("existing/key")
		if err != nil || !found || string(value) != "value" {
			return plugin.HTTPResponse{}, errors.New("storage get failed")
		}

		missingValue, missingFound, err := c.Storage().Get("absent")
		if err != nil || missingFound || len(missingValue) != 0 {
			return plugin.HTTPResponse{}, errors.New("missing storage get failed")
		}

		keys, err := c.Storage().List("", 10)
		if err != nil || len(keys) != 2 {
			return plugin.HTTPResponse{}, errors.New("storage list failed")
		}

		if err := c.Storage().Delete("new/key"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		secret, found, err := c.Secrets().Get("apiKey")
		if err != nil || !found || secret != "s3cr3t" {
			return plugin.HTTPResponse{}, errors.New("secret failed")
		}

		if _, found, err := c.Secrets().Get("missing"); err != nil || found {
			return plugin.HTTPResponse{}, errors.New("missing secret failed")
		}

		apiResponse, err := c.API().Request(plugin.APIRequest{Method: "POST", Path: "/api/v1/test", Body: []byte("api-body")})
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		fetchResponse, err := c.HTTP().Fetch(plugin.FetchRequest{Method: "GET", URL: "https://example.com/x", Body: []byte("fetch-body")})
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		return plugin.HTTPResponse{
			Body: []byte(string(apiResponse.Body) + "|" + string(fetchResponse.Body)),
		}, nil
	})

	response := app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "POST", Path: "/clients"}))
	result := decodeHTTP(t, response)
	if string(result.Body) != "/api/v1/test:api-body|https://example.com/x:fetch-body" {
		t.Fatalf("unexpected client response body: %s", result.Body)
	}

	if len(fake.Logs) != 2 || fake.Logs[0].Level != "debug" || fake.Logs[1].Message != "info line" {
		t.Fatalf("unexpected fake logs: %+v", fake.Logs)
	}

	if _, ok := fake.Values["new/key"]; ok {
		t.Fatalf("deleted key is still stored")
	}

	if string(fake.Values["existing/key"]) != "value" {
		t.Fatalf("existing value changed")
	}
}

func TestEventsSchedulesAndLifecycle(t *testing.T) {
	fake := plugin.NewFakeHost()
	app := plugin.NewApp(plugin.Options{Host: fake})

	app.OnEvent("deployment.finished", func(c *plugin.Context, event plugin.Event) error {
		return c.Log().Info("event:" + event.Type + ":" + string(event.Data))
	})
	app.OnSchedule("refresh", func(c *plugin.Context, schedule plugin.Schedule) error {
		return c.Log().Info("schedule:" + schedule.Name + ":" + schedule.ID)
	})
	app.OnActivate(func(c *plugin.Context, lifecycle plugin.Lifecycle) error {
		return c.Log().Info("lifecycle:" + lifecycle.Event)
	})

	eventResponse := app.HandleRequest(context.Background(), request(t, plugin.TypeEvent, plugin.Event{
		Type: "deployment.finished",
		Data: json.RawMessage(`{"id":1}`),
	}))
	if eventResponse.Error != nil || string(eventResponse.Result) != "null" {
		t.Fatalf("event response: %+v", eventResponse)
	}

	scheduleResponse := app.HandleRequest(context.Background(), request(t, plugin.TypeSchedule, plugin.Schedule{ID: "s1", Name: "refresh"}))
	if scheduleResponse.Error != nil {
		t.Fatalf("schedule response: %+v", scheduleResponse)
	}

	lifecycleResponse := app.HandleRequest(context.Background(), request(t, plugin.TypeLifecycle, plugin.Lifecycle{Event: plugin.LifecycleActivate}))
	if lifecycleResponse.Error != nil {
		t.Fatalf("lifecycle response: %+v", lifecycleResponse)
	}

	unknownLifecycle := app.HandleRequest(context.Background(), request(t, plugin.TypeLifecycle, plugin.Lifecycle{Event: plugin.LifecycleDeactivate}))
	if unknownLifecycle.Error != nil || string(unknownLifecycle.Result) != "null" {
		t.Fatalf("unknown lifecycle should be a no-op: %+v", unknownLifecycle)
	}

	missingEvent := app.HandleRequest(context.Background(), request(t, plugin.TypeEvent, plugin.Event{Type: "missing"}))
	if missingEvent.Error == nil || missingEvent.Error.Code != plugin.CodeNotFound {
		t.Fatalf("missing event response: %+v", missingEvent)
	}

	missingSchedule := app.HandleRequest(context.Background(), request(t, plugin.TypeSchedule, plugin.Schedule{ID: "s2"}))
	if missingSchedule.Error == nil || missingSchedule.Error.Code != plugin.CodeNotFound {
		t.Fatalf("missing schedule response: %+v", missingSchedule)
	}

	var messages []string
	for _, entry := range fake.Logs {
		messages = append(messages, entry.Message)
	}

	joined := strings.Join(messages, "\n")
	if !strings.Contains(joined, `event:deployment.finished:{"id":1}`) ||
		!strings.Contains(joined, "schedule:refresh:s1") ||
		!strings.Contains(joined, "lifecycle:activate") {
		t.Fatalf("missing event, schedule or lifecycle log: %s", joined)
	}
}

func TestErrorsAndPanics(t *testing.T) {
	app := plugin.NewApp(plugin.Options{Host: plugin.NewFakeHost()})

	app.HandleHTTP("GET", "/coded", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodePermissionDenied, Message: "not allowed"}
	})
	app.HandleHTTP("GET", "/panic", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		panic("boom")
	})
	app.HandleHTTP("GET", "/plain", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return plugin.HTTPResponse{}, errors.New("plain failure")
	})

	coded := app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "GET", Path: "/coded"}))
	if coded.Error == nil || coded.Error.Code != plugin.CodePermissionDenied || coded.Error.Message != "not allowed" {
		t.Fatalf("coded error response: %+v", coded)
	}

	panicked := app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "GET", Path: "/panic"}))
	if panicked.Error == nil || panicked.Error.Code != plugin.CodeInternal || !strings.Contains(panicked.Error.Message, "panicked") {
		t.Fatalf("panic response: %+v", panicked)
	}

	plain := app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "GET", Path: "/plain"}))
	if plain.Error == nil || plain.Error.Code != plugin.CodeInternal || plain.Error.Message != "plain failure" {
		t.Fatalf("plain error response: %+v", plain)
	}

	unknown := app.HandleRequest(context.Background(), plugin.Request{Type: "nonsense", Payload: json.RawMessage(`{}`)})
	if unknown.Error == nil || unknown.Error.Code != plugin.CodeInvalidRequest {
		t.Fatalf("unknown type response: %+v", unknown)
	}
}

func TestNativeWithoutHost(t *testing.T) {
	app := plugin.NewApp(plugin.Options{})
	app.HandleHTTP("GET", "/log", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		if err := c.Log().Info("hello"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		return plugin.HTTPResponse{Body: []byte("ok")}, nil
	})

	response := app.HandleRequest(context.Background(), request(t, plugin.TypeHTTP, plugin.HTTPRequest{Method: "GET", Path: "/log"}))
	if response.Error == nil || response.Error.Code != plugin.CodeUnavailable {
		t.Fatalf("native host call response: %+v", response)
	}
}

func TestFakeHostErrors(t *testing.T) {
	fake := plugin.NewFakeHost()

	if _, err := fake.Call(context.Background(), "unknown.method", json.RawMessage(`{}`)); err == nil {
		t.Fatal("unknown method should fail")
	}

	var coded *plugin.Error
	if _, err := fake.Call(context.Background(), "api.request", json.RawMessage(`{"method":"GET","path":"/x"}`)); !errors.As(err, &coded) || coded.Code != plugin.CodeUnavailable {
		t.Fatalf("unconfigured API handler error = %v", err)
	}
}
