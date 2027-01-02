package metrics

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/vontask/runtime/internal/control/mirrors"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	readTimeout = 5 * time.Second

	// freshness is how long one reading answers scrapes, so that several scrapers cost no more than one.
	freshness = 10 * time.Second
)

// counted describes a gauge that is read from the database.
type counted struct {
	name string

	help string

	label string

	// values lists every label value, so that a state without members is reported as zero.
	values []string

	// query returns a label value and a number in each row.
	query string
}

var gauges = []counted{
	{
		name: "runtime_agents", help: "Agents that have not been revoked, by state.", label: "state",
		values: []string{"online", "offline", "incompatible"},
		query: `SELECT CASE WHEN protocol IS NOT NULL AND protocol NOT BETWEEN ` +
			strconv.Itoa(protocol.Minimum) + ` AND ` + strconv.Itoa(protocol.Version) + ` THEN 'incompatible'
				WHEN reported_at > now() - interval '` + strconv.Itoa(int(protocol.ReportDeadline.Seconds())) + ` seconds'
				THEN 'online' ELSE 'offline' END, count(*)
			FROM agents WHERE revoked_at IS NULL GROUP BY 1`,
	},
	{
		name: "runtime_instances", help: "Placed instances by the state their agent last reported.", label: "state",
		values: []string{"starting", "running", "stopped", "failed", "damaged", "managed", "unknown"},
		query: `SELECT coalesce(o.state, 'unknown'), count(*)
			FROM instances i LEFT JOIN instance_observations o ON o.instance_id = i.id AND o.agent_id = i.agent_id
			WHERE i.removed_at IS NULL AND i.agent_id IS NOT NULL GROUP BY 1`,
	},
	{
		name: "runtime_unplaced_instances", help: "Instances that wait for an agent.",
		query: `SELECT '', count(*) FROM instances
			WHERE agent_id IS NULL AND removed_at IS NULL AND NOT desired_removed AND desired_release_id IS NOT NULL`,
	},
	{
		name: "runtime_operations", help: "Unfinished operations by state.", label: "state",
		values: []string{"queued", "leased"},
		query:  "SELECT state, count(*) FROM operations WHERE state IN ('queued', 'leased') GROUP BY 1",
	},
	{
		name: "runtime_deployments", help: "Unfinished deployments by state.", label: "state",
		values: []string{"awaiting_approval", "pending", "running"},
		query: `SELECT state, count(*) FROM deployments
			WHERE state IN ('awaiting_approval', 'pending', 'running') GROUP BY 1`,
	},
	{
		name: "runtime_discovered_files", help: "Files that agents found and no release owned, by state.", label: "state",
		values: []string{"candidate", "imported", "dismissed", "managed", "gone"},
		query:  "SELECT state, count(*) FROM discovery_files GROUP BY 1",
	},
	{
		name: "runtime_discovery_searches", help: "Instances by the result of their latest search.", label: "result",
		values: []string{"complete", "partial", "requested"},
		query: `SELECT CASE WHEN requested_at IS NOT NULL THEN 'requested' WHEN complete THEN 'complete' ELSE 'partial' END,
				count(*) FROM discovery_inventories GROUP BY 1`,
	},
	{
		name: "runtime_live_targets",
		help: "Deployment targets to which published configuration is applied by itself, by state.", label: "state",
		values: []string{"current", "applying", "waiting", "paused", "blocked"},
		query:  "SELECT state, count(*) FROM live_applications GROUP BY 1",
	},
	{
		name: "runtime_webhooks", help: "Webhooks by state.", label: "state",
		values: []string{"enabled", "failing", "disabled", "suspended"},
		query: `SELECT CASE WHEN suspended_at IS NOT NULL THEN 'suspended' WHEN NOT enabled THEN 'disabled'
				WHEN failing_since IS NOT NULL THEN 'failing' ELSE 'enabled' END, count(*)
			FROM webhooks GROUP BY 1`,
	},
	{
		name: "runtime_webhook_messages_pending", help: "Messages that enabled webhooks have not accepted yet.",
		query: `SELECT '', count(*) FROM webhook_deliveries d JOIN webhooks w ON w.id = d.webhook_id
			WHERE d.state = 'pending' AND w.enabled`,
	},
	{
		name: "runtime_mirrors", help: "Git mirrors by state.", label: "state",
		values: []string{"disabled", "pending", "current", "failing", "diverged", "credential_required"},
		query: "SELECT " + mirrors.StateClause + `, count(*)
			FROM mirrors m JOIN workspaces w ON w.id = m.workspace_id GROUP BY 1`,
	},
	{
		name: "runtime_mirror_revisions_pending", help: "Revisions that the repositories of enabled mirrors lack.",
		query: `SELECT '', coalesce(sum(greatest(w.revision - m.revision, 0)), 0)
			FROM mirrors m JOIN workspaces w ON w.id = m.workspace_id WHERE m.enabled`,
	},
	{
		name: "runtime_mirror_lag_seconds", help: "Age of the oldest revision that an enabled mirror lacks.",
		query: `SELECT '', coalesce(extract(epoch FROM now() - min(r.created_at)), 0)
			FROM mirrors m JOIN revisions r ON r.workspace_id = m.workspace_id AND r.number = m.revision + 1
			WHERE m.enabled`,
	},
	{
		name: "runtime_loop_changes", help: "Undecided live changes by state.", label: "state",
		values: []string{"observed", "pending", "held", "conflict", "proposed", "withheld", "suppressed"},
		query: `SELECT state, count(*) FROM loop_changes WHERE current AND state IN
			('observed', 'pending', 'held', 'conflict', 'proposed', 'withheld', 'suppressed') GROUP BY 1`,
	},
	{
		name: "runtime_loop_targets", help: "Applications in an environment that live changes cannot handle, by state.",
		label: "state", values: []string{"suspended", "failing"},
		query: `SELECT CASE WHEN suspended_at IS NOT NULL THEN 'suspended' ELSE 'failing' END, count(*)
			FROM loop_targets WHERE suspended_at IS NOT NULL OR attempts > 0 GROUP BY 1`,
	},
	{
		name: "runtime_audit_destinations_failing", help: "Enabled audit destinations that do not accept records.",
		query: `SELECT '', count(DISTINCT d.id) FROM audit_destinations d
			JOIN audit_positions p ON p.destination_id = d.id WHERE d.enabled AND p.failing_since IS NOT NULL`,
	},
	{
		name: "runtime_audit_records_unsealed", help: "Audit records that wait to be sealed.",
		query: "SELECT '', count(*) FROM audit_queue",
	},
	{
		name: "runtime_extension_activations", help: "Plugin activations by state.", label: "state",
		values: []string{"pending_approval", "active", "update_pending", "degraded", "disabled"},
		query:  "SELECT state, count(*) FROM extension_activations GROUP BY 1",
	},
	{
		name: "runtime_extension_event_deliveries", help: "Plugin event deliveries by state.", label: "state",
		values: []string{"pending", "delivered", "failed"},
		query:  "SELECT state, count(*) FROM extension_event_deliveries GROUP BY 1",
	},
	{
		name: "runtime_extension_schedule_occurrences", help: "Plugin schedule occurrences by state.", label: "state",
		values: []string{"pending", "running", "succeeded", "failed", "skipped", "cancelled"},
		query:  "SELECT state, count(*) FROM extension_schedule_occurrences GROUP BY 1",
	},
	{
		name: "runtime_recovery_overdue", help: "Whether a backup of Runtime itself is overdue.",
		query: "SELECT '', count(*) FROM recovery_settings WHERE overdue_since IS NOT NULL",
	},
	{
		name: "runtime_recovery_failing", label: "destination",
		help:   "Whether the last finished backup of Runtime itself failed, by destination.",
		values: []string{"local", "s3", "external"},
		query: `SELECT destination, (state = 'failed')::int::bigint FROM (
				SELECT DISTINCT ON (destination) destination, state FROM recovery_runs
				WHERE finished_at IS NOT NULL ORDER BY destination, finished_at DESC
			) latest`,
	},
	{
		name: "runtime_recovery_last_success_timestamp_seconds", label: "destination",
		help:   "When the last successful backup of Runtime itself ended, or 0 without one.",
		values: []string{"local", "s3", "external"},
		query: `SELECT destination, floor(extract(epoch FROM max(finished_at)))::bigint FROM recovery_runs
			WHERE state = 'succeeded' GROUP BY 1`,
	},
}

// Inventory reports the state of the whole installation. Every replica reports the same numbers.
type Inventory struct {
	pool *pgxpool.Pool

	logger *slog.Logger

	descriptions []*prometheus.Desc

	readable *prometheus.Desc

	connections *prometheus.Desc

	// mutex is held while reading, so that scrapes at the same moment share one reading.
	mutex sync.Mutex

	readings []prometheus.Metric

	taken time.Time
}

func NewInventory(pool *pgxpool.Pool, logger *slog.Logger) *Inventory {
	inventory := &Inventory{
		pool:         pool,
		logger:       logger,
		descriptions: make([]*prometheus.Desc, len(gauges)),
		readable: prometheus.NewDesc(
			"runtime_inventory_up", "Whether the numbers about the installation could be read. They are absent otherwise.",
			nil, nil,
		),
		connections: prometheus.NewDesc(
			"runtime_database_connections", "Database connections of this server by state.", []string{"state"}, nil,
		),
	}

	for index, gauge := range gauges {
		var labels []string

		if gauge.label != "" {
			labels = []string{gauge.label}
		}

		inventory.descriptions[index] = prometheus.NewDesc(gauge.name, gauge.help, labels, nil)
	}

	return inventory
}

func (inventory *Inventory) Describe(descriptions chan<- *prometheus.Desc) {
	descriptions <- inventory.readable

	descriptions <- inventory.connections

	for _, description := range inventory.descriptions {
		descriptions <- description
	}
}

func (inventory *Inventory) Collect(target chan<- prometheus.Metric) {
	statistics := inventory.pool.Stat()

	for state, number := range map[string]int32{
		"idle": statistics.IdleConns(), "used": statistics.AcquiredConns(), "limit": statistics.MaxConns(),
	} {
		target <- prometheus.MustNewConstMetric(
			inventory.connections, prometheus.GaugeValue, float64(number), state,
		)
	}

	inventory.mutex.Lock()

	defer inventory.mutex.Unlock()

	if time.Since(inventory.taken) >= freshness {
		inventory.refresh()
	}

	for _, reading := range inventory.readings {
		target <- reading
	}
}

// refresh requires the mutex. A failure is remembered like a success, so that scrapes do not add to an overload.
func (inventory *Inventory) refresh() {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)

	defer cancel()

	readings, err := inventory.read(ctx)
	value := 1.0

	if err != nil {
		inventory.logger.WarnContext(ctx, "Metrics could not be read from the database.", "error", err)

		readings = nil
		value = 0
	}

	inventory.readings = append(
		readings, prometheus.MustNewConstMetric(inventory.readable, prometheus.GaugeValue, value),
	)
	inventory.taken = time.Now()
}

func (inventory *Inventory) read(ctx context.Context) ([]prometheus.Metric, error) {
	var batch pgx.Batch

	for _, gauge := range gauges {
		batch.Queue(gauge.query)
	}

	results := inventory.pool.SendBatch(ctx, &batch)

	defer results.Close()

	var readings []prometheus.Metric

	for index, gauge := range gauges {
		rows, err := results.Query()

		if err != nil {
			return nil, fmt.Errorf("read %s: %w", gauge.name, err)
		}

		var value string
		var number int64

		numbers := map[string]int64{}

		_, err = pgx.ForEachRow(rows, []any{&value, &number}, func() error {
			numbers[value] = number

			return nil
		})

		if err != nil {
			return nil, fmt.Errorf("read %s: %w", gauge.name, err)
		}

		description := inventory.descriptions[index]

		if gauge.label == "" {
			readings = append(
				readings, prometheus.MustNewConstMetric(description, prometheus.GaugeValue, float64(numbers[""])),
			)

			continue
		}

		for _, known := range gauge.values {
			readings = append(
				readings,
				prometheus.MustNewConstMetric(description, prometheus.GaugeValue, float64(numbers[known]), known),
			)
		}
	}

	return readings, nil
}
