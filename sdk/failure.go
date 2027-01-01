package sdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const (
	// CodeUnexpected is the code of an answer without the structured error, which usually comes from a proxy.
	CodeUnexpected = "unexpected_response"

	errorLimit = 1 << 20
)

// Error is a request that the server refused. Decide on Code, which is stable, and never on Message.
type Error struct {
	// Status is the HTTP status.
	Status int

	// Code identifies the reason. The server may add codes, so treat an unknown one by its status.
	Code string

	Message string

	// Details depends on the code, such as the field that is not valid.
	Details map[string]any

	// RequestID finds the request in the server's log.
	RequestID string

	// RetryAfter is how long the server asks to wait. It is zero when the server names no time.
	RetryAfter time.Duration
}

func (failure *Error) Error() string {
	if failure.RequestID == "" {
		return fmt.Sprintf("%s (%s)", failure.Message, failure.Code)
	}

	return fmt.Sprintf("%s (%s, request %s)", failure.Message, failure.Code, failure.RequestID)
}

// Code returns the code of the server's error in err, or an empty string when the server did not refuse the request.
func Code(err error) string {
	if failure, found := asFailure(err); found {
		return failure.Code
	}

	return ""
}

func asFailure(err error) (*Error, bool) {
	var failure *Error

	found := errors.As(err, &failure)

	return failure, found
}

func refuse(response *http.Response, content []byte) *Error {
	var envelope struct {
		Error struct {
			Code string `json:"code"`

			Message string `json:"message"`

			Details map[string]any `json:"details"`

			RequestID string `json:"requestId"`
		} `json:"error"`
	}

	failure := &Error{Status: response.StatusCode, RetryAfter: wait(response)}

	if json.Unmarshal(content, &envelope) != nil || envelope.Error.Code == "" {
		failure.Code = CodeUnexpected
		failure.Message = "The server answered " + response.Status + " without a Runtime error."

		return failure
	}

	found := envelope.Error

	failure.Code = found.Code
	failure.Message = found.Message
	failure.Details = found.Details
	failure.RequestID = found.RequestID

	return failure
}

// transient reports whether the same request could succeed a moment later. An error without an answer counts, because
// the connection failed.
func transient(err error) bool {
	failure, found := asFailure(err)

	if !found {
		return true
	}

	switch failure.Status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		// A proxy such as Cloudflare answers these when it loses or gives up on the server.
		520, 521, 522, 523, 524:
		return true
	default:
		return false
	}
}
