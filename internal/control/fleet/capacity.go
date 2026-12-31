package fleet

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// shortage is a group of instances that wait for an agent with the same needs.
type shortage struct {
	application uuid.UUID

	environment uuid.UUID

	release uuid.UUID

	provider string

	labels map[string]string

	count int
}

func (handler *Handler) GetCapacity(w http.ResponseWriter, r *http.Request, workspaceID generated.WorkspaceID) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.AgentRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	machines, err := loadMachines(ctx, handler.pool, workspaceID, now)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	shortages, err := handler.findShortages(ctx, workspaceID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	capacity := generated.Capacity{
		Agents:      make([]generated.CapacityAgent, len(machines)),
		Unsatisfied: []generated.CapacityDemand{},
	}

	for index, host := range machines {
		capacity.Agents[index] = describeMachine(host)
	}

	for _, item := range shortages {
		manifest, _, err := handler.loader(ctx, handler.pool, workspaceID, item.release)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		capacity.Unsatisfied = append(capacity.Unsatisfied, explainShortage(item, measureManifest(manifest), machines))
	}

	httpapi.Respond(w, r, http.StatusOK, capacity)
}

func (handler *Handler) findShortages(ctx context.Context, workspace uuid.UUID) ([]shortage, error) {
	statement := `
		SELECT t.application_id, t.environment_id, i.desired_release_id, t.provider, t.labels, count(*)
		FROM instances i
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE i.workspace_id = $1 AND i.agent_id IS NULL AND i.removed_at IS NULL AND NOT i.desired_removed
			AND i.desired_release_id IS NOT NULL
			AND ` + access.Clause("t.application_id", "t.environment_id", 2) + `
		GROUP BY t.id, i.desired_release_id ORDER BY t.id, i.desired_release_id`

	scan := func(row pgx.CollectableRow) (item shortage, err error) {
		err = row.Scan(&item.application, &item.environment, &item.release, &item.provider, &item.labels, &item.count)

		return item, err
	}

	principal := access.Current(ctx).ID
	roles := access.Roles(access.InstanceRead)

	return collectRows(ctx, handler.pool, scan, "find unplaced instances", statement, workspace, principal, roles)
}

func explainShortage(item shortage, wanted demand, machines []*machine) generated.CapacityDemand {
	described := generated.CapacityDemand{
		ApplicationID: item.application,
		EnvironmentID: item.environment,
		Instances:     item.count,
		Provider:      item.provider,
		Labels:        item.labels,
		Resources:     describeResources(wanted.memory, wanted.cpu),
		Reasons:       []generated.CapacityReason{},
	}

	for _, host := range machines {
		if problem := host.admits(item.provider, item.labels, wanted); problem != nil {
			described.Reasons = append(described.Reasons, generated.CapacityReason{
				AgentID: host.id, Code: problem.code, Message: problem.message,
			})
		}
	}

	return described
}

func describeMachine(host *machine) generated.CapacityAgent {
	return generated.CapacityAgent{
		AgentID:    host.id,
		Name:       host.name,
		Fresh:      host.fresh,
		Cordoned:   host.cordoned,
		ReportedAt: host.reported,
		Total:      describeResources(host.total.memory, host.total.cpu),
		Reserved:   describeResources(host.used.memory, host.used.cpu),
		Available: describeResources(
			max(host.total.memory-host.used.memory, 0), max(host.total.cpu-host.used.cpu, 0),
		),
		FreeInstances: host.spare(),
	}
}
