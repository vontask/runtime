package fleet

import (
	"context"
	"net/http"
	"slices"
	"time"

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

	instances []uuid.UUID

	since time.Time

	owed Obligation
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

	usages, err := loadUsages(ctx, handler.pool, workspaceID, now)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	capacity := generated.Capacity{
		Agents:      make([]generated.CapacityAgent, len(machines)),
		Unsatisfied: []generated.CapacityDemand{},
	}

	for index, host := range machines {
		capacity.Agents[index] = describeMachine(host, usages[host.id])
	}

	for _, item := range shortages {
		manifest, _, err := handler.loader(ctx, handler.pool, workspaceID, item.release)

		if err != nil {
			httpapi.Fail(w, r, err)

			return
		}

		wanted := measureManifest(manifest)
		wanted.owed = item.owed

		capacity.Unsatisfied = append(capacity.Unsatisfied, explainShortage(item, wanted, machines))
	}

	httpapi.Respond(w, r, http.StatusOK, capacity)
}

func (handler *Handler) findShortages(ctx context.Context, workspace uuid.UUID) ([]shortage, error) {
	statement := `
		SELECT t.application_id, t.environment_id, i.desired_release_id, t.provider, t.labels,
			array_agg(i.id ORDER BY i.id), min(i.created_at)
		FROM instances i
		JOIN targets t ON t.application_id = i.application_id AND t.environment_id = i.environment_id
		WHERE i.workspace_id = $1 AND i.agent_id IS NULL AND i.removed_at IS NULL AND NOT i.desired_removed
			AND i.desired_release_id IS NOT NULL
			AND ` + access.ScopedClause(ctx, "t.application_id", "t.environment_id", 2) + `
		GROUP BY t.id, i.desired_release_id ORDER BY t.id, i.desired_release_id`

	scan := func(row pgx.CollectableRow) (item shortage, err error) {
		err = row.Scan(
			&item.application, &item.environment, &item.release, &item.provider, &item.labels, &item.instances,
			&item.since,
		)

		return item, err
	}

	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	found, err := collectRows(
		ctx, handler.pool, scan, "find unplaced instances", statement, workspace, principal, roles,
	)

	if err != nil {
		return nil, err
	}

	return handler.splitShortages(ctx, workspace, found)
}

// splitShortages separates instances of one application that policies treat differently.
func (handler *Handler) splitShortages(
	ctx context.Context,
	workspace uuid.UUID,
	found []shortage,
) ([]shortage, error) {
	var positions []Position

	for _, item := range found {
		for _, instance := range item.instances {
			positions = append(positions, Position{
				Instance: instance, Application: item.application, Environment: item.environment,
			})
		}
	}

	owed, err := handler.findObligations(ctx, handler.pool, workspace, positions)

	if err != nil || len(owed) == 0 {
		return found, err
	}

	var separate []shortage

	for _, item := range found {
		start := len(separate)

		for _, instance := range item.instances {
			action := owed[instance].Action

			index := slices.IndexFunc(separate[start:], func(part shortage) bool {
				return part.owed.Action == action
			})

			if index < 0 {
				part := item
				part.instances = nil
				part.owed = owed[instance]

				index = len(separate) - start
				separate = append(separate, part)
			}

			part := &separate[start+index]
			part.instances = append(part.instances, instance)
		}
	}

	return separate, nil
}

func explainShortage(item shortage, wanted demand, machines []*machine) generated.CapacityDemand {
	described := generated.CapacityDemand{
		ApplicationID: item.application,
		EnvironmentID: item.environment,
		Instances:     len(item.instances),
		ReleaseID:     item.release,
		Provider:      item.provider,
		Labels:        item.labels,
		Resources:     describeResources(wanted.memory, wanted.cpu),
		HostPorts:     slices.Concat([]string{}, wanted.ports),
		Capabilities:  []string{},
		WaitingSince:  item.since,
		Cause:         item.diagnose(wanted, machines),
		Reasons:       []generated.CapacityReason{},
	}

	for _, capability := range wanted.needs(item.provider != "files") {
		described.Capabilities = append(described.Capabilities, string(capability))
	}

	for _, capability := range item.owed.Needs {
		if !slices.Contains(described.Capabilities, string(capability)) {
			described.Capabilities = append(described.Capabilities, string(capability))
		}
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

// diagnose names the one thing that would let the instances be placed. An agent that never reported could still have
// the provider, so it counts as unavailable.
func (item shortage) diagnose(wanted demand, machines []*machine) generated.CapacityCause {
	if len(machines) == 0 {
		return generated.CauseNoAgents
	}

	cause := generated.CauseNoMatch

	for _, host := range machines {
		if host.admits(item.provider, item.labels, wanted) == nil {
			return generated.CausePlacing
		}

		offered, exists := host.find(item.provider)

		if host.differs(item.labels) != nil || host.enforces(item.provider, wanted.owed) != nil ||
			(host.reported != nil && (!exists || offered.lacks(wanted) != "")) {
			continue
		}

		if host.fresh && !host.cordoned && offered.Available {
			cause = generated.CauseNoRoom
		} else if cause == generated.CauseNoMatch {
			cause = generated.CauseAgentsUnavailable
		}
	}

	return cause
}

func describeMachine(host *machine, usage generated.Usage) generated.CapacityAgent {
	state := generated.AgentStateOffline

	switch {
	case host.fresh:
		state = generated.AgentStateOnline
	case host.reported != nil && !host.compatible:
		state = generated.AgentStateIncompatible
	}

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
		State:         state,
		Labels:        host.labels,
		Providers:     describeProviders(host.providers),
		Instances:     host.load,
		ReservedPorts: slices.Concat([]string{}, host.used.ports),
		Usage:         usage,
	}
}
