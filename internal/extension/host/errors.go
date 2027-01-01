package host

import (
	"errors"
	"fmt"
)

// Kind classifies an Error returned by the host runtime. Callers can inspect it
// with KindOf or errors.As to decide how to report an invocation failure.
type Kind string

const (
	KindInvalidModule Kind = "invalid_module"
	KindImport        Kind = "unsupported_import"
	KindExport        Kind = "missing_export"
	KindLimit         Kind = "limit_exceeded"
	KindMemory        Kind = "memory_exhausted"
	KindDeadline      Kind = "deadline_exceeded"
	KindCancelled     Kind = "cancelled"
	KindTrap          Kind = "trap"
	KindExit          Kind = "guest_exit"
	KindMalformed     Kind = "malformed"
	KindBusy          Kind = "busy"
	KindCircuitOpen   Kind = "circuit_open"
	KindClosed        Kind = "closed"
	KindHostPanic     Kind = "host_panic"
	KindHostFailure   Kind = "host_call_failed"
	KindGuest         Kind = "guest_error"
	KindInvalid       Kind = "invalid_argument"
)

// Error describes a host runtime or invocation failure. Code is set for guest
// error responses and maps to the ABI error code.
type Error struct {
	Kind    Kind
	Op      string
	Code    string
	Message string
	Cause   error
}

// Error returns the operation, kind and message, including the cause when one
// is present.
func (e *Error) Error() string {
	prefix := string(e.Kind)
	if e.Op != "" {
		prefix = e.Op + ": " + prefix
	}

	message := prefix
	if e.Message != "" {
		message += ": " + e.Message
	}

	if e.Cause != nil {
		message += ": " + e.Cause.Error()
	}

	return message
}

// Unwrap returns the underlying cause so errors.Is and errors.As can inspect
// it.
func (e *Error) Unwrap() error {
	return e.Cause
}

// KindOf reports the Kind of the first Error in err's tree, or the empty Kind
// when err is not a host Error.
func KindOf(err error) Kind {
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Kind
	}

	return ""
}

// IsKind reports whether err is a host Error of the given kind.
func IsKind(err error, kind Kind) bool {
	return KindOf(err) == kind
}

// CodedError is a Caller failure with a stable ABI error code. Return it from a
// Caller to give the guest a specific code such as abi.CodeNotFound or
// abi.CodePermissionDenied. Any other Caller error becomes an internal failure
// without exposing its text to the guest.
type CodedError struct {
	Code    string
	Message string
}

// Error returns the message, or the code when the message is empty.
func (e *CodedError) Error() string {
	if e.Message != "" {
		return e.Message
	}

	return e.Code
}

func hostError(kind Kind, op, format string, args ...any) *Error {
	return &Error{Kind: kind, Op: op, Message: fmt.Sprintf(format, args...)}
}

func wrapHostError(kind Kind, op string, cause error) *Error {
	return &Error{Kind: kind, Op: op, Message: cause.Error(), Cause: cause}
}

func invalidError(format string, args ...any) *Error {
	return hostError(KindInvalid, "invoke", format, args...)
}
