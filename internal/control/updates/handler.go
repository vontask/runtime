// Package updates plans and follows updates of the control plane and the agents of the installation.
package updates

import (
	"net/http"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// Handler serves updates to installation administrators.
type Handler struct{}

func NewHandler() *Handler {
	return &Handler{}
}

// refuse answers every operation while only the contract exists. It still checks the permission, so nobody learns more
// from it than from the finished operation.
func refuse(w http.ResponseWriter, r *http.Request) {
	if !access.Current(r.Context()).Administrator {
		httpapi.Fail(w, r, fault.Forbidden("Only an installation administrator can manage updates."))

		return
	}

	httpapi.Fail(w, r, fault.New(http.StatusNotImplemented, "not_implemented", "This server cannot manage updates yet."))
}

func (handler *Handler) GetUpdates(w http.ResponseWriter, r *http.Request) {
	refuse(w, r)
}

func (handler *Handler) GetUpdateSettings(w http.ResponseWriter, r *http.Request) {
	refuse(w, r)
}

func (handler *Handler) SetUpdateSettings(w http.ResponseWriter, r *http.Request) {
	refuse(w, r)
}

func (handler *Handler) CheckUpdates(w http.ResponseWriter, r *http.Request) {
	refuse(w, r)
}

func (handler *Handler) ListUpdateReleases(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.ListUpdateReleasesParams,
) {
	refuse(w, r)
}

func (handler *Handler) GetUpdateRelease(w http.ResponseWriter, r *http.Request, _ generated.ReleaseVersion) {
	refuse(w, r)
}

func (handler *Handler) ListUpdateAgents(w http.ResponseWriter, r *http.Request, _ generated.ListUpdateAgentsParams) {
	refuse(w, r)
}

func (handler *Handler) PreviewUpdate(w http.ResponseWriter, r *http.Request) {
	refuse(w, r)
}

func (handler *Handler) ListUpdateRuns(w http.ResponseWriter, r *http.Request, _ generated.ListUpdateRunsParams) {
	refuse(w, r)
}

func (handler *Handler) StartUpdate(w http.ResponseWriter, r *http.Request, _ generated.StartUpdateParams) {
	refuse(w, r)
}

func (handler *Handler) GetUpdateRun(w http.ResponseWriter, r *http.Request, _ generated.UpdateRunPath) {
	refuse(w, r)
}

func (handler *Handler) ListUpdateResults(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.UpdateRunPath,
	_ generated.ListUpdateResultsParams,
) {
	refuse(w, r)
}

func (handler *Handler) ListUpdateSteps(
	w http.ResponseWriter,
	r *http.Request,
	_ generated.UpdateRunPath,
	_ generated.ListUpdateStepsParams,
) {
	refuse(w, r)
}

func (handler *Handler) PauseUpdate(w http.ResponseWriter, r *http.Request, _ generated.UpdateRunPath) {
	refuse(w, r)
}

func (handler *Handler) ResumeUpdate(w http.ResponseWriter, r *http.Request, _ generated.UpdateRunPath) {
	refuse(w, r)
}

func (handler *Handler) CancelUpdate(w http.ResponseWriter, r *http.Request, _ generated.UpdateRunPath) {
	refuse(w, r)
}
