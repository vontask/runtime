// Package httpapi holds the request and response conventions shared by every domain's handlers.
package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const defaultLimit = 50

// statusClientClosed is only ever logged, because nobody is left to receive it. It keeps an agent that disconnects while
// it waits for work from looking like a server failure.
const statusClientClosed = 499

type correlationKey struct{}

type interceptKey struct{}

// Intercept returns a context whose failures are passed to observe before the caller receives them.
func Intercept(ctx context.Context, observe func(*fault.Error)) context.Context {
	return context.WithValue(ctx, interceptKey{}, observe)
}

// Correlate returns a context carrying the request ID.
func Correlate(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationKey{}, id)
}

// Correlation returns the request ID, or an empty string outside a request.
func Correlation(ctx context.Context) string {
	id, _ := ctx.Value(correlationKey{}).(string)

	return id
}

// Respond writes a JSON body. A nil value writes only the status.
func Respond(w http.ResponseWriter, r *http.Request, status int, value any) {
	if value == nil {
		w.WriteHeader(status)

		return
	}

	content, err := json.Marshal(value)

	if err != nil {
		Fail(w, r, err)

		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	// The client has gone if this fails, and the status is already sent.
	_, _ = w.Write(content)
}

// Fail writes the structured error body. Errors other than fault.Error are logged and hidden from the caller.
func Fail(w http.ResponseWriter, r *http.Request, err error) {
	failure := Report(r, err)

	detail := generated.ErrorDetail{
		Code:      failure.Code,
		Message:   failure.Message,
		RequestID: Correlation(r.Context()),
	}

	if failure.Details != nil {
		detail.Details = &failure.Details
	}

	if failure.Wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(failure.Wait.Seconds()))))
	}

	w.Header().Set("Cache-Control", "no-store")

	Respond(w, r, failure.Status, generated.ErrorBody{Error: detail})
}

// Report logs and records a failure as Fail does, for a handler that answers in another way.
func Report(r *http.Request, err error) *fault.Error {
	ctx := r.Context()

	var failure *fault.Error

	known := errors.As(err, &failure)
	disconnected := errors.Is(ctx.Err(), context.Canceled)

	// A refusal stands even when nobody waits for it, unless the disconnection itself caused it.
	if disconnected && (!known || errors.Is(failure.Cause, context.Canceled)) {
		failure = fault.New(statusClientClosed, "client_closed", "The client closed the connection first.")
	} else if !known {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "Request failed.", "error", err, "requestId", Correlation(ctx))
		}

		failure = fault.New(http.StatusInternalServerError, "internal", "The server could not complete the request.")
	} else if failure.Cause != nil {
		slog.ErrorContext(
			ctx, "Request failed.", "code", failure.Code, "error", failure.Cause, "requestId", Correlation(ctx),
		)
	}

	if observe, ok := ctx.Value(interceptKey{}).(func(*fault.Error)); ok {
		observe(failure)
	}

	return failure
}

// Decode reads one JSON value and rejects unknown properties. Its errors never quote the body.
func Decode(r *http.Request, target any) error {
	content, err := io.ReadAll(r.Body)

	if err != nil {
		var limit *http.MaxBytesError

		if errors.As(err, &limit) {
			return fault.New(http.StatusRequestEntityTooLarge, "body_too_large", "The request body is too large.")
		}

		return fault.Invalid("The request body could not be read.")
	}

	decoder := json.NewDecoder(bytes.NewReader(content))

	decoder.DisallowUnknownFields()

	if err := decoder.Decode(target); err != nil {
		return fault.Invalid("The request body is not valid JSON for this endpoint or has an unknown property.")
	}

	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return fault.Invalid("The request body must contain one JSON value.")
	}

	return nil
}

// Limit applies the default page size. The contract already enforces the range.
func Limit(limit *int) int {
	if limit == nil {
		return defaultLimit
	}

	return *limit
}

// Position decodes a cursor into the sort key it was made from. It returns nil for the first page.
func Position[Key any](cursor *string) (*Key, error) {
	if cursor == nil || *cursor == "" {
		return nil, nil
	}

	content, err := base64.RawURLEncoding.DecodeString(*cursor)

	if err != nil {
		return nil, fault.Invalid("The cursor is not valid.")
	}

	position := new(Key)

	if err := json.Unmarshal(content, position); err != nil {
		return nil, fault.Invalid("The cursor is not valid.")
	}

	return position, nil
}

// Paginate expects up to limit+1 items, returns at most limit, and a cursor when more remain. Key returns the sort key
// of an item, which Position restores.
func Paginate[Item any, Key any](items []Item, limit int, key func(Item) Key) ([]Item, *string, error) {
	if items == nil {
		items = []Item{}
	}

	if len(items) <= limit {
		return items, nil, nil
	}

	items = items[:limit]

	content, err := json.Marshal(key(items[limit-1]))

	if err != nil {
		return nil, nil, err
	}

	cursor := base64.RawURLEncoding.EncodeToString(content)

	return items, &cursor, nil
}
