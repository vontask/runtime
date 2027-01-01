package command_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/vontask/runtime/internal/command"
)

const (
	spaceID = "11111111-1111-1111-1111-111111111111"
	firstID = "22222222-2222-2222-2222-222222222222"
	otherID = "33333333-3333-3333-3333-333333333333"
	token   = "rt-token-SECRET-value"
)

var contract = sync.OnceValues(func() (*openapi3.T, routers.Router) {
	document, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.yaml")

	if err != nil {
		panic(err)
	}

	document.Servers = openapi3.Servers{{URL: "/api/v1"}}

	router, err := gorillamux.NewRouter(document)

	if err != nil {
		panic(err)
	}

	return document, router
})

type call struct {
	method string
	path   string
	query  string
	header http.Header
	body   string
	route  *routers.Route
}

type reply struct {
	status  int
	body    any
	raw     string
	headers map[string]string
}

// fake is a server that rejects requests and replies that disagree with the OpenAPI contract.
type fake struct {
	test   *testing.T
	server *httptest.Server
	handle func(call) reply

	mutex sync.Mutex
	calls []call
}

func newFake(test *testing.T, handle func(call) reply) *fake {
	stub := &fake{test: test, handle: handle}

	stub.server = httptest.NewServer(stub)

	test.Cleanup(stub.server.Close)

	return stub
}

func (stub *fake) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	_, router := contract()

	content, _ := io.ReadAll(request.Body)

	request.Body = io.NopCloser(bytes.NewReader(content))

	route, params, err := router.FindRoute(request)

	if err != nil {
		stub.test.Errorf("%s %s is not in the contract: %v", request.Method, request.URL.Path, err)
		writer.WriteHeader(http.StatusNotFound)

		return
	}

	input := &openapi3filter.RequestValidationInput{
		Request:    request,
		PathParams: params,
		Route:      route,
		Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
	}

	if err := openapi3filter.ValidateRequest(context.Background(), input); err != nil {
		stub.test.Errorf("%s %s breaks the contract: %v", request.Method, request.URL.Path, err)
	}

	received := call{
		method: request.Method,
		path:   strings.TrimPrefix(request.URL.Path, "/api/v1"),
		query:  request.URL.RawQuery,
		header: request.Header.Clone(),
		body:   string(content),
		route:  route,
	}

	stub.mutex.Lock()

	stub.calls = append(stub.calls, received)

	answer := stub.handle(received)

	stub.mutex.Unlock()

	if answer.status == 0 {
		answer.status = http.StatusOK
	}

	for name, value := range answer.headers {
		writer.Header().Set(name, value)
	}

	encoded := []byte(answer.raw)

	if answer.body != nil {
		encoded, _ = json.Marshal(answer.body)

		writer.Header().Set("Content-Type", "application/json")

		response := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: input,
			Status:                 answer.status,
			Header:                 writer.Header(),
		}

		response.SetBodyBytes(encoded)

		if err := openapi3filter.ValidateResponse(context.Background(), response); err != nil {
			stub.test.Errorf("fixture for %s %s breaks the contract: %v", request.Method, request.URL.Path, err)
		}
	}

	writer.WriteHeader(answer.status)

	_, _ = writer.Write(encoded)
}

func (stub *fake) recorded() []call {
	stub.mutex.Lock()

	defer stub.mutex.Unlock()

	return append([]call(nil), stub.calls...)
}

type outcome struct {
	code   int
	output string
	errors string
}

type session struct {
	environment map[string]string
	input       string
}

func (stub *fake) session(test *testing.T) *session {
	return &session{environment: map[string]string{
		"RUNTIME_SERVER":    stub.server.URL,
		"RUNTIME_TOKEN":     token,
		"RUNTIME_WORKSPACE": spaceID,
		"RUNTIME_CONFIG":    filepath.Join(test.TempDir(), "config.json"),
	}}
}

func (run *session) exec(arguments ...string) outcome {
	return run.within(context.Background(), arguments...)
}

func (run *session) within(ctx context.Context, arguments ...string) outcome {
	var output, errors bytes.Buffer

	code := command.Run(ctx, arguments, command.Streams{
		Input:       strings.NewReader(run.input),
		Output:      &output,
		Errors:      &errors,
		Environment: func(name string) string { return run.environment[name] },
		Interval:    time.Millisecond,
	})

	return outcome{code: code, output: output.String(), errors: errors.String()}
}

func refusal(status int, code, message string) reply {
	return reply{status: status, body: map[string]any{
		"error": map[string]any{"code": code, "message": message, "requestId": "req-1"},
	}}
}

// sample builds the smallest value a schema accepts.
func sample(reference *openapi3.SchemaRef) any {
	schema := reference.Value

	if len(schema.Enum) > 0 {
		return schema.Enum[0]
	}

	switch {
	case schema.Type.Is("object") || len(schema.Properties) > 0:
		object := map[string]any{}

		for _, name := range schema.Required {
			object[name] = sample(schema.Properties[name])
		}

		// A refusal makes a command fail, and this value stands for success.
		if _, answers := object["accepted"]; answers {
			object["accepted"] = true
		}

		return object
	case schema.Type.Is("array"):
		return []any{sample(schema.Items)}
	case schema.Type.Is("integer"):
		if schema.Min != nil {
			return max(1, int(*schema.Min))
		}

		return 1
	case schema.Type.Is("boolean"):
		return false
	case schema.Pattern != "" && schema.Example != nil:
		return schema.Example
	case schema.Format == "byte":
		return "c2FtcGxl"
	case schema.Pattern == "^[0-9a-f]{64}$":
		return strings.Repeat("0", 64)
	case schema.Format == "uuid":
		return firstID
	case schema.Format == "date-time":
		return "2026-12-31T00:00:00Z"
	default:
		return "sample"
	}
}

// automatic answers any operation with the smallest successful response the contract allows.
func automatic(received call) reply {
	responses := received.route.Operation.Responses

	for _, status := range []int{200, 201, 202, 204} {
		found := responses.Status(status)

		if found == nil {
			continue
		}

		media := found.Value.Content.Get("application/json")

		if media == nil {
			return reply{status: status, raw: "bytes"}
		}

		return reply{status: status, body: sample(media.Schema)}
	}

	return reply{status: http.StatusInternalServerError}
}
