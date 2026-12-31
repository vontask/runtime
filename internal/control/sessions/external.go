package sessions

import (
	"context"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
)

type verifierKey struct{}

type transportKey struct{}

// Verifier repeats the authentication of a caller for a session that does not arrive over an HTTP request, such as
// SFTP. It is called at the same checkpoints as the HTTP credential check.
type Verifier func(context.Context) error

// WithVerifier attaches a credential check to a request context made by another interface.
func WithVerifier(ctx context.Context, verify Verifier) context.Context {
	return context.WithValue(ctx, verifierKey{}, verify)
}

// WithTransport names the interface that made a request, so audit records can tell SFTP from the API.
func WithTransport(ctx context.Context, transport string) context.Context {
	return context.WithValue(ctx, transportKey{}, transport)
}

func transportOf(ctx context.Context) string {
	name, _ := ctx.Value(transportKey{}).(string)

	return name
}

// CheckAccess authorises and resolves an instance without opening a session. Other interfaces use it before they
// accept a request that they will later perform through this package.
func (handler *Handler) CheckAccess(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	volume string,
	permissions ...access.Permission,
) error {
	admitted, err := handler.admit(ctx, workspace, instance, permissions...)

	if err != nil {
		return err
	}

	return CheckVolume(ctx, handler.pool, instance, admitted.agent, volume)
}
