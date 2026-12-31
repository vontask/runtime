package fleet

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

// Inventories stores what agents found beside the files of a release.
type Inventories interface {
	Accept(ctx context.Context, agent uuid.UUID, workspace uuid.UUID, inventory protocol.Inventory) error
}

func (handler *Handler) serveInventory(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	var body protocol.Inventory

	if handler.inventories == nil {
		return fault.Missing("endpoint")
	}

	if err := decodeMessage(r, &body); err != nil {
		return err
	}

	if err := handler.inventories.Accept(r.Context(), caller.id, caller.workspace, body); err != nil {
		return err
	}

	w.WriteHeader(http.StatusNoContent)

	return nil
}
