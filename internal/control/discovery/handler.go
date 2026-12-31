// Package discovery keeps what agents found beside the files of a release, and imports it into drafts.
package discovery

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Handler serves the discovery endpoints.
type Handler struct{}

func refuse(w http.ResponseWriter, r *http.Request) {
	httpapi.Fail(w, r, fault.New(http.StatusNotImplemented, "not_implemented", "Discovery is not available yet."))
}

func (handler *Handler) ListDiscoveredFiles(
	w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID, _ generated.ListDiscoveredFilesParams,
) {
	refuse(w, r)
}

func (handler *Handler) GetDiscoveredContent(
	w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID, _ uuid.UUID,
) {
	refuse(w, r)
}

func (handler *Handler) ListInventories(
	w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID, _ generated.ListInventoriesParams,
) {
	refuse(w, r)
}

func (handler *Handler) RequestSearch(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	refuse(w, r)
}

func (handler *Handler) ImportFiles(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	refuse(w, r)
}

func (handler *Handler) DismissFiles(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	refuse(w, r)
}
