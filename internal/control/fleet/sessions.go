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

func (handler *Handler) serveSessions(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.sessions == nil {
		return fault.Missing("endpoint")
	}

	return handler.sessions.Hold(w, r, caller.id)
}
