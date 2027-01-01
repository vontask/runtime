package fleet

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
)

// Sessions keeps the channel of an authenticated agent until it closes.
type Sessions interface {
	Hold(w http.ResponseWriter, r *http.Request, agent uuid.UUID) error
}

// Transfers serves the ends of transfers that agents hold.
type Transfers interface {
	ServeAgent(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error

	BeginTree(ctx context.Context, request TreeTransferRequest) (uuid.UUID, error)

	TreeOutcome(ctx context.Context, workspace uuid.UUID, id uuid.UUID) (string, string, error)

	CancelTree(ctx context.Context, workspace uuid.UUID, id uuid.UUID, code string) error
}

// TreeTransferRequest asks for a transfer that carries an instance's files and volumes between two agents.
type TreeTransferRequest struct {
	Workspace uuid.UUID

	Purpose string

	Class int

	SourceAgent uuid.UUID

	TargetAgent uuid.UUID

	SourceInstance uuid.UUID

	TargetInstance uuid.UUID

	SourcePlacement int64

	TargetPlacement int64

	TreeID string

	TreePass string

	TreeCommit bool

	Scope uuid.UUID

	Environment uuid.UUID

	Author access.Principal
}

// Observations stores the live changes, or the credentials, that an authenticated agent sends.
type Observations func(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error

func (handler *Handler) serveObservations(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.observations == nil {
		return fault.Missing("endpoint")
	}

	return handler.observations(w, r, caller.id, caller.workspace)
}

func (handler *Handler) serveSecrets(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.deliveries == nil {
		return fault.Missing("endpoint")
	}

	return handler.deliveries(w, r, caller.id, caller.workspace)
}

// serveUpdates is the one exchange that an agent with an unsupported protocol still has, because it ends that state.
func (handler *Handler) serveUpdates(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.updates == nil {
		return fault.Missing("endpoint")
	}

	return handler.updates(w, r, caller.id, caller.workspace)
}

func (handler *Handler) serveTransfers(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.transfers == nil {
		return fault.Missing("endpoint")
	}

	return handler.transfers.ServeAgent(w, r, caller.id, caller.workspace)
}

func (handler *Handler) serveSessions(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.sessions == nil {
		return fault.Missing("endpoint")
	}

	return handler.sessions.Hold(w, r, caller.id)
}
