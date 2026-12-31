// Package fault defines errors that are safe to return to an API caller.
package fault

import (
	"net/http"
	"time"

	"github.com/google/uuid"
)

// Error carries a stable code and a message for the caller. Any other error type is reported as an internal failure.
type Error struct {
	Status int

	Code string

	Message string

	Details map[string]any

	// Cause is logged and never sent to the caller.
	Cause error

	// Reason replaces Code in the audit log when the caller must not learn the precise one.
	Reason string

	// Subject is the resource to audit when the request does not name it.
	Subject uuid.UUID

	// Wait tells the caller when to try again. Zero says nothing.
	Wait time.Duration
}

// Unwrap returns the hidden cause.
func (fault *Error) Unwrap() error {
	return fault.Cause
}

func (fault *Error) Error() string {
	return fault.Code + ": " + fault.Message
}

// New builds an error with an explicit HTTP status.
func New(status int, code string, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// Unavailable reports a dependency that failed. The caller may retry.
func Unavailable(code string, message string, cause error) *Error {
	return &Error{Status: http.StatusServiceUnavailable, Code: code, Message: message, Cause: cause}
}

// Missing reports a resource that does not exist or that the caller may not know about.
func Missing(resource string) *Error {
	return New(http.StatusNotFound, "not_found", "The "+resource+" does not exist or you cannot see it.")
}

// Forbidden reports a visible resource the caller may not act on.
func Forbidden(message string) *Error {
	return New(http.StatusForbidden, "forbidden", message)
}

// Conflict reports a request that the current state does not allow.
func Conflict(code string, message string) *Error {
	return New(http.StatusConflict, code, message)
}

// Invalid reports a malformed request.
func Invalid(message string) *Error {
	return New(http.StatusBadRequest, "invalid_request", message)
}

// Unprocessable reports a well-formed request whose content cannot be accepted.
func Unprocessable(code string, message string) *Error {
	return New(http.StatusUnprocessableEntity, code, message)
}

// Detailed returns a copy carrying machine-readable details. Never include a secret value.
func (fault *Error) Detailed(details map[string]any) *Error {
	detailed := *fault
	detailed.Details = details

	return &detailed
}
