package fleet

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const agentColumns = `
	a.id, a.name, a.cordoned, a.build, a.platform, a.protocol, a.labels, a.memory_bytes, a.cpu_millis, a.reported_at,
	a.created_at, a.revoked_at, ` + providerColumn

func (handler *Handler) ListAgents(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListAgentsParams,
) {
	const statement = `
		SELECT ` + agentColumns + ` FROM agents a
		WHERE a.workspace_id = $1 AND ($2::uuid IS NULL OR a.id > $2) AND ($3 OR a.revoked_at IS NULL)
		ORDER BY a.id LIMIT $4`

	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.AgentRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[uuid.UUID](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	revoked := params.Revoked != nil && *params.Revoked

	agents, err := collectRows(
		ctx, handler.pool, scanAgent(now), "list agents", statement, workspaceID, after, revoked, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(agents, limit, func(agent generated.Agent) uuid.UUID { return agent.ID })

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.AgentPage{Items: items, NextCursor: next})
}

func (handler *Handler) GetAgent(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	agentID uuid.UUID,
) {
	ctx := r.Context()

	if err := access.Anywhere(ctx, handler.pool, workspaceID, access.AgentRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	agent, err := handler.readAgent(ctx, handler.pool, workspaceID, agentID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, agent)
}

func (handler *Handler) UpdateAgent(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	agentID uuid.UUID,
) {
	const statement = `
		UPDATE agents SET name = coalesce($3, name), cordoned = coalesce($4, cordoned)
		WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL`

	ctx := r.Context()

	var body generated.AgentUpdate

	if err := httpapi.Decode(r, &body); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var agent generated.Agent

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspaceID, Permission: access.AgentManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		// Nothing is placed on the agent once a cordon has been confirmed.
		if err := LockPlacement(ctx, tx, workspaceID); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, statement, workspaceID, agentID, body.Name, body.Cordoned)

		if err != nil {
			return fmt.Errorf("update agent: %w", err)
		}

		agent, err = handler.readAgent(ctx, tx, workspaceID, agentID)

		if err != nil {
			return err
		}

		if tag.RowsAffected() == 0 {
			return fault.Conflict("agent_revoked", "A revoked agent cannot be changed.")
		}

		if err := notifyWaiter(ctx, tx, uuid.Nil); err != nil {
			return err
		}

		return recordAgent(ctx, tx, workspaceID, agent)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, agent)
}

func (handler *Handler) RevokeAgent(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	agentID uuid.UUID,
) {
	const statement = `
		UPDATE agents SET revoked_at = $3 WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL`

	ctx := r.Context()

	err := database.Transact(ctx, handler.pool, func(tx pgx.Tx) error {
		request := access.Request{Workspace: workspaceID, Permission: access.AgentManage}

		if err := access.Require(ctx, tx, request); err != nil {
			return err
		}

		if err := LockPlacement(ctx, tx, workspaceID); err != nil {
			return err
		}

		now, err := handler.clock(ctx, tx)

		if err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, statement, workspaceID, agentID, now)

		if err != nil {
			return fmt.Errorf("revoke agent: %w", err)
		}

		agent, err := handler.readAgent(ctx, tx, workspaceID, agentID)

		if err != nil || tag.RowsAffected() == 0 {
			return err
		}

		// The reconciler ends the agent's operations, because that needs each target's lock.
		if err := notifyWaiter(ctx, tx, uuid.Nil); err != nil {
			return err
		}

		return recordRevocation(ctx, tx, workspaceID, agentID, agent.Name)
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) readAgent(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	id uuid.UUID,
) (generated.Agent, error) {
	const statement = "SELECT " + agentColumns + " FROM agents a WHERE a.workspace_id = $1 AND a.id = $2"

	now, err := handler.clock(ctx, source)

	if err != nil {
		return generated.Agent{}, err
	}

	return collectOne(ctx, source, scanAgent(now), "agent", statement, workspace, id)
}

func recordAgent(ctx context.Context, tx pgx.Tx, workspace uuid.UUID, agent generated.Agent) error {
	return audit.Write(ctx, tx, audit.Record{
		Workspace: workspace,
		Action:    "agent.updated",
		Kind:      "agent",
		Resource:  agent.ID,
		Details:   map[string]any{"name": agent.Name, "cordoned": agent.Cordoned},
	})
}

func scanAgent(now time.Time) pgx.RowToFunc[generated.Agent] {
	return func(row pgx.CollectableRow) (generated.Agent, error) {
		var agent generated.Agent
		var memory, cpu int64
		var providers []provider

		err := row.Scan(
			&agent.ID,
			&agent.Name,
			&agent.Cordoned,
			&agent.Build,
			&agent.Platform,
			&agent.Protocol,
			&agent.Labels,
			&memory,
			&cpu,
			&agent.ReportedAt,
			&agent.CreatedAt,
			&agent.RevokedAt,
			&providers,
		)

		agent.Capacity = describeResources(memory, cpu)
		agent.Providers = describeProviders(providers)

		switch {
		case agent.RevokedAt != nil:
			agent.State = generated.AgentStateRevoked
		case agent.Protocol != nil && *agent.Protocol != protocol.Version:
			agent.State = generated.AgentStateIncompatible
		case agent.ReportedAt != nil && agent.ReportedAt.After(freshAfter(now)):
			agent.State = generated.AgentStateOnline
		default:
			agent.State = generated.AgentStateOffline
		}

		return agent, err
	}
}

func describeProviders(providers []provider) []generated.AgentProvider {
	described := make([]generated.AgentProvider, len(providers))

	for index, item := range providers {
		described[index] = generated.AgentProvider{
			Name: item.Name, Available: item.Available, Message: item.Message, Capabilities: item.Capabilities,
			InstanceLimit: item.Limit,
		}
	}

	return described
}

func describeResources(memory int64, cpu int64) generated.Resources {
	return generated.Resources{MemoryBytes: &memory, CPUMillis: &cpu}
}
