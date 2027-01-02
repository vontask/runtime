package access

import (
	"context"

	"github.com/google/uuid"
)

const (
	KindUser = "user"

	KindToken = "token"

	KindAgent = "agent"

	// KindIntegration is an external system connected to Runtime.
	KindIntegration = "integration"

	KindSystem = "system"

	// KindPlugin is an installed plugin acting through one activation in a workspace.
	KindPlugin = "plugin"

	// KindUnknown is whoever made a change found outside Runtime, or a caller who proved no identity.
	KindUnknown = "unknown"
)

// Principal is whoever caused a request or background action. Agents and the system hold no grants.
type Principal struct {
	Kind string

	ID uuid.UUID

	Name string

	// Administrator allows a user to create workspaces. It grants nothing inside an existing workspace.
	Administrator bool

	// Session identifies the browser session, if one was used.
	Session uuid.UUID

	// Workspace is the only workspace a token can hold grants in. It is zero for a user.
	Workspace uuid.UUID

	// Owner is the user a token or plugin acts for. It is zero for every other kind.
	Owner uuid.UUID

	OwnerName string

	// Activation is the activation of a plugin principal. It equals ID for KindPlugin.
	Activation uuid.UUID

	// Caller is the exact principal that triggered a plugin call, or nil for background work.
	Caller *Principal

	// Version is the package version running under a plugin activation.
	Version string
}

// System is the principal of work the server starts itself.
var System = Principal{Kind: KindSystem, Name: "Runtime"}

// Loop is the principal of deployments that apply published configuration. It holds no grants and fails every
// permission check. Its only authority is the policy that the fleet reads again in each transaction it acts in.
var Loop = Principal{Kind: KindSystem, Name: "Runtime Loop"}

// Unknown is the principal of an action nobody can be identified for. Never guess an author instead.
var Unknown = Principal{Kind: KindUnknown, Name: "Unknown"}

type principalKey struct{}

// Attach returns a context carrying the authenticated principal.
func Attach(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

// Current returns the attached principal, or System when there is none. System fails every permission check.
func Current(ctx context.Context) Principal {
	principal, ok := ctx.Value(principalKey{}).(Principal)

	if !ok {
		return System
	}

	return principal
}

// Person returns the user responsible for the action, so a user and all of their tokens compare equal. It returns the
// zero ID when no person is behind the principal.
func (principal Principal) Person() uuid.UUID {
	if principal.Kind == KindUser {
		return principal.ID
	}

	return principal.Owner
}

// Identifier returns the ID for storage, or nil for the system.
func (principal Principal) Identifier() *uuid.UUID {
	if principal.ID == uuid.Nil {
		return nil
	}

	return &principal.ID
}
