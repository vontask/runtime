package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	metricRetention = 6 * time.Hour

	// metricLimit bounds how many metrics of one report are stored.
	metricLimit = 5000

	// metricMembers selects the instances of the scope in $2, or of the whole workspace when it is null.
	metricMembers = `
		WITH RECURSIVE below (id) AS (
			SELECT $2::uuid UNION SELECT e.child_id FROM below b JOIN group_edges e ON e.parent_id = b.id
		), members AS (
			SELECT DISTINCT m.instance_id AS id FROM below b JOIN group_matches m ON m.group_id = b.id
		)`

	// metricFilter expects instance i and the workspace, scope, and environment in $1, $2, and $3.
	metricFilter = `i.workspace_id = $1 AND i.removed_at IS NULL AND ($3::uuid IS NULL OR i.environment_id = $3)
		AND ($2::uuid IS NULL OR i.id IN (SELECT id FROM members))`
)

// metricRow is the stored form of a reading. Its names match the columns that storeMetrics selects.
type metricRow struct {
	Instance uuid.UUID `json:"instance_id"`

	Name string `json:"name"`

	Unit string `json:"unit"`

	Kind string `json:"kind"`

	Checked time.Time `json:"checked_at"`

	Value *float64 `json:"value"`

	Rate *float64 `json:"rate"`

	Problem *string `json:"problem"`
}

// metricKey is where a page of summaries ended.
type metricKey struct {
	Name string `json:"n"`

	Unit string `json:"u"`

	Kind string `json:"k"`
}

// describeMetrics selects what every instance reports for the metrics that its desired release declares. The first
// parameter after position holds the present time and the second one the result of freshAfter. A value is fresh for two
// intervals and 30 seconds, unless the application has stopped since.
func describeMetrics(position int) string {
	now := "$" + strconv.Itoa(position)
	after := "$" + strconv.Itoa(position+1)

	return `
		SELECT i.id AS instance_id, i.name AS instance_name, i.application_id, i.environment_id, d.name, d.unit, d.kind,
			d.interval_seconds, r.value, r.rate, r.measured_at, r.problem,
			CASE WHEN r.value IS NULL THEN 'missing'
				WHEN r.agent_id = i.agent_id AND a.revoked_at IS NULL AND ` + protocolCondition() + `
					AND a.reported_at > ` + after + `::timestamptz
					AND r.problem IS DISTINCT FROM '` + protocol.ProblemStopped + `'
					AND r.measured_at > ` + now + `::timestamptz
						- make_interval(secs => 2 * d.interval_seconds + 30) THEN 'fresh'
				ELSE 'stale' END AS state
		FROM instances i
		JOIN release_metrics d ON d.release_id = i.desired_release_id
		LEFT JOIN instance_metrics r ON r.instance_id = i.id AND r.name = d.name AND r.unit = d.unit AND r.kind = d.kind
		LEFT JOIN agents a ON a.id = i.agent_id`
}

func scanMetric(row pgx.CollectableRow) (metric generated.InstanceMetric, err error) {
	err = row.Scan(
		&metric.InstanceID, &metric.InstanceName, &metric.ApplicationID, &metric.EnvironmentID, &metric.Name,
		&metric.Unit, &metric.Kind, &metric.IntervalSeconds, &metric.Value, &metric.RatePerSecond, &metric.MeasuredAt,
		&metric.Problem, &metric.State,
	)

	return metric, err
}

func (handler *Handler) GetInstanceMetrics(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	instanceID generated.InstancePath,
) {
	const locate = "SELECT application_id, environment_id FROM instances WHERE workspace_id = $1 AND id = $2"

	const history = `
		SELECT name, unit, kind, measured_at, value, rate FROM instance_metric_points
		WHERE instance_id = $1 AND bucket > $2 ORDER BY bucket`

	ctx := r.Context()
	request := access.Request{Workspace: workspaceID, Permission: access.InstanceRead, Instance: instanceID}

	scan := func(row pgx.CollectableRow) (environment uuid.UUID, err error) {
		err = row.Scan(&request.Scope, &environment)

		return environment, err
	}

	environment, err := collectOne(ctx, handler.pool, scan, "instance", locate, workspaceID, instanceID)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	request.Environment = &environment

	if err := requireResource(ctx, handler.pool, request, "instance"); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	metrics, err := collectRows(
		ctx, handler.pool, scanMetric, "read metrics", describeMetrics(2)+" WHERE i.id = $1 ORDER BY d.name",
		instanceID, now, freshAfter(now),
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	points := map[metricKey][]generated.MetricPoint{}

	_, err = collectRows(ctx, handler.pool, func(row pgx.CollectableRow) (point generated.MetricPoint, err error) {
		var key metricKey

		err = row.Scan(&key.Name, &key.Unit, &key.Kind, &point.MeasuredAt, &point.Value, &point.RatePerSecond)
		points[key] = append(points[key], point)

		return point, err
	}, "read metric history", history, instanceID, now.Add(-metricRetention))

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	for index := range metrics {
		metric := &metrics[index]
		found := points[metricKey{Name: metric.Name, Unit: metric.Unit, Kind: string(metric.Kind)}]

		if found == nil {
			found = []generated.MetricPoint{}
		}

		metric.Points = &found
	}

	if metrics == nil {
		metrics = []generated.InstanceMetric{}
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstanceMetricList{Items: metrics})
}

func (handler *Handler) ListMetrics(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	params generated.ListMetricsParams,
) {
	ctx := r.Context()
	statement := metricMembers + `, readings AS (` + describeMetrics(4) + `
			WHERE ` + metricFilter + ` AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 6) + `
		), numbers AS (
			SELECT *, CASE WHEN state = 'fresh' THEN CASE kind WHEN 'counter' THEN rate ELSE value END END AS number
			FROM readings
		)
		SELECT name, unit, kind, count(*) FILTER (WHERE state = 'fresh'), count(*) FILTER (WHERE state = 'stale'),
			count(*) FILTER (WHERE state = 'missing'), count(number), sum(number), avg(number), min(number), max(number)
		FROM numbers WHERE $8::text IS NULL OR (name, unit, kind) > ($8, $9::text, $10::text)
		GROUP BY name, unit, kind ORDER BY name, unit, kind LIMIT $11`

	if err := handler.requireMembers(ctx, workspaceID, params.ScopeID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	after, err := httpapi.Position[metricKey](params.Cursor)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	var last *string
	var key metricKey

	if after != nil {
		key = *after
		last = &key.Name
	}

	limit := httpapi.Limit(params.Limit)
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	scan := func(row pgx.CollectableRow) (summary generated.MetricSummary, err error) {
		err = row.Scan(
			&summary.Name, &summary.Unit, &summary.Kind, &summary.Fresh, &summary.Stale, &summary.Missing,
			&summary.Covered, &summary.Sum, &summary.Average, &summary.Minimum, &summary.Maximum,
		)

		return summary, err
	}

	summaries, err := collectRows(
		ctx, handler.pool, scan, "summarise metrics", statement, workspaceID, params.ScopeID, params.EnvironmentID, now,
		freshAfter(now), principal, roles, last, key.Unit, key.Kind, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(summaries, limit, func(summary generated.MetricSummary) metricKey {
		return metricKey{Name: summary.Name, Unit: summary.Unit, Kind: string(summary.Kind)}
	})

	page := generated.MetricPage{Items: items, NextCursor: next}

	if err == nil && params.ScopeID != nil {
		page.Incomplete, err = handler.hidesMetrics(ctx, workspaceID, *params.ScopeID, params.EnvironmentID)
	}

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, page)
}

func (handler *Handler) ListMetricInstances(
	w http.ResponseWriter,
	r *http.Request,
	workspaceID generated.WorkspaceID,
	name string,
	params generated.ListMetricInstancesParams,
) {
	ctx := r.Context()
	statement := metricMembers + `, readings AS (` + describeMetrics(4) + `
			WHERE ` + metricFilter + ` AND ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 6) + `
				AND d.name = $8 AND ($9::uuid IS NULL OR i.id > $9)
		)
		SELECT * FROM readings WHERE $10::text IS NULL OR state = $10 ORDER BY instance_id LIMIT $11`

	if err := handler.requireMembers(ctx, workspaceID, params.ScopeID); err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	if !release.ValidMetric(name) {
		httpapi.Fail(w, r, fault.Invalid("This is not a valid name of a metric."))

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
	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)

	metrics, err := collectRows(
		ctx, handler.pool, scanMetric, "list metrics", statement, workspaceID, params.ScopeID,
		params.EnvironmentID, now, freshAfter(now), principal, roles, name, after, params.State, limit+1,
	)

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	items, next, err := httpapi.Paginate(metrics, limit, func(metric generated.InstanceMetric) uuid.UUID {
		return metric.InstanceID
	})

	if err != nil {
		httpapi.Fail(w, r, err)

		return
	}

	httpapi.Respond(w, r, http.StatusOK, generated.InstanceMetricPage{Items: items, NextCursor: next})
}

// requireMembers requires access to some instance, and hides a scope that the caller may not name.
func (handler *Handler) requireMembers(ctx context.Context, workspace uuid.UUID, scope *uuid.UUID) error {
	if err := access.Reachable(ctx, handler.pool, workspace, access.InstanceRead); err != nil || scope == nil {
		return err
	}

	statement := "SELECT s.id FROM scopes s WHERE s.workspace_id = $1 AND s.id = $3 AND " + access.ScopedNameable(ctx, "s", 2)

	_, err := collectOne(
		ctx, handler.pool, pgx.RowTo[uuid.UUID], "scope", statement, workspace, access.Subject(ctx), *scope,
	)

	return err
}

// hidesMetrics reports whether a scope has instances with metrics that the caller may not read.
func (handler *Handler) hidesMetrics(
	ctx context.Context,
	workspace uuid.UUID,
	scope uuid.UUID,
	environment *uuid.UUID,
) (bool, error) {
	statement := metricMembers + `
		SELECT EXISTS (
			SELECT 1 FROM instances i JOIN release_metrics d ON d.release_id = i.desired_release_id
			WHERE ` + metricFilter + `
				AND NOT ` + access.ScopedInstanceClause(ctx, "i.id", "i.application_id", "i.environment_id", 4) + `)`

	var hidden bool

	principal := access.Subject(ctx)
	roles := access.Allowed(ctx, access.InstanceRead)
	row := handler.pool.QueryRow(ctx, statement, workspace, scope, environment, principal, roles)

	if err := row.Scan(&hidden); err != nil {
		return false, fmt.Errorf("look for hidden metrics: %w", err)
	}

	return hidden, nil
}

// PruneMetrics deletes history that is no longer shown, and readings that no desired release declares any more. Several
// servers may run it at once.
func (handler *Handler) PruneMetrics(ctx context.Context) error {
	const points = "DELETE FROM instance_metric_points WHERE bucket < $1"

	const readings = `
		DELETE FROM instance_metrics m WHERE NOT EXISTS (
			SELECT 1 FROM instances i JOIN release_metrics d ON d.release_id = i.desired_release_id AND d.name = m.name
			WHERE i.id = m.instance_id AND i.removed_at IS NULL)`

	now, err := handler.clock(ctx, handler.pool)

	if err != nil {
		return err
	}

	// A bucket begins before the last value that it holds.
	if err := runStatement(ctx, handler.pool, "prune metrics", points, now.Add(-metricRetention-5*time.Minute)); err != nil {
		return err
	}

	return runStatement(ctx, handler.pool, "prune metrics", readings)
}

// storeMetrics keeps only what the desired release of an instance on this agent declares, which bounds the rows that an
// agent can cause. A problem never erases the last value that the same agent read.
func storeMetrics(
	ctx context.Context,
	tx pgx.Tx,
	caller agentIdentity,
	reported []protocol.Metric,
	now time.Time,
) error {
	const store = `
		WITH accepted AS (
			SELECT item.* FROM jsonb_to_recordset($3::jsonb) AS item (instance_id uuid, name text, unit text, kind text,
				checked_at timestamptz, value double precision, rate double precision, problem text)
			JOIN instances i ON i.id = item.instance_id AND i.workspace_id = $1 AND i.agent_id = $2
				AND i.removed_at IS NULL
			JOIN release_metrics d ON d.release_id = i.desired_release_id AND d.name = item.name
				AND d.unit = item.unit AND d.kind = item.kind
		), points AS (
			INSERT INTO instance_metric_points AS p (instance_id, name, bucket, unit, kind, value, rate, measured_at)
			SELECT instance_id, name, date_bin('5 minutes', checked_at, 'epoch'), unit, kind, value, rate, checked_at
			FROM accepted WHERE value IS NOT NULL ORDER BY instance_id, name
			ON CONFLICT (instance_id, name, bucket) DO UPDATE SET unit = excluded.unit, kind = excluded.kind,
				value = excluded.value, rate = excluded.rate, measured_at = excluded.measured_at
			WHERE excluded.measured_at > p.measured_at + interval '5 seconds'
		)
		INSERT INTO instance_metrics AS m (instance_id, name, agent_id, unit, kind, value, rate, measured_at,
			checked_at, problem)
		SELECT instance_id, name, $2, unit, kind, value, rate, CASE WHEN value IS NOT NULL THEN checked_at END,
			checked_at, problem
		FROM accepted ORDER BY instance_id, name
		ON CONFLICT (instance_id, name) DO UPDATE SET agent_id = excluded.agent_id, unit = excluded.unit,
			kind = excluded.kind, checked_at = excluded.checked_at, problem = excluded.problem,
			(value, rate, measured_at) = (SELECT
				CASE WHEN kept THEN m.value ELSE excluded.value END,
				CASE WHEN kept THEN m.rate ELSE excluded.rate END,
				CASE WHEN kept THEN m.measured_at ELSE excluded.measured_at END
				FROM (SELECT excluded.value IS NULL AND m.agent_id = excluded.agent_id AND m.unit = excluded.unit
					AND m.kind = excluded.kind AS kept) decision)
		WHERE excluded.checked_at > m.checked_at + interval '5 seconds'
			OR (excluded.problem, excluded.agent_id, excluded.unit, excluded.kind)
				IS DISTINCT FROM (m.problem, m.agent_id, m.unit, m.kind)`

	accepted := make([]metricRow, 0, min(len(reported), metricLimit))
	seen := map[[2]string]bool{}

	for _, item := range reported[:min(len(reported), metricLimit)] {
		id, err := uuid.Parse(item.InstanceID)
		key := [2]string{id.String(), item.Name}

		// A repeated metric would make the statement fail, and an invalid one must not make the machine look offline.
		if err != nil || seen[key] || !validReading(item) {
			continue
		}

		seen[key] = true

		accepted = append(accepted, metricRow{
			Instance: id,
			Name:     item.Name,
			Unit:     cleanText(item.Unit, 200),
			Kind:     item.Kind,
			Checked:  now.Add(-time.Duration(item.Age) * time.Millisecond),
			Value:    item.Value,
			Rate:     item.Rate,
			Problem:  optionalText(cleanText(item.Problem, 50)),
		})
	}

	if len(accepted) == 0 {
		return nil
	}

	content, err := json.Marshal(accepted)

	if err != nil {
		return fmt.Errorf("encode metrics: %w", err)
	}

	return runStatement(ctx, tx, "store metrics", store, caller.workspace, caller.id, string(content))
}

// validReading accepts either a value or a problem that is recent enough to be shown.
func validReading(item protocol.Metric) bool {
	if !release.ValidMetric(item.Name) || item.Age < 0 || item.Age > metricRetention.Milliseconds() {
		return false
	}

	if (item.Value == nil) != (item.Problem != "") || (item.Rate != nil && item.Value == nil) {
		return false
	}

	return (item.Value == nil || protocol.ValidNumber(*item.Value)) &&
		(item.Rate == nil || protocol.ValidNumber(*item.Rate))
}
