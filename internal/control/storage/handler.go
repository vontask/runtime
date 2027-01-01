package storage

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	checkLimit = probeLimit + countLimit + time.Minute

	acceptLimit = 30 * time.Minute

	// ruleAge is how long a browser may remember the bucket's rule, in seconds.
	ruleAge = 3600
)

// Handler shows the profiles to installation administrators.
type Handler struct {
	depot *Depot
}

func NewHandler(depot *Depot) *Handler {
	return &Handler{depot: depot}
}

func authorise(ctx context.Context) error {
	if access.Current(ctx).Administrator {
		return nil
	}

	return fault.Forbidden("Only an installation administrator can manage storage profiles.")
}

func (handler *Handler) ListStorageProfiles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := authorise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, err := handler.depot.inspect(ctx)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.StorageProfileList{Items: items})
}

func (depot *Depot) inspect(ctx context.Context) ([]generated.StorageProfile, error) {
	recorded, err := depot.locations(ctx)

	if err != nil {
		return nil, err
	}

	names := maps.Clone(recorded)

	for name, defined := range depot.profiles {
		names[name] = defined.location
	}

	items := make([]generated.StorageProfile, 0, len(names))

	for _, name := range slices.Sorted(maps.Keys(names)) {
		item := generated.StorageProfile{Name: name, State: generated.Ready}
		defined := depot.profiles[name]
		found, used := recorded[name]

		if used {
			item.Recorded = describe(found)
		}

		switch {
		case defined == nil:
			item.State = generated.Undefined
		case !used:
			item.State = generated.Unused
		case found != defined.location:
			item.State = generated.Moved
		}

		if defined != nil {
			item.Location = describe(defined.location)

			if defined.workspaces != nil {
				item.ImportWorkspaces = &defined.workspaces
			}
		}

		if item.Uses, err = depot.outline(ctx, name, defined); err != nil {
			return nil, err
		}

		items = append(items, item)
	}

	return items, nil
}

// outline lists the purposes that a profile serves or still holds objects of.
func (depot *Depot) outline(ctx context.Context, name string, defined *profile) ([]generated.StorageUse, error) {
	uses := []generated.StorageUse{}

	for _, purpose := range purposes {
		use := generated.StorageUse{
			Purpose: generated.StoragePurpose(purpose), Assigned: depot.assigned[purpose] == name,
		}

		if holding, held := depot.holdings[purpose]; held {
			var count int64

			row := depot.pool.QueryRow(ctx, "SELECT count(*) FROM ("+holding.Live+") AS held", name)

			if err := row.Scan(&count); err != nil {
				return nil, fmt.Errorf("count recorded objects: %w", err)
			}

			use.Objects = &count
		}

		var place *place

		if defined != nil {
			place = defined.places[purpose]
		}

		if place != nil {
			use.Passed, use.DirectUploads = place.summarise()
		}

		remote := place != nil && defined.location.Kind == kindRemote

		if remote || use.Assigned || (use.Objects != nil && *use.Objects > 0) {
			uses = append(uses, use)
		}
	}

	return uses, nil
}

func (handler *Handler) CheckStorage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if err := authorise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var body generated.StorageCheckRequest

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(checkLimit))

	var name string

	if body.Profile != nil {
		name = *body.Profile
	}

	checks, err := handler.depot.Check(ctx, name)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items := make([]generated.StorageCheck, len(checks))
	tested := make([]map[string]any, len(checks))

	for index, check := range checks {
		items[index] = handler.depot.present(check)
		tested[index] = map[string]any{
			"profile": check.Profile, "purpose": check.Purpose, "passed": check.Report.Passed(),
		}
	}

	err = database.Transact(ctx, handler.depot.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, audit.Record{
			Action: "storage.checked", Kind: "storage", Details: map[string]any{"checks": tested},
		})
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.StorageCheckList{Items: items})
}

func (handler *Handler) AcceptStorageProfile(w http.ResponseWriter, r *http.Request, name string) {
	ctx := r.Context()

	if err := authorise(ctx); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	// Comparing many objects takes longer than an ordinary request.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(acceptLimit))

	if err := handler.depot.Accept(ctx, name); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusNoContent, nil)
}

func (depot *Depot) present(check Check) generated.StorageCheck {
	item := generated.StorageCheck{
		Profile: check.Profile, Purpose: generated.StoragePurpose(check.Purpose), Passed: check.Report.Passed(),
		DirectUploads: check.Direct, UnknownObjects: check.Unknown,
		Steps: presentSteps(check.Report.Steps),
	}

	if check.Bucket {
		item.CorsRule = &generated.StorageCorsRule{
			AllowedOrigins: []string{depot.origin}, AllowedMethods: []string{http.MethodPut},
			AllowedHeaders: []string{"content-md5"}, MaxAgeSeconds: ruleAge,
		}
	}

	return item
}

func presentSteps(steps []asset.Step) []generated.StorageStep {
	items := make([]generated.StorageStep, len(steps))

	for index, step := range steps {
		items[index] = generated.StorageStep{
			Name: step.Name, Outcome: generated.StorageStepOutcome(step.Outcome), Code: optional(step.Code),
			Message: optional(step.Message),
		}
	}

	return items
}

func describe(location Location) *generated.StorageLocation {
	return &generated.StorageLocation{
		Kind: generated.StorageLocationKind(location.Kind), Directory: optional(location.Directory),
		Endpoint: optional(location.Endpoint), Bucket: optional(location.Bucket), Prefix: optional(location.Prefix),
	}
}

func optional(text string) *string {
	if text == "" {
		return nil
	}

	return &text
}
