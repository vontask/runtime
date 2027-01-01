// Package mirrors copies the published configuration of a workspace to a Git repository and rebuilds it from there.
package mirrors

import (
	"net/http"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Handler serves the mirror of a workspace and the recoveries from it.
type Handler struct{}

func NewHandler() *Handler {
	return &Handler{}
}

// decline answers for an operation of the contract that has no implementation yet.
func decline(w http.ResponseWriter, r *http.Request) {
	httpapi.Fail(w, r, fault.New(
		http.StatusNotImplemented, "not_implemented", "This server cannot mirror configuration to Git yet.",
	))
}

func (handler *Handler) DeleteMirror(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) GetMirror(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) UpdateMirror(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) CreateMirror(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) ListMirrorRecoveries(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.ListMirrorRecoveriesParams,
) {
	decline(w, r)
}

func (handler *Handler) CreateMirrorRecovery(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) GetMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.MirrorRecoveryPath,
) {
	decline(w, r)
}

func (handler *Handler) CancelMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.MirrorRecoveryPath,
) {
	decline(w, r)
}

func (handler *Handler) ExecuteMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.MirrorRecoveryPath,
) {
	decline(w, r)
}

func (handler *Handler) ListMirrorRecoveryItems(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.MirrorRecoveryPath,
	_ generated.ListMirrorRecoveryItemsParams,
) {
	decline(w, r)
}

func (handler *Handler) ResumeMirrorRecovery(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.MirrorRecoveryPath,
) {
	decline(w, r)
}

func (handler *Handler) AcceptMirrorDivergence(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) ScanMirrorHost(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) SyncMirror(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) TestMirror(w http.ResponseWriter, r *http.Request, _ generated.WorkspaceID) {
	decline(w, r)
}

func (handler *Handler) ListMirrorOmissions(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.WorkspaceID,
	_ generated.ListMirrorOmissionsParams,
) {
	decline(w, r)
}
