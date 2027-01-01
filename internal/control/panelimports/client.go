package panelimports

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vontask/runtime/internal/control/delivery"
)

const (
	requestTimeout = 45 * time.Second

	documentLimit = 16 << 20

	maxPages = 1000

	pageSize = 100

	maxThrottleRetries = 3

	throttleCeiling = time.Minute
)

type panelError struct {
	Code string
}

func (failure *panelError) Error() string {
	return failure.Code
}

func fail(code string) error { return &panelError{Code: code} }

func code(err error) string {
	var failure *panelError

	if errors.As(err, &failure) {
		return failure.Code
	}

	var failureStatus *panelFailure

	if errors.As(err, &failureStatus) {
		return "panel_status_" + strconv.Itoa(failureStatus.Status)
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return "panel_timeout"
	}

	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}

	return "panel_unreachable"
}

type panelFailure struct {
	Status int

	Reasons []struct {
		Code string `json:"code"`

		Meta struct {
			Field string `json:"source_field"`

			Rule string `json:"rule"`
		} `json:"meta"`
	} `json:"errors"`
}

func (failure *panelFailure) Error() string {
	text := "panel_status_" + strconv.Itoa(failure.Status)

	for _, reason := range failure.Reasons {
		if reason.Meta.Field != "" {
			return text + ":" + reason.Meta.Field
		}

		if reason.Code != "" {
			return text + ":" + reason.Code
		}
	}

	return text
}

type panelClient struct {
	http *http.Client

	address string

	keys map[side]string

	blocked func() time.Time
	block   func(time.Time)
	await   func(context.Context, time.Duration) error
}

type side string

const (
	applicationSide side = "application"

	clientSide side = "client"
)

type throttle struct {
	blocked func() time.Time
	block   func(time.Time)
	await   func(context.Context, time.Duration) error
}

func newPanelClient(
	client *http.Client,
	address string,
	credentials Credentials,
	guard throttle,
) *panelClient {
	keys := map[side]string{applicationSide: credentials.ApplicationKey}

	if credentials.ClientKey != "" {
		keys[clientSide] = credentials.ClientKey
	}

	if guard.await == nil {
		guard.await = sleep
	}

	return &panelClient{
		http:    client,
		address: strings.TrimSuffix(address, "/"),
		keys:    keys,
		blocked: guard.blocked,
		block:   guard.block,
		await:   guard.await,
	}
}

func (client *panelClient) call(
	ctx context.Context,
	which side,
	method string,
	path string,
	params url.Values,
	output any,
) error {
	address := client.address + "/api/" + string(which) + path

	if len(params) > 0 {
		address += "?" + params.Encode()
	}

	for attempt := 1; ; attempt++ {
		if client.blocked != nil {
			if until := client.blocked(); time.Now().Before(until) {
				if err := client.await(ctx, time.Until(until)); err != nil {
					return fail("panel_rate_limited")
				}
			}
		}

		request, err := http.NewRequestWithContext(ctx, method, address, nil)

		if err != nil {
			return fail("panel_address_invalid")
		}

		request.Header.Set("Authorization", "Bearer "+client.keys[which])
		request.Header.Set("Accept", "application/json")

		response, err := client.http.Do(request)

		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}

			if errors.Is(err, delivery.ErrAddress) {
				return fail("panel_address_forbidden")
			}

			return fail("panel_unreachable")
		}

		answer, readErr := io.ReadAll(io.LimitReader(response.Body, documentLimit+1))
		_ = response.Body.Close()

		if response.StatusCode >= 200 && response.StatusCode < 300 {
			if readErr != nil {
				return fail("panel_unreachable")
			}

			if len(answer) > documentLimit {
				return fail("panel_document_too_large")
			}

			if output == nil || response.StatusCode == http.StatusNoContent {
				return nil
			}

			if err := json.Unmarshal(answer, output); err != nil {
				return fail("panel_response_invalid")
			}

			return nil
		}

		if response.StatusCode == http.StatusTooManyRequests {
			delay := retryAfter(response.Header.Get("Retry-After"))

			if client.block != nil {
				client.block(time.Now().Add(delay))
			}

			if delay > throttleCeiling || attempt >= maxThrottleRetries {
				return fail("panel_rate_limited")
			}

			if err := client.await(ctx, delay); err != nil {
				return fail("panel_rate_limited")
			}

			continue
		}

		if response.StatusCode >= 300 && response.StatusCode < 400 {
			return fail("panel_redirected")
		}

		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			return fail("panel_unauthorized")
		}

		if response.StatusCode == http.StatusNotFound {
			return fail("panel_not_found")
		}

		var failure panelFailure

		_ = json.Unmarshal(answer, &failure)

		return &panelFailure{Status: response.StatusCode, Reasons: failure.Reasons}
	}
}

func retryAfter(header string) time.Duration {
	header = strings.TrimSpace(header)

	if seconds, err := strconv.Atoi(header); err == nil {
		if seconds < 1 {
			seconds = 1
		}

		return time.Duration(seconds) * time.Second
	}

	if moment, err := http.ParseTime(header); err == nil {
		return max(time.Until(moment), time.Second)
	}

	return 5 * time.Second
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(max(delay, time.Millisecond))

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type pageResponse struct {
	Data []json.RawMessage `json:"data"`

	Meta struct {
		Pagination struct {
			CurrentPage int `json:"current_page"`

			TotalPages int `json:"total_pages"`

			Total int `json:"total"`
		} `json:"pagination"`
	} `json:"meta"`
}

func (client *panelClient) list(
	ctx context.Context,
	which side,
	path string,
	include string,
) ([]map[string]any, error) {
	var items []map[string]any

	for page := 1; page <= maxPages; page++ {
		params := url.Values{
			"per_page": {strconv.Itoa(pageSize)},
			"page":     {strconv.Itoa(page)},
		}

		if include != "" {
			params.Set("include", include)
		}

		var answer pageResponse

		if err := client.call(ctx, which, http.MethodGet, path, params, &answer); err != nil {
			return nil, err
		}

		if len(answer.Data) == 0 {
			break
		}

		for _, raw := range answer.Data {
			attributes, err := attributes(raw)

			if err != nil {
				return nil, fail("panel_response_invalid")
			}

			items = append(items, attributes)
		}

		total := answer.Meta.Pagination.TotalPages

		if total > maxPages {
			return nil, fail("panel_pages_exceeded")
		}

		if total > 0 {
			if page >= total {
				break
			}

			continue
		}

		if len(answer.Data) < pageSize {
			break
		}
	}

	return items, nil
}

func attributes(raw json.RawMessage) (map[string]any, error) {
	var wrapped struct {
		Attributes map[string]any `json:"attributes"`
	}

	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}

	if wrapped.Attributes != nil {
		return wrapped.Attributes, nil
	}

	var direct map[string]any

	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil, err
	}

	return direct, nil
}

func (client *panelClient) detail(ctx context.Context, which side, path string, include string, output any) error {
	params := url.Values{}

	if include != "" {
		params.Set("include", include)
	}

	var raw json.RawMessage

	if err := client.call(ctx, which, http.MethodGet, path, params, &raw); err != nil {
		return err
	}

	wrapped, err := attributes(raw)

	if err != nil {
		return fail("panel_response_invalid")
	}

	content, err := json.Marshal(wrapped)

	if err != nil {
		return fail("panel_response_invalid")
	}

	if err := json.Unmarshal(content, output); err != nil {
		return fail("panel_response_invalid")
	}

	return nil
}

func matchesProduct(node map[string]any, product Product) bool {
	_, location := node["location_id"]
	_, connect := node["daemon_connect"]
	_, tags := node["tags"]

	if product == ProductPelican {
		return connect || tags
	}

	return !connect && !tags || location
}

func mapObject(value any) map[string]any {
	if found, ok := value.(map[string]any); ok {
		return found
	}

	if text, ok := value.(string); ok && text != "" {
		var found map[string]any

		if json.Unmarshal([]byte(text), &found) == nil {
			return found
		}
	}

	return nil
}

func mapStrings(value any) map[string]string {
	found := map[string]string{}

	for name, item := range mapObject(value) {
		found[name] = scalarText(item)
	}

	return found
}

func scalarText(value any) string {
	switch current := value.(type) {
	case string:
		return current
	case bool:
		if current {
			return "true"
		}

		return "false"
	case float64:
		return strconv.FormatFloat(current, 'f', -1, 64)
	case json.Number:
		return current.String()
	default:
		return ""
	}
}

func number(value any) int {
	switch current := value.(type) {
	case float64:
		return int(current)
	case json.Number:
		found, _ := current.Int64()
		return int(found)
	case string:
		found, _ := strconv.Atoi(current)
		return found
	default:
		return 0
	}
}

func number64(value any) int64 {
	switch current := value.(type) {
	case float64:
		return int64(current)
	case json.Number:
		found, _ := current.Int64()
		return found
	case string:
		found, _ := strconv.ParseInt(current, 10, 64)
		return found
	default:
		return 0
	}
}

func listOf(value any) []map[string]any {
	var items []map[string]any

	switch current := value.(type) {
	case []any:
		for _, item := range current {
			found, ok := item.(map[string]any)

			if !ok {
				continue
			}

			if attrs, ok := found["attributes"].(map[string]any); ok {
				items = append(items, attrs)
			} else {
				items = append(items, found)
			}
		}
	case map[string]any:
		if data, ok := current["data"].([]any); ok {
			for _, item := range data {
				found, ok := item.(map[string]any)

				if !ok {
					continue
				}

				if attrs, ok := found["attributes"].(map[string]any); ok {
					items = append(items, attrs)
				} else {
					items = append(items, found)
				}
			}
		}
	}

	return items
}
