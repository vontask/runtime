package remote

import (
	"context"
	"errors"

	"github.com/vontask/runtime/internal/control/delivery"
)

const (
	CodeAddress     = delivery.CodeAddress
	CodeUnreachable = "unreachable"
	CodeTimeout     = "timed_out"
	CodeTLS         = "tls_failed"
	CodeRedirected  = "redirected"
	CodeHost        = "host_key_mismatch"
	CodeAccess      = "access_denied"
	CodeRepository  = "repository_missing"
	CodePush        = "push_refused"
	CodeProtocol    = "protocol_failed"
	CodeCredential  = delivery.CodeCredential
	CodeCommit      = "commit_missing"
	CodeSize        = "repository_too_large"
)

// Failure is why a repository could not be used. It never holds text from the host, which could quote a credential.
type Failure struct {
	Code string
}

func (failure *Failure) Error() string {
	return "git repository: " + failure.Code
}

func fail(code string) error {
	return &Failure{Code: code}
}

// Code returns the code of a failure, or an empty text for an error that does not come from the repository.
func Code(err error) string {
	var failure *Failure

	if errors.As(err, &failure) {
		return failure.Code
	}

	return ""
}

// explain keeps a failure, and reduces any other error to what the connection or the time limit says about it.
func explain(ctx context.Context, err error, fallback string) error {
	if err == nil || Code(err) != "" {
		return err
	}

	if ctx.Err() != nil {
		return fail(CodeTimeout)
	}

	if code := delivery.Classify(err); code != CodeUnreachable {
		return fail(code)
	}

	return fail(fallback)
}
