package server

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
)

// releaseDeployments creates a release and its deployment together, which neither domain can do alone.
type releaseDeployments struct {
	fleet *fleet.Handler
}

func (handler releaseDeployments) CreateReleaseDeployment(
	w http.ResponseWriter,
	r *http.Request,
	workspace generated.WorkspaceID,
	params generated.CreateReleaseDeploymentParams,
) {
	var body generated.ReleaseDeploymentCreate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var releaseKey *string

	// The key of the release follows from the caller's one, as it did when clients created the two separately.
	if params.IdempotencyKey != nil {
		releaseKey = new(*params.IdempotencyKey + "-release")
	}

	var created generated.Release

	create := func(ctx context.Context, tx pgx.Tx) (uuid.UUID, error) {
		requested := generated.ReleaseCreate{
			ApplicationID: body.ApplicationID, EnvironmentID: body.EnvironmentID, Revision: body.Revision,
		}

		var err error

		created, err = releases.Create(ctx, tx, workspace, requested, releaseKey)

		return created.ID, err
	}

	deployment, err := handler.fleet.DeployCreated(r.Context(), workspace, body, params.IdempotencyKey, create)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusCreated, generated.ReleaseDeployment{Release: created, Deployment: deployment})
}
