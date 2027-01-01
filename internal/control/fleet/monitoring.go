package fleet

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const monitoringAttentionLimit = 10

// monitorPosition is where a page of members ended, in attention-first order.
type monitorPosition struct {
	Rank int `json:"r"`

	Name string `json:"n"`

	ID uuid.UUID `json:"i"`
}

// monitoringRows holds the CTEs shared by the overview queries. Parameters $1 to $12 are the target, filters, viewer,
// and time limits; page queries add the cursor and limit after them.
func monitoringRows() string {
	version := fmt.Sprintf("%d", protocol.Version)

	return `
		WITH RECURSIVE below (id) AS (
			SELECT $4::uuid
			UNION
			SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), present AS (
			SELECT i.id AS instance_id FROM instances i
			WHERE i.workspace_id = $1 AND i.removed_at IS NULL
				AND $4::uuid = (SELECT root_scope_id FROM workspaces WHERE id = $1)
			UNION
			SELECT m.instance_id FROM below b JOIN group_matches m ON m.group_id = b.id
		), filtered AS (
			SELECT i.id, i.name, i.application_id, i.environment_id, i.agent_id, i.provider, i.labels
			FROM present p JOIN instances i ON i.id = p.instance_id
			WHERE i.workspace_id = $1 AND i.removed_at IS NULL
				AND ($5::uuid IS NULL OR i.application_id = $5)
				AND ($6::uuid IS NULL OR i.environment_id = $6)
				AND ($7::text IS NULL OR i.provider = $7)
				AND ($8::text IS NULL OR i.labels ->> $8 = $9)
		), assessed AS (
			SELECT f.id, f.name, f.application_id, f.environment_id, f.agent_id, f.provider, f.labels,
				CASE WHEN f.agent_id IS NULL THEN 'pending'
					WHEN ` + trustCondition(11) + ` THEN o.state ELSE 'unknown' END AS state,
				CASE WHEN f.agent_id IS NULL THEN 'pending'
					WHEN NOT (` + reachCondition(11) + `) THEN 'unreachable'
					WHEN o.state IS NULL OR o.state = 'unknown' THEN 'unknown'
					WHEN o.state IN ('failed', 'damaged') THEN 'failed'
					WHEN o.state = 'starting' THEN 'transitional'
					WHEN o.state = 'running' THEN 'running'
					WHEN o.state = 'stopped' THEN 'stopped'
					WHEN o.state = 'managed' THEN 'managed'
					WHEN o.state = 'pending' THEN 'pending'
					ELSE 'unknown' END AS health,
				coalesce(a.revoked_at IS NULL AND a.protocol = ` + version + ` AND a.reported_at > $11, false) AS reporting,
				coalesce(a.revoked_at IS NULL AND a.protocol = ` + version + ` AND a.reported_at > $11
					AND u.agent_id IS NOT DISTINCT FROM f.agent_id, false) AS trusted,
				coalesce(a.revoked_at IS NULL AND a.protocol = ` + version + ` AND a.reported_at > $11
					AND u.measured_at > $12 AND u.agent_id IS NOT DISTINCT FROM f.agent_id, false) AS measure_fresh,
				coalesce(u.source, '') AS source, coalesce(u.measured_at, 'epoch') AS measured_at,
				u.cpu_millis, u.memory_bytes, u.memory_total, u.disk_bytes, u.disk_total, u.received_rate, u.sent_rate
			FROM filtered f
			JOIN instances i ON i.id = f.id
			LEFT JOIN agents a ON a.id = i.agent_id
			LEFT JOIN agent_providers p ON p.agent_id = i.agent_id AND p.name = i.provider
			LEFT JOIN instance_observations o ON o.instance_id = i.id AND o.agent_id = i.agent_id
			LEFT JOIN LATERAL (
				SELECT up.* FROM usage_points up
				WHERE up.subject_id = i.id AND up.measured_at > $10
				ORDER BY up.bucket DESC LIMIT 1
			) u ON true
		), visible AS (
			SELECT a.* FROM assessed a JOIN instances i ON i.id = a.id
			WHERE ` + access.InstanceClause("i.id", "i.application_id", "i.environment_id", 2) + `
		), ranked AS (
			SELECT v.*,
				CASE
					WHEN v.health = 'failed' THEN 0
					WHEN v.health = 'unreachable' THEN 1
					WHEN v.health = 'unknown' THEN 2
					WHEN v.health IN ('pending', 'transitional') THEN 4
					WHEN v.health = 'running' AND (v.measured_at = 'epoch' OR NOT v.measure_fresh) THEN 3
					ELSE 5
				END AS rank
			FROM visible v
		)`
}

func (handler *Handler) GetMonitoringOverview(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.GetMonitoringOverviewParams,
) {
	ctx := r.Context()

	if err := access.Reachable(ctx, handler.pool, workspaceID, access.InstanceRead); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	principal := access.Current(ctx).ID

	scope, err := handler.monitoringScope(ctx, workspaceID, principal, params.ScopeID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	labelKey, labelValue, err := monitoringLabel(params.Label)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[monitorPosition](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	limit := httpapi.Limit(params.Limit)
	roles := access.Roles(access.InstanceRead)

	arguments := []any{
		workspaceID, principal, roles, scope.ID, params.ApplicationID, params.EnvironmentID, params.Provider,
		labelKey, labelValue, now.Add(-usageRetention), freshAfter(now), now.Add(-usageDeadline),
	}

	overview := generated.MonitoringOverview{
		Scope:                    scope,
		GeneratedAt:              now.UTC(),
		RetentionSeconds:         int(usageRetention.Seconds()),
		FreshnessDeadlineSeconds: int(usageDeadline.Seconds()),
		Attention:                []generated.MonitoringAttention{},
		Members:                  []generated.MonitoringMember{},
	}

	if err := handler.monitoringSummary(ctx, arguments, &overview); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var cursorRank, cursorName, cursorID any

	if after != nil {
		cursorRank, cursorName, cursorID = after.Rank, after.Name, after.ID
	}

	pageArguments := append(append([]any{}, arguments...), cursorRank, cursorName, cursorID, limit+1)

	pageWhere := ` WHERE ($13::integer IS NULL
		OR (r.rank, lower(r.name), r.id) > ($13::integer, $14::text, $15::uuid))
		ORDER BY r.rank, lower(r.name), r.id LIMIT $16`

	rows, err := handler.monitoringMembers(ctx, pageArguments, pageWhere)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	members := make([]generated.MonitoringMember, len(rows))
	ranks := make(map[uuid.UUID]int, len(rows))

	for index, row := range rows {
		members[index] = describeMonitoringMember(row, now)
		ranks[row.instance] = row.rank
	}

	page, next, err := httpapi.Paginate(members, limit, func(member generated.MonitoringMember) monitorPosition {
		return monitorPosition{Rank: ranks[member.InstanceID], Name: strings.ToLower(member.Name), ID: member.InstanceID}
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	overview.Members = page
	overview.NextCursor = next

	attention, err := handler.monitoringAttention(ctx, arguments, now)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	overview.Attention = attention

	httpapi.Respond(w, r, http.StatusOK, overview)
}

func (handler *Handler) monitoringScope(
	ctx context.Context,
	workspace uuid.UUID,
	principal uuid.UUID,
	requested *uuid.UUID,
) (generated.ScopeReference, error) {
	const root = "SELECT root_scope_id FROM workspaces WHERE id = $1"

	id := uuid.Nil

	if requested != nil {
		id = *requested
	} else if err := handler.pool.QueryRow(ctx, root, workspace).Scan(&id); err != nil {
		return generated.ScopeReference{}, fmt.Errorf("read workspace root: %w", err)
	}

	statement := `SELECT s.id, s.kind, s.name, scope_path(s.lineage) FROM scopes s
		WHERE s.workspace_id = $1 AND s.id = $2 AND ` + access.Nameable("s", 3)

	var scope generated.ScopeReference

	err := handler.pool.QueryRow(ctx, statement, workspace, id, principal).Scan(
		&scope.ID, &scope.Kind, &scope.Name, &scope.Path,
	)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return scope, fault.Missing("scope")
		}

		return scope, fmt.Errorf("read monitoring scope: %w", err)
	}

	return scope, nil
}

func monitoringLabel(label *string) (*string, *string, error) {
	if label == nil {
		return nil, nil, nil
	}

	key, value, found := strings.Cut(*label, "=")

	if !found || key == "" {
		return nil, nil, fault.Invalid("The label filter must be written as name=value.")
	}

	return &key, &value, nil
}

type monitoringSummary struct {
	every int

	total, running, stopped, managed, failed, transitional, pending, unreachable, unknown int

	fresh, stale, neverMeasured int

	cpuSum, memorySum, diskSum, receivedSum, sentSum *int64

	cpuKnown, memoryKnown, diskKnown, receivedKnown, sentKnown int
}

func (handler *Handler) monitoringSummary(
	ctx context.Context,
	arguments []any,
	overview *generated.MonitoringOverview,
) error {
	statement := monitoringRows() + `
		SELECT (SELECT count(*) FROM filtered),
			count(*),
			count(*) FILTER (WHERE health = 'running'),
			count(*) FILTER (WHERE health = 'stopped'),
			count(*) FILTER (WHERE health = 'managed'),
			count(*) FILTER (WHERE health = 'failed'),
			count(*) FILTER (WHERE health = 'transitional'),
			count(*) FILTER (WHERE health = 'pending'),
			count(*) FILTER (WHERE health = 'unreachable'),
			count(*) FILTER (WHERE health = 'unknown'),
			count(*) FILTER (WHERE measured_at <> 'epoch' AND measure_fresh),
			count(*) FILTER (WHERE measured_at <> 'epoch' AND NOT measure_fresh),
			count(*) FILTER (WHERE measured_at = 'epoch'),
			sum(cpu_millis) FILTER (WHERE measure_fresh AND cpu_millis IS NOT NULL),
			count(cpu_millis) FILTER (WHERE measure_fresh),
			sum(memory_bytes) FILTER (WHERE measure_fresh AND memory_bytes IS NOT NULL),
			count(memory_bytes) FILTER (WHERE measure_fresh),
			sum(disk_bytes) FILTER (WHERE measure_fresh AND disk_bytes IS NOT NULL),
			count(disk_bytes) FILTER (WHERE measure_fresh),
			sum(received_rate) FILTER (WHERE measure_fresh AND received_rate IS NOT NULL),
			count(received_rate) FILTER (WHERE measure_fresh),
			sum(sent_rate) FILTER (WHERE measure_fresh AND sent_rate IS NOT NULL),
			count(sent_rate) FILTER (WHERE measure_fresh)
		FROM visible`

	var summary monitoringSummary

	err := handler.pool.QueryRow(ctx, statement, arguments...).Scan(
		&summary.every, &summary.total, &summary.running, &summary.stopped, &summary.managed, &summary.failed,
		&summary.transitional, &summary.pending, &summary.unreachable, &summary.unknown, &summary.fresh,
		&summary.stale, &summary.neverMeasured, &summary.cpuSum, &summary.cpuKnown, &summary.memorySum,
		&summary.memoryKnown, &summary.diskSum, &summary.diskKnown, &summary.receivedSum, &summary.receivedKnown,
		&summary.sentSum, &summary.sentKnown,
	)

	if err != nil {
		return fmt.Errorf("summarise monitoring: %w", err)
	}

	overview.Incomplete = summary.every > summary.total
	overview.Counts = generated.MonitoringCounts{
		Total: summary.total, Running: summary.running, Stopped: summary.stopped, Managed: summary.managed,
		Failed: summary.failed, Transitional: summary.transitional, Pending: summary.pending,
		Unreachable: summary.unreachable, Unknown: summary.unknown, Fresh: summary.fresh, Stale: summary.stale,
		NeverMeasured: summary.neverMeasured,
	}
	overview.Usage = generated.MonitoringUsage{
		CPU:      monitoringMeasure(summary.cpuSum, summary.cpuKnown, summary.total),
		Memory:   monitoringMeasure(summary.memorySum, summary.memoryKnown, summary.total),
		Disk:     monitoringMeasure(summary.diskSum, summary.diskKnown, summary.total),
		Received: monitoringMeasure(summary.receivedSum, summary.receivedKnown, summary.total),
		Sent:     monitoringMeasure(summary.sentSum, summary.sentKnown, summary.total),
	}

	return nil
}

func monitoringMeasure(sum *int64, known, total int) generated.MonitoringMeasure {
	measure := generated.MonitoringMeasure{
		Aggregation: generated.MonitoringAggregationSum,
		Known:       known,
		Unknown:     max(total-known, 0),
	}

	if known > 0 && sum != nil {
		measure.Value = sum
	}

	return measure
}

type monitoringRow struct {
	instance uuid.UUID

	name string

	application uuid.UUID

	environment uuid.UUID

	agent *uuid.UUID

	provider string

	labels map[string]string

	state string

	health string

	trusted bool

	usage usageRow

	rank int
}

func (handler *Handler) monitoringMembers(
	ctx context.Context,
	arguments []any,
	where string,
) ([]monitoringRow, error) {
	statement := monitoringRows() + `
		SELECT r.id, r.name, r.application_id, r.environment_id, r.agent_id, r.provider, r.labels, r.state, r.health,
			r.trusted, r.source, r.measured_at, r.cpu_millis, r.memory_bytes, r.memory_total, r.disk_bytes,
			r.disk_total, r.received_rate, r.sent_rate, r.rank
		FROM ranked r` + where

	scan := func(row pgx.CollectableRow) (monitoringRow, error) {
		var item monitoringRow

		err := row.Scan(
			&item.instance, &item.name, &item.application, &item.environment, &item.agent, &item.provider,
			&item.labels, &item.state, &item.health, &item.trusted, &item.usage.Source, &item.usage.Measured,
			&item.usage.CPUMillis, &item.usage.MemoryBytes, &item.usage.MemoryTotal, &item.usage.DiskBytes,
			&item.usage.DiskTotal, &item.usage.ReceivedRate, &item.usage.SentRate, &item.rank,
		)

		return item, err
	}

	rows, err := collectRows(ctx, handler.pool, scan, "read monitoring members", statement, arguments...)

	if err != nil {
		return nil, err
	}

	return rows, nil
}

func (handler *Handler) monitoringAttention(
	ctx context.Context,
	arguments []any,
	now time.Time,
) ([]generated.MonitoringAttention, error) {
	rows, err := handler.monitoringMembers(
		ctx, arguments, " WHERE r.rank < 5 ORDER BY r.rank, lower(r.name), r.id LIMIT 10",
	)

	if err != nil {
		return nil, err
	}

	attention := make([]generated.MonitoringAttention, 0, len(rows))

	for _, row := range rows {
		member := describeMonitoringMember(row, now)

		if member.Concern == nil {
			continue
		}

		item := generated.MonitoringAttention{
			InstanceID: member.InstanceID, Name: member.Name, ApplicationID: member.ApplicationID,
			EnvironmentID: member.EnvironmentID, AgentID: member.AgentID, Code: member.Concern.Code,
			Severity: member.Concern.Severity, Message: member.Concern.Message,
		}

		attention = append(attention, item)

		if len(attention) == monitoringAttentionLimit {
			break
		}
	}

	return attention, nil
}

func describeMonitoringMember(row monitoringRow, now time.Time) generated.MonitoringMember {
	usage := row.usage.describe(row.trusted, now)
	health := generated.MonitoringHealth(row.health)

	member := generated.MonitoringMember{
		InstanceID: row.instance, Name: row.name, ApplicationID: row.application, EnvironmentID: row.environment,
		AgentID: row.agent, State: generated.InstanceState(row.state), Health: health, Usage: usage,
	}

	if row.provider != "" {
		provider := row.provider
		member.Provider = &provider
	}

	labels := generated.Labels(row.labels)
	member.Labels = &labels
	member.Concern = monitoringConcern(health, usage)

	return member
}

func monitoringConcern(health generated.MonitoringHealth, usage generated.Usage) *generated.MonitoringConcern {
	concern := func(code generated.MonitoringConcernCode, severity generated.MonitoringSeverity, message string) *generated.MonitoringConcern {
		return &generated.MonitoringConcern{Code: code, Severity: severity, Message: message}
	}

	switch health {
	case generated.MonitoringHealthFailed:
		return concern(generated.ConcernFailed, generated.Critical, "The instance is in a failed state.")
	case generated.MonitoringHealthUnreachable:
		return concern(
			generated.ConcernUnreachable, generated.Critical,
			"The agent that holds the instance is not reporting, or its provider is unavailable.",
		)
	case generated.MonitoringHealthUnknown:
		return concern(
			generated.ConcernUnknown, generated.Warning,
			"The agent answers, but no current state of the instance is known.",
		)
	case generated.MonitoringHealthPending:
		return concern(generated.ConcernPending, generated.Warning, "The instance is waiting to be placed or started.")
	case generated.MonitoringHealthTransitional:
		return concern(generated.ConcernTransitioning, generated.Warning, "The instance is starting.")
	case generated.MonitoringHealthRunning:
		if usage.MeasuredAt == nil {
			return concern(generated.ConcernUnmeasured, generated.Warning, "The instance has not been measured yet.")
		}

		if !usage.Fresh {
			return concern(generated.ConcernStale, generated.Warning, "The latest measurement is out of date.")
		}
	}

	return nil
}
