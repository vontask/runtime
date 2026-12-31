package fleet_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

type instanceSpec struct {
	name     string
	provider string
	labels   map[string]string
	agent    *uuid.UUID
	state    string
	ordinal  int
}

func seedInstance(
	t *testing.T,
	world *world,
	tenant *tenant,
	application uuid.UUID,
	environment uuid.UUID,
	spec instanceSpec,
) uuid.UUID {
	t.Helper()

	if spec.provider == "" {
		spec.provider = "docker"
	}

	world.exec(t, `INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
		VALUES ($1, $2, $3, $4, 1, $5) ON CONFLICT (workspace_id, application_id, environment_id) DO NOTHING`,
		uuid.New(), tenant.id, application, environment, spec.provider)

	labels := spec.labels

	if labels == nil {
		labels = map[string]string{}
	}

	encoded, err := json.Marshal(labels)

	if err != nil {
		t.Fatal(err)
	}

	id := uuid.New()

	world.exec(t, `INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider,
		agent_id, labels) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		id, tenant.id, application, environment, spec.ordinal, spec.name, spec.provider, spec.agent, string(encoded))

	if spec.agent != nil && spec.state != "" {
		world.exec(t, `INSERT INTO instance_observations (instance_id, workspace_id, agent_id, state, ready, reported_at)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			id, tenant.id, *spec.agent, spec.state, spec.state == "running", world.clock.now)
	}

	return id
}

type usageValues struct {
	cpu, memory, disk, received, sent *int64
}

func seedUsage(
	t *testing.T,
	world *world,
	tenant *tenant,
	instance uuid.UUID,
	agent uuid.UUID,
	measured time.Time,
	values usageValues,
) {
	t.Helper()

	world.exec(t, `INSERT INTO usage_points (subject_id, bucket, workspace_id, agent_id, instance_id, measured_at,
		source, cpu_millis, memory_bytes, memory_total, disk_bytes, disk_total, received_rate, sent_rate)
		VALUES ($1, $2, $3, $4, $1, $2, 'docker', $5, $6, NULL, $7, NULL, $8, $9)
		ON CONFLICT (subject_id, bucket) DO UPDATE SET agent_id = excluded.agent_id, measured_at = excluded.measured_at,
			source = excluded.source, cpu_millis = excluded.cpu_millis, memory_bytes = excluded.memory_bytes,
			disk_bytes = excluded.disk_bytes, received_rate = excluded.received_rate, sent_rate = excluded.sent_rate`,
		instance, measured, tenant.id, agent, values.cpu, values.memory, values.disk, values.received, values.sent)
}

func seedGroup(
	t *testing.T,
	world *world,
	tenant *tenant,
	slug string,
	instances ...uuid.UUID,
) uuid.UUID {
	t.Helper()

	id := uuid.New()

	world.exec(t, `INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'group', $4, $4, ARRAY[$3::uuid, $1::uuid])`,
		id, tenant.id, tenant.root, slug)

	for _, instance := range instances {
		world.exec(t, `INSERT INTO included_instances (workspace_id, group_id, instance_id) VALUES ($1, $2, $3)`,
			tenant.id, id, instance)
	}

	return id
}

func limitedUser(t *testing.T, world *world, tenant *tenant, slug string, application uuid.UUID) uuid.UUID {
	t.Helper()

	id := uuid.New()

	world.exec(t, `INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, $3, '')`,
		id, slug+"@example.com", "User "+slug)
	world.exec(t, `INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)`, tenant.id, id)
	world.exec(t, `INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES ($1, $2, $3, 'viewer', $4)`,
		uuid.New(), tenant.id, id, application)

	return id
}

func sendAs(
	t *testing.T,
	world *world,
	tenant *tenant,
	user uuid.UUID,
	status int,
	method, path string,
	body any,
) []byte {
	t.Helper()

	got, content := transmit(t, method, world.url+"/api/v1/workspaces/"+tenant.id.String()+path, body, http.Header{
		"Test-User": {user.String()},
	})

	if got != status {
		world.logs.mutex.Lock()
		logged := world.logs.content.String()
		world.logs.mutex.Unlock()
		t.Fatalf("%s %s: status %d, want %d: %s\n%s", method, path, got, status, content, logged)
	}

	return content
}

func expectAs[Result any](
	t *testing.T,
	world *world,
	tenant *tenant,
	user uuid.UUID,
	status int,
	method, path string,
	body any,
) Result {
	t.Helper()

	content := sendAs(t, world, tenant, user, status, method, path, body)

	var result Result

	if len(content) > 0 {
		if err := json.Unmarshal(content, &result); err != nil {
			t.Fatal(err)
		}
	}

	return result
}

// monitoringFixture builds a group of eight instances covering every health bucket and usage state.
type monitoringFixture struct {
	world       *world
	main        *tenant
	node        *machine
	dead        *machine
	group       uuid.UUID
	application uuid.UUID
	runningOne  uuid.UUID
	runningTwo  uuid.UUID
	staleOne    uuid.UUID
	stoppedOne  uuid.UUID
	pendingOne  uuid.UUID
	unreachable uuid.UUID
	failedOne   uuid.UUID
	unknownOne  uuid.UUID
}

func newMonitoringFixture(t *testing.T) *monitoringFixture {
	t.Helper()

	world := newWorld(t)
	main := world.main
	world.clock.mutex.Lock()
	world.clock.now = world.clock.now.Truncate(time.Minute)
	world.clock.mutex.Unlock()

	node := main.enrol(t, "live", 1<<30)
	dead := main.enrol(t, "dead", 1<<30)
	second := main.scope(t, "second")
	fixture := &monitoringFixture{world: world, main: main, node: node, dead: dead, application: main.application}

	now := world.clock.now

	fixture.runningOne = seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "Running One", labels: map[string]string{"region": "asia"}, agent: &node.id, state: "running", ordinal: 1,
	})
	fixture.runningTwo = seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "Running Two", agent: &node.id, state: "running", ordinal: 2,
	})
	fixture.staleOne = seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "Stale One", agent: &node.id, state: "running", ordinal: 3,
	})
	fixture.failedOne = seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "Failed One", agent: &node.id, state: "failed", ordinal: 4,
	})
	fixture.unknownOne = seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "Unknown One", agent: &node.id, state: "", ordinal: 5,
	})
	fixture.stoppedOne = seedInstance(t, world, main, second, main.env, instanceSpec{
		name: "Stopped One", agent: &node.id, state: "stopped", ordinal: 1,
	})
	fixture.pendingOne = seedInstance(t, world, main, second, main.env, instanceSpec{
		name: "Pending One", ordinal: 2,
	})
	fixture.unreachable = seedInstance(t, world, main, second, main.env, instanceSpec{
		name: "Unreachable One", agent: &dead.id, state: "running", ordinal: 3,
	})

	world.exec(t, "UPDATE agents SET reported_at = $2 WHERE id = $1", dead.id, now.Add(-10*time.Minute))

	seedUsage(t, world, main, fixture.runningOne, node.id, now.Add(-10*time.Second), usageValues{
		cpu: amount(100), memory: amount(1000), disk: amount(10), received: amount(5), sent: amount(7),
	})
	seedUsage(t, world, main, fixture.runningTwo, node.id, now.Add(-10*time.Second), usageValues{
		cpu: amount(200), disk: amount(20),
	})
	seedUsage(t, world, main, fixture.staleOne, node.id, now.Add(-100*time.Second), usageValues{
		cpu: amount(999), memory: amount(999), disk: amount(999), received: amount(9), sent: amount(9),
	})
	seedUsage(t, world, main, fixture.failedOne, node.id, now.Add(-10*time.Second), usageValues{
		cpu: amount(7), memory: amount(70), disk: amount(7), received: amount(1), sent: amount(2),
	})
	seedUsage(t, world, main, fixture.unreachable, dead.id, now.Add(-10*time.Second), usageValues{
		cpu: amount(50), memory: amount(50), disk: amount(50), received: amount(1), sent: amount(1),
	})

	fixture.group = seedGroup(t, world, main, "operations",
		fixture.runningOne, fixture.runningTwo, fixture.staleOne, fixture.failedOne, fixture.unknownOne,
		fixture.stoppedOne, fixture.pendingOne, fixture.unreachable,
	)

	return fixture
}

func TestMonitoringOverviewCountsUseAndAttention(t *testing.T) {
	fixture := newMonitoringFixture(t)
	overview := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, fixture.main.user, 200, http.MethodGet,
		"/monitoring/overview?scopeId="+fixture.group.String()+"&limit=50", nil,
	)

	if overview.Scope.ID != fixture.group || overview.Incomplete {
		t.Fatalf("scope %+v incomplete %v", overview.Scope, overview.Incomplete)
	}

	counts := overview.Counts

	if counts.Total != 8 || counts.Running != 3 || counts.Stopped != 1 || counts.Failed != 1 ||
		counts.Pending != 1 || counts.Unreachable != 1 || counts.Unknown != 1 || counts.Managed != 0 ||
		counts.Transitional != 0 {
		t.Fatalf("health counts: %+v", counts)
	}

	if counts.Fresh != 3 || counts.Stale != 2 || counts.NeverMeasured != 3 {
		t.Fatalf("usage counts: %+v", counts)
	}

	sums := map[string]struct {
		value                *int64
		known, unknown, want int64
	}{
		"cpu":      {overview.Usage.CPU.Value, int64(overview.Usage.CPU.Known), int64(overview.Usage.CPU.Unknown), 307},
		"memory":   {overview.Usage.Memory.Value, int64(overview.Usage.Memory.Known), int64(overview.Usage.Memory.Unknown), 1070},
		"disk":     {overview.Usage.Disk.Value, int64(overview.Usage.Disk.Known), int64(overview.Usage.Disk.Unknown), 37},
		"received": {overview.Usage.Received.Value, int64(overview.Usage.Received.Known), int64(overview.Usage.Received.Unknown), 6},
		"sent":     {overview.Usage.Sent.Value, int64(overview.Usage.Sent.Known), int64(overview.Usage.Sent.Unknown), 9},
	}

	for name, expected := range sums {
		if expected.value == nil || *expected.value != expected.want {
			t.Errorf("%s = %v, want %d", name, expected.value, expected.want)
		}

		if expected.known+expected.unknown != 8 {
			t.Errorf("%s known %d unknown %d", name, expected.known, expected.unknown)
		}
	}

	if overview.Usage.CPU.Known != 3 || overview.Usage.CPU.Unknown != 5 ||
		overview.Usage.Memory.Known != 2 || overview.Usage.Memory.Unknown != 6 ||
		overview.Usage.Disk.Known != 3 || overview.Usage.Received.Known != 2 ||
		overview.Usage.CPU.Aggregation != generated.MonitoringAggregationSum {
		t.Fatalf("measure details: %+v", overview.Usage)
	}

	wantOrder := []string{
		"Failed One", "Unreachable One", "Unknown One", "Stale One", "Pending One", "Running One", "Running Two",
		"Stopped One",
	}
	if len(overview.Members) != len(wantOrder) {
		t.Fatalf("members: %+v", overview.Members)
	}

	for index, name := range wantOrder {
		if overview.Members[index].Name != name {
			t.Errorf("member %d is %q, want %q", index, overview.Members[index].Name, name)
		}
	}

	wantConcerns := []string{"failed", "unreachable", "unknown", "stale", "pending"}

	if len(overview.Attention) != len(wantConcerns) {
		t.Fatalf("attention: %+v", overview.Attention)
	}

	for index, code := range wantConcerns {
		if string(overview.Attention[index].Code) != code {
			t.Errorf("attention %d is %q, want %q", index, overview.Attention[index].Code, code)
		}
	}

	if overview.Attention[0].Severity != generated.Critical || overview.Attention[3].Severity != generated.Warning {
		t.Errorf("severities: %+v", overview.Attention)
	}

	for _, member := range overview.Members {
		switch member.InstanceID {
		case fixture.staleOne, fixture.unreachable:
			if member.Usage.Fresh || member.Usage.MeasuredAt == nil {
				t.Errorf("%s should be stale: %+v", member.Name, member.Usage)
			}
		case fixture.runningTwo:
			if !member.Usage.Fresh || member.Usage.MemoryBytes != nil || member.Usage.ReceivedBytesPerSecond != nil ||
				len(member.Usage.Unknown) != 2 || member.Usage.DiskBytes == nil || *member.Usage.DiskBytes != 20 {
				t.Errorf("unknown metrics: %+v", member.Usage)
			}
		case fixture.unknownOne:
			if member.Usage.MeasuredAt != nil || member.Usage.Fresh || len(member.Usage.Unknown) != 4 {
				t.Errorf("unmeasured instance: %+v", member.Usage)
			}
		}
	}

	filtered := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, fixture.main.user, 200, http.MethodGet,
		"/monitoring/overview?scopeId="+fixture.group.String()+"&label=region%3Dasia", nil,
	)

	if filtered.Counts.Total != 1 || len(filtered.Members) != 1 || filtered.Members[0].Name != "Running One" {
		t.Fatalf("label filter: %+v", filtered)
	}

	byApplication := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, fixture.main.user, 200, http.MethodGet,
		"/monitoring/overview?applicationId="+fixture.application.String(), nil,
	)

	if byApplication.Counts.Total != 5 || byApplication.Counts.Running != 3 {
		t.Fatalf("application filter: %+v", byApplication.Counts)
	}

	empty := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, fixture.main.user, 200, http.MethodGet,
		"/monitoring/overview?provider=missing", nil,
	)

	if empty.Counts.Total != 0 || empty.Usage.CPU.Value != nil || empty.Usage.CPU.Unknown != 0 ||
		empty.Incomplete || len(empty.Members) != 0 || len(empty.Attention) != 0 {
		t.Fatalf("empty overview: %+v", empty)
	}

	first := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, fixture.main.user, 200, http.MethodGet,
		"/monitoring/overview?scopeId="+fixture.group.String()+"&limit=3", nil,
	)

	if len(first.Members) != 3 || first.NextCursor == nil || first.Members[0].Name != "Failed One" {
		t.Fatalf("first page: %+v", first)
	}

	second := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, fixture.main.user, 200, http.MethodGet,
		"/monitoring/overview?scopeId="+fixture.group.String()+"&limit=3&cursor="+*first.NextCursor, nil,
	)

	if len(second.Members) != 3 || second.Members[0].Name != "Stale One" || second.Members[2].Name != "Running One" {
		t.Fatalf("second page: %+v", second.Members)
	}

	if second.Counts.Total != first.Counts.Total || second.Counts.Total != 8 {
		t.Errorf("summary changed between pages: %+v and %+v", first.Counts, second.Counts)
	}
}

func TestMonitoringOverviewRespectsPermissionsAndIsolation(t *testing.T) {
	fixture := newMonitoringFixture(t)
	limited := limitedUser(t, fixture.world, fixture.main, "limited", fixture.application)

	overview := expectAs[generated.MonitoringOverview](
		t, fixture.world, fixture.main, limited, 200, http.MethodGet, "/monitoring/overview", nil,
	)

	if overview.Counts.Total != 5 || !overview.Incomplete {
		t.Fatalf("limited overview: total %d incomplete %v", overview.Counts.Total, overview.Incomplete)
	}

	if overview.Counts.Running != 3 || overview.Counts.Failed != 1 || overview.Counts.Unknown != 1 ||
		overview.Counts.Stopped != 0 || overview.Counts.Unreachable != 0 || overview.Counts.Pending != 0 {
		t.Fatalf("limited health counts: %+v", overview.Counts)
	}

	if overview.Counts.Fresh != 3 || overview.Counts.Stale != 1 || overview.Counts.NeverMeasured != 1 {
		t.Fatalf("limited usage counts: %+v", overview.Counts)
	}

	if overview.Usage.CPU.Value == nil || *overview.Usage.CPU.Value != 307 || overview.Usage.CPU.Unknown != 2 {
		t.Fatalf("limited sums: %+v", overview.Usage.CPU)
	}

	for _, member := range overview.Members {
		if member.ApplicationID != fixture.application {
			t.Fatalf("limited member outside the grant: %+v", member)
		}
	}

	refused := expectAs[generated.ErrorBody](
		t, fixture.world, fixture.main, limited, 404, http.MethodGet,
		"/monitoring/overview?scopeId="+fixture.group.String(), nil,
	)

	if refused.Error.Code != "not_found" {
		t.Fatalf("hidden group scope: %+v", refused.Error)
	}

	stranger := fixture.world.tenant(t, "stranger")
	crossStatus, crossContent := transmit(t, http.MethodGet,
		fixture.world.url+"/api/v1/workspaces/"+fixture.main.id.String()+"/monitoring/overview", nil,
		http.Header{"Test-User": {stranger.user.String()}})

	if crossStatus != http.StatusNotFound || codeOf(t, crossContent) != "not_found" {
		t.Fatalf("cross-workspace overview: %d %s", crossStatus, crossContent)
	}

	content := sendAs(t, fixture.world, fixture.main, fixture.main.user, 400, http.MethodGet,
		"/monitoring/overview?label=broken", nil)

	var invalid generated.ErrorBody

	if err := json.Unmarshal(content, &invalid); err != nil || invalid.Error.Code != "invalid_request" {
		t.Fatalf("invalid label: %s", content)
	}
}

type queryCounter struct {
	count atomic.Int64
}

func (counter *queryCounter) TraceQueryStart(
	ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData,
) context.Context {
	counter.count.Add(1)

	return ctx
}

func (counter *queryCounter) TraceQueryEnd(_ context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {}

func TestMonitoringOverviewQueriesDoNotScaleWithMembers(t *testing.T) {
	address := databasetest.Address(t)
	configuration, err := pgxpool.ParseConfig(address)

	if err != nil {
		t.Fatal(err)
	}

	counter := &queryCounter{}
	configuration.ConnConfig.Tracer = counter

	pool, err := pgxpool.NewWithConfig(t.Context(), configuration)

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	world := buildWorldOn(t, pool, false)
	main := world.main
	node := main.enrol(t, "fleet", 1<<30)
	const members = 300

	identifiers := make([]uuid.UUID, 0, members)

	for index := range members {
		identifier := seedInstance(t, world, main, main.application, main.env, instanceSpec{
			name: "member", agent: &node.id, state: "running", ordinal: index,
		})
		identifiers = append(identifiers, identifier)
	}

	group := seedGroup(t, world, main, "fleet", identifiers...)
	counter.count.Store(0)

	overview := expectAs[generated.MonitoringOverview](
		t, world, main, main.user, 200, http.MethodGet,
		"/monitoring/overview?scopeId="+group.String()+"&limit=5", nil,
	)

	queries := counter.count.Load()

	if overview.Counts.Total != members || len(overview.Members) != 5 {
		t.Fatalf("overview of %d members: total %d, page %d", members, overview.Counts.Total, len(overview.Members))
	}

	if overview.Counts.Fresh != 0 || overview.Counts.NeverMeasured != members || overview.Usage.CPU.Value != nil {
		t.Fatalf("unmeasured group: %+v", overview)
	}

	if queries > 10 {
		t.Errorf("%d queries for a page of %d members", queries, members)
	}
}
