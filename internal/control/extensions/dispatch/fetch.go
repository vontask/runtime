package dispatch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/vontask/runtime/internal/extension/host"
	"github.com/vontask/runtime/internal/outbound"
	"github.com/vontask/runtime/sdk/plugin/abi"
)

type allowError struct {
	message string
}

func (failure *allowError) Error() string {
	return failure.message
}

func (state *callState) hostApproved(hostname string) bool {
	approved, err := state.approvalsFor(context.Background())
	if err != nil {
		return false
	}

	return approved.Hosts[strings.ToLower(hostname)]
}

func (service *Service) httpFetch(
	ctx context.Context,
	state *callState,
	input host.FetchRequest,
) (host.HTTPResponse, error) {
	approved, err := state.approvalsFor(ctx)
	if err != nil {
		return host.HTTPResponse{}, coded(abi.CodeUnavailable, "outbound approvals could not be read")
	}

	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if method == "" {
		method = http.MethodGet
	}

	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions:
	default:
		return host.HTTPResponse{}, coded(abi.CodeInvalidRequest, "http.fetch method is not allowed")
	}

	if len(input.URL) == 0 || len(input.URL) > outbound.MaxURL {
		return host.HTTPResponse{}, coded(abi.CodeInvalidRequest, "http.fetch URL is not valid")
	}

	parsed, err := url.Parse(input.URL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return host.HTTPResponse{}, coded(abi.CodePermissionDenied, "http.fetch requires an approved HTTPS host")
	}

	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" || !approved.Hosts[hostname] {
		return host.HTTPResponse{}, coded(abi.CodePermissionDenied, "the host is not approved for this activation")
	}

	allow := func(address *url.URL) error {
		if !strings.EqualFold(address.Scheme, "https") {
			return &allowError{message: "The address is not an approved HTTPS host."}
		}

		if !approved.Hosts[strings.ToLower(address.Hostname())] {
			return &allowError{message: "The address is not an approved outbound host."}
		}

		return nil
	}

	if err := allow(parsed); err != nil {
		return host.HTTPResponse{}, coded(abi.CodePermissionDenied, "the host is not approved for this activation")
	}

	fetchCtx, cancel := context.WithTimeout(ctx, service.fetchTimeout)
	defer cancel()

	response, _, err := service.outbound.Do(fetchCtx, outbound.Request{
		Method: method, URL: input.URL, Headers: input.Headers, Body: input.Body, Allow: allow,
	})
	if err != nil {
		var refusal *outbound.Error
		if errors.As(err, &refusal) {
			return host.HTTPResponse{}, &host.CodedError{Code: abi.CodePermissionDenied, Message: refusal.Message}
		}

		var denied *allowError
		if errors.As(err, &denied) {
			return host.HTTPResponse{}, coded(abi.CodePermissionDenied, "the host is not approved for this activation")
		}

		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return host.HTTPResponse{}, &host.CodedError{Code: abi.CodeUnavailable, Message: "outbound fetch timed out"}
		}

		return host.HTTPResponse{}, &host.CodedError{Code: abi.CodeUnavailable, Message: "outbound fetch failed"}
	}

	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return host.HTTPResponse{}, &host.CodedError{Code: abi.CodeUnavailable, Message: "outbound response could not be read"}
	}

	if len(body) > maxResponseBytes {
		return host.HTTPResponse{}, coded(abi.CodeLimitExceeded, "the outbound response exceeds the response limit")
	}

	headers := make(map[string][]string)
	totalHeader := 0
	for name, values := range response.Header {
		switch strings.ToLower(name) {
		case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te",
			"trailer", "transfer-encoding", "upgrade":
			continue
		}

		for _, value := range values {
			totalHeader += len(name) + len(value)
		}

		headers[name] = append([]string(nil), values...)
	}

	if totalHeader > 64<<10 || len(headers) > 128 {
		return host.HTTPResponse{}, coded(abi.CodeLimitExceeded, "the outbound response headers exceed the limit")
	}

	return host.HTTPResponse{Status: response.StatusCode, Headers: headers, Body: body}, nil
}
