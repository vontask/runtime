package fleet

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
)

// Sessions keeps the channel of an authenticated agent until it closes.
type Sessions interface {
	Hold(w http.ResponseWriter, r *http.Request, agent uuid.UUID) error
}

// Transfers serves the ends of transfers that agents hold.
type Transfers interface {
	ServeAgent(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error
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
