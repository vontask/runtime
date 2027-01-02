package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/explorer"
)

const (
	pageDefault = 25
	pageCeiling = 100
	scanCeiling = 20

	responseLimit = 16 << 20
	textLimit     = 8 << 10
	itemLimit     = 200
)

var errUnread = errors.New("read the response")

// refusal is an error a caller can act on.
type refusal struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	Request string         `json:"requestId,omitempty"`
	Next    string         `json:"nextStep,omitempty"`
}

func (fault *refusal) Error() string {
	return fault.Code + ": " + fault.Message
}

func invalid(message string) error {
	return &refusal{Code: "usage", Message: message, Next: "Correct the arguments and call again."}
}

var guidance = map[string]string{
	"approval_required": "A policy requires approval. Do not retry directly. For a draft, call submit_proposal " +
		"with a reason, have reviewers approve it with decide, then call publish_proposal. For a deployment, " +
		"reviewers approve it with decide before control starts it.",
	"confirmation_required": "Call preview_conversion with the same arguments, show the person what would become " +
		"readable, and pass its confirmation only after they agree. A confirmation works once, for ten minutes.",
	"confirmation_stale": "Something changed since the preview. Call preview_conversion again and let the person " +
		"decide again.",
	"credentials_detected": "Nothing was stored. Repeat edit_draft with the IDs of the findings in extract, or all, to " +
		"store the values as secrets. For a change that is already in the draft, use the action extract with its " +
		"changeId. If a finding is no credential, or cannot be extracted, a person has to allow it in the " +
		"dashboard or with runtime draft set.",
	"credential_inseparable": "This value cannot become a secret. Ask the person to remove it from the content, or to " +
		"allow it in the dashboard.",
	"conversion_stale":     "A secret changed since the draft was edited. Convert the variable in the draft again.",
	"approval_not_counted": "Ask a reviewer who did not author this change to approve it.",
	"group_changed":        "Somebody changed the group. Call preview_group again and use the version it returns.",
	"access_widened": "Automatic access would reach the new members, and you may not give that access. Ask somebody " +
		"who manages access there.",
	"proposal_changed":   "Call inspect_proposal again, review the current content, and use its new digests.",
	"policy_unavailable": "The policy could not be read, so nothing was changed. Retry later.",
	"forbidden": "Your credential lacks the permission. Ask a workspace administrator for it. Do not try " +
		"another route.",
	"unauthenticated": "Set RUNTIME_TOKEN or select a context with a valid token, then restart the server.",
	"not_found":       "Use find to list what exists and that you can see.",
	"target_missing": "Set the number of instances and what they run with using runtime target set or in the dashboard, then deploy " +
		"again.",
}

func classify(ctx context.Context, err error) *refusal {
	var fault *refusal
	var unmet *explorer.Fault
	var address *url.Error

	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &refusal{
			Code:    "timeout",
			Message: "The call timed out, but work the server accepted continues.",
			Next:    "Check the current state with find or follow before repeating a change.",
		}
	case errors.Is(err, context.Canceled):
		return &refusal{Code: "cancelled", Message: "The call was cancelled."}
	case errors.As(err, &fault):
		return fault
	case errors.As(err, &unmet):
		return &refusal{Code: unmet.Code, Message: unmet.Message, Next: unmet.Next}
	case errors.As(err, &address):
		return &refusal{
			Code:    "unavailable",
			Message: "Could not reach the server: " + err.Error(),
			Next:    "Check the server address and try again.",
		}
	default:
		return &refusal{Code: "failed", Message: err.Error()}
	}
}

func receive(response *http.Response, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}

	defer response.Body.Close()

	content, err := io.ReadAll(io.LimitReader(response.Body, responseLimit))

	if err != nil {
		return nil, fmt.Errorf("%w: %w", errUnread, err)
	}

	if response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices {
		return content, nil
	}

	var envelope struct {
		Error refusal `json:"error"`
	}

	fault := &envelope.Error

	if json.Unmarshal(content, &envelope) != nil || fault.Code == "" {
		fault = &refusal{Code: "unexpected_response", Message: "The server answered " + response.Status + "."}
	}

	fault.Next = guidance[fault.Code]

	if fault.Next == "" && response.StatusCode == http.StatusForbidden {
		fault.Next = guidance["forbidden"]
	}

	return nil, fault
}

// decode keeps numbers exact, because the values are passed on unchanged.
func decode[Value any](content []byte) (Value, error) {
	var value Value

	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.UseNumber()

	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("decode the response: %w", err)
	}

	return value, nil
}

func fetch[Value any](response *http.Response, err error) (Value, error) {
	content, err := receive(response, err)

	if err != nil {
		var none Value

		return none, err
	}

	return decode[Value](content)
}

// record reads one resource with its long values cut short.
func record(response *http.Response, err error) (map[string]any, error) {
	found, err := fetch[map[string]any](response, err)

	if err != nil {
		return map[string]any{}, err
	}

	clip(found)

	return found, nil
}

// clip shortens long strings and lists, so that no result grows without bound. It changes maps in place.
func clip(value any) any {
	return shorten(value, textLimit, itemLimit, func() {})
}

// shorten cuts strings and lists to the given sizes, marks each cut, and calls noted for it.
func shorten(value any, text, items int, noted func()) any {
	switch typed := value.(type) {
	case string:
		if len(typed) <= text {
			return typed
		}

		end := text

		noted()

		for !utf8.RuneStart(typed[end]) {
			end--
		}

		return typed[:end] + fmt.Sprintf("… [%d bytes omitted]", len(typed)-end)
	case map[string]any:
		for key, item := range typed {
			typed[key] = shorten(item, text, items, noted)
		}
	case []any:
		omitted := len(typed) - items

		if omitted > 0 {
			noted()

			typed = append(typed[:items:items], fmt.Sprintf("[%d items omitted]", omitted))
		}

		for index, item := range typed {
			typed[index] = shorten(item, text, items, noted)
		}

		return typed
	}

	return value
}

type pager func(limit *int, cursor *string) (*http.Response, error)

type page[Item any] struct {
	Items  []Item `json:"items"`
	Cursor string `json:"nextCursor"`
}

func pageSize(requested int) int {
	if requested <= 0 {
		return pageDefault
	}

	return min(requested, pageCeiling)
}

// gather returns up to limit items that keep accepts, reading a bounded number of server pages.
func gather(next pager, limit int, cursor string, keep func(map[string]any) bool) (listing, error) {
	result := listing{Items: []map[string]any{}, Cursor: cursor, Notice: notice}

	for range scanCeiling {
		size := pageSize(limit) - len(result.Items)

		var after *string

		if result.Cursor != "" {
			after = &result.Cursor
		}

		found, err := fetch[page[map[string]any]](next(&size, after))

		if err != nil {
			return result, err
		}

		for _, item := range found.Items {
			if keep == nil || keep(item) {
				clip(item)

				result.Items = append(result.Items, item)
			}
		}

		result.Cursor = found.Cursor

		if result.Cursor == "" || len(result.Items) >= pageSize(limit) {
			break
		}
	}

	return result, nil
}

// drain reads every page, for the lists that names are resolved against.
func drain[Item any](next pager) ([]Item, error) {
	var items []Item
	var cursor *string

	for {
		size := itemLimit

		found, err := fetch[page[Item]](next(&size, cursor))

		if err != nil {
			return nil, err
		}

		items = append(items, found.Items...)

		if found.Cursor == "" || (cursor != nil && *cursor == found.Cursor) {
			return items, nil
		}

		cursor = &found.Cursor
	}
}
