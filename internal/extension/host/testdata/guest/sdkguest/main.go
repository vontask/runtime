package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vontask/runtime/sdk/plugin"
)

var (
	app     = plugin.NewApp(plugin.Options{})
	counter int64
)

func init() {
	plugin.RunApp(app)

	app.HandleHTTP("GET", "/counter", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return jsonResponse(map[string]any{"count": atomic.AddInt64(&counter, 1)}), nil
	})

	app.HandleHTTP("GET", "/info/{name}", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return jsonResponse(map[string]any{
			"name":       request.Params["name"],
			"path":       request.Path,
			"query":      request.Query,
			"headers":    request.Headers,
			"body":       string(request.Body),
			"invocation": c.Invocation,
		}), nil
	})

	app.HandleHTTP("POST", "/clients", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		if err := c.Log().Info("client log"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		if err := c.Storage().Put("alpha", []byte("one")); err != nil {
			return plugin.HTTPResponse{}, err
		}

		value, found, err := c.Storage().Get("alpha")
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		keys, err := c.Storage().List("a", 10)
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		secret, secretFound, err := c.Secrets().Get("apiKey")
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		_, missingFound, err := c.Secrets().Get("missing")
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		apiResponse, err := c.API().Request(plugin.APIRequest{
			Method:  "GET",
			Path:    "/api/v1/ping",
			Headers: map[string][]string{"X-Test": {"api"}},
			Body:    []byte("api-body"),
		})
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		fetchResponse, err := c.HTTP().Fetch(plugin.FetchRequest{
			Method:  "POST",
			URL:     "https://status.example.com/check",
			Headers: map[string][]string{"X-Test": {"fetch"}},
			Body:    []byte("fetch-body"),
		})
		if err != nil {
			return plugin.HTTPResponse{}, err
		}

		if err := c.Storage().Delete("alpha"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		warn := c.Log().Warn("client warning")
		debug := c.Log().Debug("client debug")
		errorLog := c.Log().Error("client error")

		return jsonResponse(map[string]any{
			"value":        string(value),
			"found":        found,
			"keys":         keys,
			"secret":       secret,
			"secretFound":  secretFound,
			"missingFound": missingFound,
			"api":          apiResponse,
			"fetch":        fetchResponse,
			"logErrors":    []bool{warn != nil, debug != nil, errorLog != nil},
			"echo":         string(request.Body),
		}), nil
	})

	app.HandleHTTP("POST", "/log", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Count int    `json:"count"`
			Size  int    `json:"size"`
			Level string `json:"level"`
		}
		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid input"}
		}

		if input.Level == "" {
			input.Level = "info"
		}

		message := strings.Repeat("x", input.Size)
		for i := 0; i < input.Count; i++ {
			var err error
			switch input.Level {
			case "debug":
				err = c.Log().Debug(message)
			case "warn":
				err = c.Log().Warn(message)
			case "error":
				err = c.Log().Error(message)
			default:
				err = c.Log().Info(message)
			}

			if err != nil {
				return plugin.HTTPResponse{}, err
			}
		}

		return jsonResponse(map[string]any{"written": input.Count}), nil
	})

	app.HandleHTTP("POST", "/output", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Stdout int `json:"stdout"`
			Stderr int `json:"stderr"`
			Lines  int `json:"lines"`
		}
		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid input"}
		}

		if input.Lines == 0 {
			input.Lines = 1
		}

		for i := 0; i < input.Lines; i++ {
			if input.Stdout > 0 {
				fmt.Fprintln(os.Stdout, strings.Repeat("o", input.Stdout))
			}

			if input.Stderr > 0 {
				fmt.Fprintln(os.Stderr, strings.Repeat("e", input.Stderr))
			}
		}

		return jsonResponse(map[string]any{"done": true}), nil
	})

	app.HandleHTTP("POST", "/big", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var input struct {
			Size int `json:"size"`
		}
		if err := json.Unmarshal(request.Body, &input); err != nil {
			return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodeInvalidRequest, Message: "invalid input"}
		}

		return plugin.HTTPResponse{Status: 200, Body: []byte(strings.Repeat("b", input.Size))}, nil
	})

	app.HandleHTTP("POST", "/block", func(c *plugin.Context, request plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		if err := c.Log().Info("block"); err != nil {
			return plugin.HTTPResponse{}, err
		}

		return jsonResponse(map[string]any{"released": true}), nil
	})

	app.HandleHTTP("GET", "/hostpanic", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		_ = c.Log().Info("panic-host")

		return jsonResponse(map[string]any{"unexpected": true}), nil
	})

	app.HandleHTTP("GET", "/guest-error", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return plugin.HTTPResponse{}, &plugin.Error{Code: plugin.CodePermissionDenied, Message: "not permitted"}
	})

	app.HandleHTTP("GET", "/loop", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		for i := int64(0); ; i++ {
			atomic.AddInt64(&counter, i+1)
		}
	})

	app.HandleHTTP("GET", "/panic", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		panic("handler boom")
	})

	app.HandleHTTP("GET", "/exit", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		os.Exit(3)

		return plugin.HTTPResponse{}, nil
	})

	app.HandleHTTP("GET", "/allocate", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		var held [][]byte
		for {
			block := make([]byte, 1<<20)
			for index := 0; index < len(block); index += 4096 {
				block[index] = 1
			}

			held = append(held, block)
		}
	})

	app.HandleHTTP("GET", "/recursion", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		return jsonResponse(map[string]any{"depth": recurse(0)}), nil
	})

	app.HandleHTTP("GET", "/isolation", func(c *plugin.Context, _ plugin.HTTPRequest) (plugin.HTTPResponse, error) {
		fileData, fileErr := os.ReadFile("/etc/hosts")
		localData, localErr := os.ReadFile("go.mod")
		_, statErr := os.Stat("/etc/passwd")
		dirErr := os.Mkdir("/tmp/vontask-test", 0o700)

		pathValue := os.Getenv("PATH")
		secretValue := os.Getenv("RUNTIME_MASTER_KEY")
		args := os.Args

		dialer := net.Dialer{Timeout: 50 * time.Millisecond}
		connection, dialErr := dialer.Dial("tcp", "127.0.0.1:1")
		if connection != nil {
			_ = connection.Close()
		}

		command := exec.Command("sh", "-c", "echo escaped")
		execErr := command.Run()

		return jsonResponse(map[string]any{
			"fileRead":  string(fileData),
			"fileErr":   errorText(fileErr),
			"localRead": string(localData),
			"localErr":  errorText(localErr),
			"statErr":   errorText(statErr),
			"mkdirErr":  errorText(dirErr),
			"pathEnv":   pathValue,
			"secretEnv": secretValue,
			"args":      args,
			"dialErr":   errorText(dialErr),
			"execErr":   errorText(execErr),
		}), nil
	})

	app.OnEvent("deployment.finished", func(c *plugin.Context, event plugin.Event) error {
		return c.Log().Info("event:" + event.Type + ":" + string(event.Data))
	})

	app.OnSchedule("refresh", func(c *plugin.Context, schedule plugin.Schedule) error {
		return c.Log().Info("schedule:" + schedule.Name + ":" + schedule.ID)
	})

	app.OnLifecycle(plugin.LifecycleActivate, func(c *plugin.Context, lifecycle plugin.Lifecycle) error {
		return c.Log().Info("lifecycle:" + lifecycle.Event)
	})
}

func recurse(depth int) int {
	var buffer [4096]byte
	buffer[0] = byte(depth)

	return recurse(depth+1) + int(buffer[0])
}

func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

func jsonResponse(value any) plugin.HTTPResponse {
	body, err := json.Marshal(value)
	if err != nil {
		body = []byte(`{"error":"encode"}`)
	}

	return plugin.HTTPResponse{
		Status:  200,
		Headers: map[string][]string{"Content-Type": {"application/json"}},
		Body:    body,
	}
}

func main() {}
