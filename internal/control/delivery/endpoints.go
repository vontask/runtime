package delivery

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (handler *Handler) ListDestinations(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	handler.list(w, r, workspace)
}

func (handler *Handler) ListInstallationDestinations(w http.ResponseWriter, r *http.Request) {
	handler.list(w, r, uuid.Nil)
}

func (handler *Handler) CreateDestination(w http.ResponseWriter, r *http.Request, workspace generated.WorkspaceID) {
	handler.create(w, r, workspace)
}

func (handler *Handler) CreateInstallationDestination(w http.ResponseWriter, r *http.Request) {
	handler.create(w, r, uuid.Nil)
}

func (handler *Handler) GetDestination(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DestinationID,
) {
	handler.show(w, r, workspace, id)
}

func (handler *Handler) GetInstallationDestination(w http.ResponseWriter, r *http.Request, id generated.DestinationID) {
	handler.show(w, r, uuid.Nil, id)
}

func (handler *Handler) UpdateDestination(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DestinationID,
) {
	handler.change(w, r, workspace, id)
}

func (handler *Handler) UpdateInstallationDestination(
	w http.ResponseWriter,
	r *http.Request,
	id generated.DestinationID,
) {
	handler.change(w, r, uuid.Nil, id)
}

func (handler *Handler) DeleteDestination(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	id generated.DestinationID,
) {
	handler.remove(w, r, workspace, id)
}

func (handler *Handler) DeleteInstallationDestination(
	w http.ResponseWriter,
	r *http.Request,
	id generated.DestinationID,
) {
	handler.remove(w, r, uuid.Nil, id)
}
