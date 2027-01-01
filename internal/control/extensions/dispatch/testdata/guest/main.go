package main

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/vontask/runtime/sdk/plugin"
)

var app = plugin.NewApp(plugin.Options{})

func init() {
	plugin.RunApp(app)

	app.HandleHTTP("GET", "/hello", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return jsonResponse(map[string]any{
			"message": "hello", "version": c.Invocation.PluginVersion, "package": c.Invocation.PluginID,
			"activation": c.Invocation.ActivationID, "workspace": c.Invocation.WorkspaceID,
			"invocation": c.Invocation.InvocationID, "settings": c.Invocation.Settings,
			"principal": c.Invocation.Principal,
		}), nil
	})

	app.HandleHTTP("POST", "/echo", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return jsonResponse(map[string]any{
			"method": request.Method, "path": request.Path, "query": request.Query,
			"body": string(request.Body), "headers": request.Headers, "settings": c.Invocation.Settings,
		}), nil
	})

	app.HandleHTTP("POST", "/secret", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		value, found, err := c.Secrets().Get("apiToken")
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		if found {
			if err := c.Log().Info("read secret " + value); err != nil {
				return plugin.HTTPResponse{}, err
			}
		}

		return jsonResponse(map[string]any{"secret": value, "found": found}), nil
	})

	app.HandleHTTP("POST", "/storage", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Op       string `json:"op"`
			Key      string `json:"key"`
			Value    string `json:"value"`
			Expected string `json:"expected"`
			Prefix   string `json:"prefix"`
			After    string `json:"after"`
			Limit    int    `json:"limit"`
		}

		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid storage input"}
		}

		switch input.Op {
		case "get":
			value, found, err := c.Storage().Get(input.Key)
			if err != nil {
				return errorReply(err)
			}

			return jsonResponse(map[string]any{"found": found, "value": string(value)}), nil
		case "put":
			if err := c.Storage().Put(input.Key, []byte(input.Value)); err != nil {
				return errorReply(err)
			}

			return jsonResponse(map[string]any{"stored": true}), nil
		case "put_if_absent":
			ok, err := c.Storage().PutIfAbsent(input.Key, []byte(input.Value))
			if err != nil {
				return errorReply(err)
			}

			return jsonResponse(map[string]any{"stored": ok}), nil
		case "cas":
			ok, err := c.Storage().CompareAndSwap(input.Key, []byte(input.Expected), []byte(input.Value))
			if err != nil {
				return errorReply(err)
			}

			return jsonResponse(map[string]any{"swapped": ok}), nil
		case "delete":
			if err := c.Storage().Delete(input.Key); err != nil {
				return errorReply(err)
			}

			return jsonResponse(map[string]any{"deleted": true}), nil
		case "list":
			keys, next, err := c.Storage().ListPage(input.Prefix, input.After, input.Limit)
			if err != nil {
				return errorReply(err)
			}

			return jsonResponse(map[string]any{"keys": keys, "next": next}), nil
		default:
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "unknown storage operation"}
		}
	})

	app.HandleHTTP("POST", "/api", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Method string `json:"method"`
			Path   string `json:"path"`
			Body   string `json:"body"`
		}

		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid api input"}
		}

		response, err := c.API().Request(plugin.APIRequest{
			Method: input.Method, Path: input.Path, Body: []byte(input.Body),
		})
		if err != nil {
			return errorReply(err)
		}

		return jsonResponse(map[string]any{"status": response.Status, "body": string(response.Body)}), nil
	})

	app.HandleHTTP("POST", "/fetch", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Method string `json:"method"`
			URL    string `json:"url"`
			Body   string `json:"body"`
		}

		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid fetch input"}
		}

		response, err := c.HTTP().Fetch(plugin.FetchRequest{
			Method: input.Method, URL: input.URL, Body: []byte(input.Body),
		})
		if err != nil {
			return errorReply(err)
		}

		return jsonResponse(map[string]any{"status": response.Status, "body": string(response.Body)}), nil
	})

	app.HandleHTTP("POST", "/logs", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Count int    `json:"count"`
			Size  int    `json:"size"`
			Level string `json:"level"`
		}

		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid log input"}
		}

		message := strings.Repeat("x", input.Size)
		for range input.Count {
			var err error
			if input.Level == "error" {
				err = c.Log().Error(message)
			} else {
				err = c.Log().Info(message)
			}

			if err != nil {
				return errorReply(err)
			}
		}

		return jsonResponse(map[string]any{"written": input.Count}), nil
	})

	app.HandleHTTP("GET", "/loop", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		total := 0
		for {
			total++
		}
	})

	app.HandleHTTP("GET", "/fail", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodePermissionDenied, Message: "plugin refused"}
	})

	app.HandleHTTP("GET", "/exit", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		os.Exit(3)

		return plugin.HTTPResponse{}, nil
	})

	app.HandleHTTP("GET", "/slow", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		if err := c.Log().Info("slow-start"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		total := 0
		for i := 0; i < 80_000_000; i++ {
			total += i
		}

		return jsonResponse(map[string]any{"done": total, "version": c.Invocation.PluginVersion}), nil
	})

	app.HandleHTTP("POST", "/big", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Size int `json:"size"`
		}

		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid big input"}
		}

		return plugin.HTTPResponse{Status: 200, Body: []byte(strings.Repeat("b", input.Size))}, nil
	})

	app.OnEvent("deployment.updated", func(c *plugin.Context, event plugin.Event) error {
		return c.Log().Info("event:" + event.Type + ":" + string(event.Data))
	})

	app.OnEvent("instance.updated", func(c *plugin.Context, event plugin.Event) error {
		return c.Log().Info("event:" + event.Type + ":" + string(event.Data))
	})

	app.OnSchedule("refresh", func(c *plugin.Context, schedule plugin.Schedule) error {
		return c.Log().Info("schedule:" + schedule.Name + ":" + schedule.ID)
	})

	app.OnActivate(func(c *plugin.Context, lifecycle plugin.Lifecycle) error {
		status := func(path string) int {
			response, err := c.API().Request(plugin.APIRequest{
				Method: "GET", Path: "/api/v1/workspaces/" + c.Invocation.WorkspaceID + path,
			})
			if err != nil {
				return 0
			}

			return response.Status
		}

		message := "lifecycle:" + lifecycle.Event + ":" +
			strconv.Itoa(status("/drafts")) + ":" + strconv.Itoa(status("/roles"))
		if err := c.Log().Info(message); err != nil {
			return err
		}

		return nil
	})

	app.OnDeactivate(func(c *plugin.Context, lifecycle plugin.Lifecycle) error {
		return c.Log().Info("lifecycle:" + lifecycle.Event)
	})
}

func errorReply(err error) (plugin.HTTPResponse, error) {
	var coded *plugin.Error
	if errors.As(err, &coded) {
		return jsonResponse(map[string]any{"errorCode": coded.Code, "errorMessage": coded.Message}), nil
	}

	return jsonResponse(map[string]any{"errorCode": plugin.CodeInternal, "errorMessage": err.Error()}), nil
}

func jsonResponse(value any) plugin.HTTPResponse {
	body, err := json.Marshal(value)
	if err != nil {
		body = []byte(`{"error":"encode"}`)
	}

	return plugin.HTTPResponse{
		Status: 200, Headers: map[string][]string{"Content-Type": {"application/json"}}, Body: body,
	}
}

func main() {}
