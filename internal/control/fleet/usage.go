package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	usageRetention = 24 * time.Hour

	// usageDeadline is how long a measurement describes the present. Agents measure every 30 seconds.
	usageDeadline = 90 * time.Second

	// usageLateness is the oldest measurement that is stored.
	usageLateness = 5 * time.Minute

	usageColumns = `u.subject_id, u.source, u.measured_at, u.cpu_millis, u.memory_bytes, u.memory_total, u.disk_bytes,
		u.disk_total, u.received_rate, u.sent_rate`
)

// usageRow is the stored form of a measurement. Its names match the columns of usage_points.
type usageRow struct {
	Subject uuid.UUID `json:"subject_id"`

	Instance *uuid.UUID `json:"instance_id"`

	Measured time.Time `json:"measured_at"`

	Source string `json:"source"`

	CPUMillis *int64 `json:"cpu_millis"`

	MemoryBytes *int64 `json:"memory_bytes"`

	MemoryTotal *int64 `json:"memory_total"`

	DiskBytes *int64 `json:"disk_bytes"`

	DiskTotal *int64 `json:"disk_total"`

	ReceivedRate *int64 `json:"received_rate"`

	SentRate *int64 `json:"sent_rate"`

	// held says that the measurement came from the agent that still holds the subject.
	held bool
}

func (handler *Handler) GetInstanceUsage(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID uuid.UUID,
	params generated.GetInstanceUsageParams,
) {
	const statement = `
		SELECT i.application_id, i.environment_id, i.agent_id,
			coalesce(a.revoked_at IS NULL AND a.protocol = ANY ($3) AND a.reported_at > $4, false)
		FROM instances i LEFT JOIN agents a ON a.id = i.agent_id
		WHERE i.workspace_id = $1 AND i.id = $2`

	ctx := r.Context()
	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	from, to, bucket, aggregate, err := resolveUsageHistory(params, now)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var holder *uuid.UUID
	var reporting bool

	request := access.Request{Workspace: workspaceID, Permission: access.InstanceRead, Instance: instanceID}

	scan := func(row pgx.CollectableRow) (environment uuid.UUID, err error) {
		err = row.Scan(&request.Scope, &environment, &holder, &reporting)

		return environment, err
	}

	environment, err := collectOne(
		ctx, handler.pool, scan, "instance", statement, workspaceID, instanceID, protocol.Supported(), freshAfter(now),
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request.Environment = &environment

	if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondUsage(w, r, instanceID, holder, reporting, now, from, to, bucket, aggregate)
}

func (handler *Handler) GetAgentUsage(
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

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	handler.respondUsage(
		w, r, agentID, &agentID, agent.State == generated.AgentStateOnline, now, now.Add(-usageRetention), now,
		5*60, generated.UsageAggregationLast,
	)
}

// resolveUsageHistory resolves the requested range and summary within the retention window.
func resolveUsageHistory(
	params generated.GetInstanceUsageParams,
	now time.Time,
) (time.Time, time.Time, int64, generated.UsageAggregation, error) {
	from := now.Add(-usageRetention)
	to := now

	if params.To != nil {
		to = params.To.UTC()

		if to.After(now) {
			to = now
		}
	}

	if params.From != nil {
		from = params.From.UTC()

		if from.Before(now.Add(-usageRetention)) {
			from = now.Add(-usageRetention)
		}
	}

	if from.After(to) {
		return time.Time{}, time.Time{}, 0, "", fault.Invalid(
			"The history range is empty. Choose a start before the end and within the last 24 hours.",
		)
	}

	bucket := int64(5 * 60)

	if params.Bucket != nil {
		switch *params.Bucket {
		case generated.UsageBucketFiveMinutes:
		case generated.UsageBucketFifteenMinutes:
			bucket = 15 * 60
		case generated.UsageBucketHour:
			bucket = 60 * 60
		default:
			return time.Time{}, time.Time{}, 0, "", fault.Invalid("The history bucket must be 5m, 15m, or 1h.")
		}
	}

	aggregate := generated.UsageAggregationLast

	if params.Aggregate != nil {
		aggregate = *params.Aggregate

		if !aggregate.Valid() {
			return time.Time{}, time.Time{}, 0, "", fault.Invalid("The aggregation must be last, avg, or max.")
		}
	}

	return from, to, bucket, aggregate, nil
}

// respondUsage expects an authorised caller. A measurement by an agent that no longer holds the instance is history.
func (handler *Handler) respondUsage(
	w http.ResponseWriter,
	r *http.Request,
	subject uuid.UUID,
	holder *uuid.UUID,
	reporting bool,
	now time.Time,
	from time.Time,
	to time.Time,
	bucket int64,
	aggregate generated.UsageAggregation,
) {
	const statement = `
		SELECT ` + usageColumns + `, u.agent_id IS NOT DISTINCT FROM $3 FROM usage_points u
		WHERE u.subject_id = $1 AND u.measured_at > $2 ORDER BY u.bucket`

	scan := func(row pgx.CollectableRow) (usageRow, error) {
		var item usageRow

		err := row.Scan(append(item.targets(), &item.held)...)

		return item, err
	}

	rows, err := collectRows(
		r.Context(), handler.pool, scan, "read usage", statement, subject, now.Add(-usageRetention), holder,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	history := generated.UsageHistory{
		Current:                  usageRow{}.describe(false, now),
		Points:                   summarizeUsage(rows, now, reporting, from, to, bucket, aggregate),
		From:                     from,
		To:                       to,
		BucketSeconds:            int(bucket),
		Aggregation:              aggregate,
		RetentionSeconds:         int(usageRetention.Seconds()),
		FreshnessDeadlineSeconds: int(usageDeadline.Seconds()),
	}

	if len(rows) > 0 {
		latest := rows[len(rows)-1]
		history.Current = latest.describe(reporting && latest.held, now)
	}

	httpapi.Respond(w, r, http.StatusOK, history)
}

type usageTotals struct {
	latest time.Time

	source string

	held bool

	cpu, memory, disk, received, sent metricTotals
}

type metricTotals struct {
	count int64

	sum int64

	max int64

	last int64
}

func (totals *metricTotals) add(value *int64) {
	if value == nil {
		return
	}

	if totals.count == 0 || *value > totals.max {
		totals.max = *value
	}

	totals.count++
	totals.sum += *value
	totals.last = *value
}

func (totals metricTotals) value(aggregate generated.UsageAggregation) *int64 {
	if totals.count == 0 {
		return nil
	}

	var chosen int64

	switch aggregate {
	case generated.UsageAggregationAverage:
		chosen = (totals.sum + totals.count/2) / totals.count
	case generated.UsageAggregationMaximum:
		chosen = totals.max
	default:
		chosen = totals.last
	}

	return &chosen
}

// summarizeUsage groups stored points into the requested buckets, skipping samples outside the range.
func summarizeUsage(
	rows []usageRow,
	now time.Time,
	reporting bool,
	from time.Time,
	to time.Time,
	bucket int64,
	aggregate generated.UsageAggregation,
) []generated.Usage {
	buckets := map[int64]*usageTotals{}

	var order []int64

	for _, row := range rows {
		if row.Measured.Before(from) || row.Measured.After(to) {
			continue
		}

		key := row.Measured.Unix() / bucket
		totals, known := buckets[key]

		if !known {
			totals = &usageTotals{}
			buckets[key] = totals
			order = append(order, key)
		}

		if totals.latest.IsZero() || row.Measured.After(totals.latest) {
			totals.latest = row.Measured
			totals.source = row.Source
			totals.held = row.held
		}

		totals.cpu.add(row.CPUMillis)
		totals.memory.add(row.MemoryBytes)
		totals.disk.add(row.DiskBytes)
		totals.received.add(row.ReceivedRate)
		totals.sent.add(row.SentRate)
	}

	slices.Sort(order)

	points := make([]generated.Usage, 0, len(order))

	for _, key := range order {
		totals := buckets[key]

		summary := usageRow{
			Measured:     totals.latest,
			Source:       totals.source,
			CPUMillis:    totals.cpu.value(aggregate),
			MemoryBytes:  totals.memory.value(aggregate),
			DiskBytes:    totals.disk.value(aggregate),
			ReceivedRate: totals.received.value(aggregate),
			SentRate:     totals.sent.value(aggregate),
			held:         totals.held,
		}

		points = append(points, summary.describe(reporting && totals.held, now))
	}

	return points
}

// loadUsages returns the latest measurement of every machine that has not been revoked.
func loadUsages(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	now time.Time,
) (map[uuid.UUID]generated.Usage, error) {
	const statement = `
		SELECT a.id, coalesce(u.source, ''), coalesce(u.measured_at, 'epoch'), u.cpu_millis, u.memory_bytes,
			u.memory_total, u.disk_bytes, u.disk_total, u.received_rate, u.sent_rate,
			coalesce(a.protocol = ANY ($3) AND a.reported_at > $4, false)
		FROM agents a
		LEFT JOIN LATERAL (
			SELECT * FROM usage_points p WHERE p.subject_id = a.id AND p.measured_at > $2
			ORDER BY p.bucket DESC LIMIT 1
		) u ON true
		WHERE a.workspace_id = $1 AND a.revoked_at IS NULL`

	rows, err := source.Query(ctx, statement, workspace, now.Add(-usageRetention), protocol.Supported(), freshAfter(now))

	if err != nil {
		return nil, fmt.Errorf("read machine usage: %w", err)
	}

	var item usageRow
	var fresh bool

	usages := map[uuid.UUID]generated.Usage{}

	_, err = pgx.ForEachRow(rows, append(item.targets(), &fresh), func() error {
		usages[item.Subject] = item.describe(fresh, now)

		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("read machine usage: %w", err)
	}

	return usages, nil
}

// PruneUsage deletes measurements that are no longer shown. Several servers may run it at once.
func (handler *Handler) PruneUsage(ctx context.Context) error {
	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		return err
	}

	const statement = "DELETE FROM usage_points WHERE bucket < $1"

	return runStatement(ctx, handler.pool, "prune usage", statement, now.Add(-usageRetention-usageLateness))
}

func checkUsage(reported []protocol.Usage) error {
	for _, item := range reported {
		if item.Source == "" || len(item.Source) > 63 || item.Age < 0 {
			return fault.Invalid("A measurement needs a source and an age that is not negative.")
		}

		for _, value := range []*int64{
			item.CPUMillis, item.MemoryBytes, item.MemoryTotal, item.DiskBytes, item.DiskTotal, item.ReceivedRate,
			item.SentRate,
		} {
			if value != nil && *value < 0 {
				return fault.Invalid("A measured value must not be negative.")
			}
		}
	}

	return nil
}

// storeUsage ignores instances that are not assigned to the agent, and measurements it already has.
func storeUsage(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Usage,
	now time.Time,
) error {
	const store = `
		INSERT INTO usage_points (subject_id, bucket, workspace_id, agent_id, instance_id, measured_at, source, cpu_millis,
			memory_bytes, memory_total, disk_bytes, disk_total, received_rate, sent_rate)
		SELECT item.subject_id, date_bin('5 minutes', item.measured_at, 'epoch'), $1, $2, item.instance_id,
			item.measured_at, item.source, item.cpu_millis, item.memory_bytes, item.memory_total, item.disk_bytes,
			item.disk_total, item.received_rate, item.sent_rate
		FROM jsonb_to_recordset($3::jsonb) AS item (subject_id uuid, instance_id uuid, measured_at timestamptz,
			source text, cpu_millis bigint, memory_bytes bigint, memory_total bigint, disk_bytes bigint,
			disk_total bigint, received_rate bigint, sent_rate bigint)
		WHERE item.instance_id IS NULL OR EXISTS (SELECT 1 FROM instances i
			WHERE i.id = item.instance_id AND i.workspace_id = $1 AND i.agent_id = $2 AND i.removed_at IS NULL)
		ORDER BY item.subject_id
		ON CONFLICT (subject_id, bucket) DO UPDATE SET agent_id = excluded.agent_id,
			measured_at = excluded.measured_at, source = excluded.source, cpu_millis = excluded.cpu_millis,
			memory_bytes = excluded.memory_bytes, memory_total = excluded.memory_total,
			disk_bytes = excluded.disk_bytes, disk_total = excluded.disk_total,
			received_rate = excluded.received_rate, sent_rate = excluded.sent_rate
		WHERE excluded.measured_at > usage_points.measured_at + interval '5 seconds'`

	var accepted []usageRow

	seen := map[uuid.UUID]bool{}

	for _, item := range reported {
		if item.Age > usageLateness.Milliseconds() {
			continue
		}

		row := usageRow{
			Subject:      caller.id,
			Measured:     now.Add(-time.Duration(item.Age) * time.Millisecond),
			Source:       cleanText(item.Source, 63),
			CPUMillis:    item.CPUMillis,
			MemoryBytes:  item.MemoryBytes,
			MemoryTotal:  item.MemoryTotal,
			DiskBytes:    item.DiskBytes,
			DiskTotal:    item.DiskTotal,
			ReceivedRate: item.ReceivedRate,
			SentRate:     item.SentRate,
		}

		if item.InstanceID != "" {
			id, err := uuid.Parse(item.InstanceID)

			if err != nil {
				continue
			}

			row.Subject = id
			row.Instance = &id
		}

		// A repeated subject would make the statement fail.
		if !seen[row.Subject] {
			seen[row.Subject] = true
			accepted = append(accepted, row)
		}
	}

	if len(accepted) == 0 {
		return nil
	}

	content, err := json.Marshal(accepted)

	if err != nil {
		return fmt.Errorf("encode usage: %w", err)
	}

	return runStatement(ctx, tx, "store usage", store, caller.workspace, caller.id, string(content))
}

// targets lists the fields in the order of usageColumns.
func (row *usageRow) targets() []any {
	return []any{
		&row.Subject, &row.Source, &row.Measured, &row.CPUMillis, &row.MemoryBytes, &row.MemoryTotal, &row.DiskBytes,
		&row.DiskTotal, &row.ReceivedRate, &row.SentRate,
	}
}

func (row usageRow) describe(trusted bool, now time.Time) generated.Usage {
	described := generated.Usage{
		CPUMillis:              row.CPUMillis,
		MemoryBytes:            row.MemoryBytes,
		MemoryTotalBytes:       row.MemoryTotal,
		DiskBytes:              row.DiskBytes,
		DiskTotalBytes:         row.DiskTotal,
		ReceivedBytesPerSecond: row.ReceivedRate,
		SentBytesPerSecond:     row.SentRate,
		Unknown:                []generated.UsageMetric{},
	}

	if row.Source != "" {
		described.Source = &row.Source
		described.MeasuredAt = &row.Measured
		described.Fresh = trusted && row.Measured.After(now.Add(-usageDeadline))
	}

	for _, metric := range []struct {
		name generated.UsageMetric

		known bool
	}{
		{generated.UsageCPU, row.CPUMillis != nil},
		{generated.UsageMemory, row.MemoryBytes != nil},
		{generated.UsageDisk, row.DiskBytes != nil},
		{generated.UsageNetwork, row.ReceivedRate != nil && row.SentRate != nil},
	} {
		if !metric.known {
			described.Unknown = append(described.Unknown, metric.name)
		}
	}

	return described
}
