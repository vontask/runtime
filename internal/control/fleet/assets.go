package fleet

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/protocol"
)

// Assets reaches asset storage. Address and Deliver authorise nothing.
type Assets interface {
	// Address returns a short-lived address of the content, or an empty one when only Deliver can send it.
	Address(ctx context.Context, workspace uuid.UUID, digest string, name string) (string, error)

	Deliver(w http.ResponseWriter, r *http.Request, workspace uuid.UUID, digest string) error

	// ServeUpload answers an agent that offers a file the server asked for. It decides itself what the agent may send.
	ServeUpload(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error
}

func (handler *Handler) serveUpload(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	if handler.assets == nil {
		return fault.Missing("endpoint")
	}

	return handler.assets.ServeUpload(w, r, caller.id, caller.workspace)
}

func (handler *Handler) serveLocation(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	ctx := r.Context()
	digest := r.PathValue("digest")

	if err := handler.requireAsset(ctx, caller, digest); err != nil {
		return err
	}

	address, err := handler.assets.Address(ctx, caller.workspace, digest, "")

	if err != nil {
		return err
	}

	w.Header().Set("Cache-Control", "no-store")

	httpapi.Respond(w, r, http.StatusOK, protocol.Location{Address: address})

	return nil
}

func (handler *Handler) serveAsset(w http.ResponseWriter, r *http.Request, caller agentIdentity) error {
	digest := r.PathValue("digest")

	if err := handler.requireAsset(r.Context(), caller, digest); err != nil {
		return err
	}

	return handler.assets.Deliver(w, r, caller.workspace, digest)
}

// requireAsset applies the rule of serveBlob: only a release that the control plane assigned to the agent counts.
func (handler *Handler) requireAsset(ctx context.Context, caller agentIdentity, digest string) error {
	const statement = `
		SELECT EXISTS (
			SELECT 1 FROM release_assets f
			WHERE f.workspace_id = $1 AND f.digest = $2 AND (
				EXISTS (SELECT 1 FROM instances i
					WHERE i.agent_id = $3 AND i.desired_release_id = f.release_id AND i.removed_at IS NULL)
				OR EXISTS (SELECT 1 FROM operations o
					WHERE o.agent_id = $3 AND o.release_id = f.release_id AND o.state IN ` + openStates + `)))`

	var assigned bool

	if err := handler.pool.QueryRow(ctx, statement, caller.workspace, digest, caller.id).Scan(&assigned); err != nil {
		return fmt.Errorf("authorise asset: %w", err)
	}

	if !assigned || handler.assets == nil {
		return fault.Missing("content")
	}

	return nil
}
