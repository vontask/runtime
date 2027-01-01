package dispatch

import (
	"bytes"
	"context"
	"net/http"
	"strings"

	"github.com/vontask/runtime/internal/explorer"
	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

type apiDepthKey struct{}

func apiDepth(ctx context.Context) int {
	depth, _ := ctx.Value(apiDepthKey{}).(int)

	return depth
}

// WithAPIDepth returns a context carrying the plugin API nesting depth. It is exported for the request handler's
// tests and for the server's in-process API dispatch.
func WithAPIDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, apiDepthKey{}, depth)
}

func (service *Service) apiRequest(
	ctx context.Context,
	state *callState,
	input host.APIRequest,
) (host.HTTPResponse, error) {
	handler := service.apiHandler()
	if handler == nil {
		return host.HTTPResponse{}, coded(abi.CodeUnavailable, "the API is unavailable")
	}

	depth := apiDepth(ctx)
	if depth >= 1 {
		return host.HTTPResponse{}, coded(abi.CodePermissionDenied, "nested plugin API calls are not allowed")
	}

	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if method == "" {
		method = http.MethodGet
	}

	path := input.Path
	if !strings.HasPrefix(path, "/api/v1/") && path != "/api/v1" {
		return host.HTTPResponse{}, coded(abi.CodeInvalidRequest, "api.request path must begin with /api/v1/")
	}

	if strings.ContainsAny(path, "\r\n\\") || strings.Contains(path, "..") || strings.Contains(path, "//") {
		return host.HTTPResponse{}, coded(abi.CodeInvalidRequest, "api.request path is not valid")
	}

	catalogue, err := explorer.Load()
	if err != nil {
		return host.HTTPResponse{}, coded(abi.CodeUnavailable, "the API contract is unavailable")
	}

	apiPath := strings.TrimPrefix(path, "/api/v1")

	operation, err := catalogue.Match(method, apiPath)
	if err != nil {
		return host.HTTPResponse{}, coded(abi.CodeNotFound, "the API has no such operation")
	}

	if operation.Obstacle() != "" {
		return host.HTTPResponse{}, &host.CodedError{Code: "not_callable", Message: "This API operation is not callable here."}
	}

	request, err := http.NewRequestWithContext(
		WithAPIDepth(ctx, depth+1), method, "http://runtime.internal"+path, bytes.NewReader(input.Body),
	)
	if err != nil {
		return host.HTTPResponse{}, coded(abi.CodeInvalidRequest, "api.request could not be prepared")
	}

	request.Header.Set("Accept", "application/json")
	if len(input.Body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}

	copyAPIHeaders(request.Header, input.Headers)

	recorder := newRecorder(maxResponseBytes)
	handler.ServeHTTP(recorder, request)

	if recorder.overflow {
		return host.HTTPResponse{}, coded(abi.CodeLimitExceeded, "the API response exceeds the response limit")
	}

	status := recorder.status
	if status == 0 {
		status = http.StatusOK
	}

	headers := make(map[string][]string, len(recorder.header))
	for name, values := range recorder.header {
		headers[name] = append([]string(nil), values...)
	}

	return host.HTTPResponse{Status: status, Headers: headers, Body: recorder.body.Bytes()}, nil
}

func copyAPIHeaders(target http.Header, source map[string][]string) {
	for name, values := range source {
		switch strings.ToLower(name) {
		case "accept", "content-type", "idempotency-key", "if-match", "if-none-match":
		default:
			continue
		}

		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				continue
			}

			target.Add(name, value)
		}
	}
}

type recorder struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	limit    int
	overflow bool
}

func newRecorder(limit int) *recorder {
	return &recorder{header: make(http.Header), limit: limit}
}

func (rec *recorder) Header() http.Header {
	return rec.header
}

func (rec *recorder) WriteHeader(status int) {
	if rec.status == 0 {
		rec.status = status
	}
}

func (rec *recorder) Write(data []byte) (int, error) {
	if rec.status == 0 {
		rec.status = http.StatusOK
	}

	if rec.overflow {
		return len(data), nil
	}

	remaining := rec.limit - rec.body.Len()
	if len(data) > remaining {
		rec.overflow = true

		if remaining > 0 {
			_, _ = rec.body.Write(data[:remaining])
		}

		return len(data), nil
	}

	return rec.body.Write(data)
}
