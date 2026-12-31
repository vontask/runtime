package fleet_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func real(value float64) *float64 { return &value }

// declare stores a release with metrics and what the server records about them.
func (tenant *tenant) declare(t *testing.T, application uuid.UUID, name string) uuid.UUID {
	t.Helper()
	id := tenant.shape(t, application, name, func(workload *release.Workload) { workload.Resources.MemoryBytes = mebibyte })
	tenant.world.exec(t, `INSERT INTO release_metrics (release_id, name, unit, kind, interval_seconds)
		VALUES ($1, 'players', 'players', 'gauge', 30), ($1, 'logins', '', 'counter', 30)`, id)

	return id
}

func (machine *machine) publish(t *testing.T, metrics ...protocol.Metric) {
	t.Helper()
	machine.sequence++
	report := protocol.Report{
		Sequence: machine.sequence, Build: "test", Platform: "linux", Labels: machine.labels, Metrics: metrics,
		Capacity: release.Resources{MemoryBytes: machine.memory, CPUMillis: 100000}, Providers: machine.providers,
	}
	for _, instance := range machine.instances {
		report.Instances = append(report.Instances, instance)
	}
	if status, content := machine.send(t, http.MethodPost, protocol.PathReports, report); status != 200 {
		t.Fatalf("report: %d %s", status, content)
	}
}

func gauge(instance uuid.UUID, value float64) protocol.Metric {
	return protocol.Metric{InstanceID: instance.String(), Name: "players", Unit: "players", Kind: "gauge", Value: &value}
}

func failure(instance uuid.UUID, problem string) protocol.Metric {
	return protocol.Metric{InstanceID: instance.String(), Name: "players", Unit: "players", Kind: "gauge", Problem: problem}
}

func (tenant *tenant) metric(t *testing.T, instance uuid.UUID, name string) generated.InstanceMetric {
	t.Helper()
	path := "/instances/" + instance.String() + "/metrics"
	for _, metric := range call[generated.InstanceMetricList](t, tenant, 200, http.MethodGet, path, nil).Items {
		if metric.Name == name {
			return metric
		}
	}
	t.Fatalf("there is no metric %s", name)

	return generated.InstanceMetric{}
}

func (tenant *tenant) summary(t *testing.T, name, query string) generated.MetricSummary {
	t.Helper()
	for _, summary := range call[generated.MetricPage](t, tenant, 200, http.MethodGet, "/metrics?"+query, nil).Items {
		if summary.Name == name {
			return summary
		}
	}

	return generated.MetricSummary{}
}

// measuring runs replicas of a release with metrics on one machine.
func (tenant *tenant) measuring(t *testing.T, replicas int) (*machine, []generated.Instance) {
	t.Helper()
	node := tenant.enrol(t, "one", 1<<30)
	tenant.scale(t, replicas, replicas)
	tenant.deploy(t, tenant.declare(t, tenant.application, "a"))
	drain(t, node)

	return node, tenant.instances(t)
}

func TestMetricsAreFreshStaleOrMissing(t *testing.T) {
	world := newWorld(t)
	main := world.main
	node, instances := main.measuring(t, 1)
	id := instances[0].ID

	// The release declares it, so its absence is visible. It is not zero.
	if metric := main.metric(t, id, "players"); metric.State != generated.MetricStateMissing || metric.Value != nil || metric.MeasuredAt != nil {
		t.Fatalf("got %+v", metric)
	}

	before := world.clock.now
	zero := gauge(id, 0)
	zero.Age = 5000
	node.publish(t, zero)
	metric := main.metric(t, id, "players")
	if metric.State != generated.MetricStateFresh || *metric.Value != 0 || !metric.MeasuredAt.Equal(before.Add(-5*time.Second)) {
		t.Fatalf("got %+v", metric)
	}

	// A failed attempt explains itself and keeps the last value, which then becomes stale.
	world.clock.advance(30 * time.Second)
	node.publish(t, failure(id, protocol.ProblemTimeout))
	metric = main.metric(t, id, "players")
	if metric.State != generated.MetricStateFresh || *metric.Value != 0 || *metric.Problem != "timeout" {
		t.Fatalf("got %+v", metric)
	}
	world.clock.advance(61 * time.Second)
	node.publish(t, failure(id, protocol.ProblemTimeout))
	if metric = main.metric(t, id, "players"); metric.State != generated.MetricStateStale || *metric.Value != 0 {
		t.Fatalf("got %+v", metric)
	}

	node.publish(t, gauge(id, 4))
	if metric = main.metric(t, id, "players"); metric.State != generated.MetricStateFresh || metric.Problem != nil {
		t.Fatalf("got %+v", metric)
	}
	// A stopped application has no players, whatever it said a moment ago.
	node.publish(t, failure(id, protocol.ProblemStopped))
	if metric = main.metric(t, id, "players"); metric.State != generated.MetricStateStale {
		t.Fatalf("got %+v", metric)
	}

	node.publish(t, gauge(id, 4))
	world.clock.advance(40 * time.Second)
	if metric = main.metric(t, id, "players"); metric.State != generated.MetricStateStale {
		t.Fatalf("the machine is offline, but its value is %s", metric.State)
	}
}

func TestMetricHistoryIsBounded(t *testing.T) {
	world := newWorld(t)
	node, instances := world.main.measuring(t, 1)
	id := instances[0].ID
	world.clock.mutex.Lock()
	world.clock.now = world.clock.now.Truncate(time.Hour).Add(time.Hour)
	world.clock.mutex.Unlock()

	for minute := range 20 {
		node.publish(t, gauge(id, float64(minute)))
		world.clock.advance(time.Minute)
	}
	if points := *world.main.metric(t, id, "players").Points; len(points) != 4 || points[0].Value != 4 || points[3].Value != 19 {
		t.Fatalf("got %+v", points)
	}

	world.clock.advance(7 * time.Hour)
	node.publish(t)
	if metric := world.main.metric(t, id, "players"); len(*metric.Points) != 0 || *metric.Value != 19 || metric.State != generated.MetricStateStale {
		t.Fatalf("got %+v", metric)
	}
	if err := world.handler.PruneMetrics(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := query[int](t, world, "SELECT count(*)::int FROM instance_metric_points"); left != 0 {
		t.Fatalf("%d points were not pruned", left)
	}
	world.exec(t, "DELETE FROM release_metrics")
	if err := world.handler.PruneMetrics(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := query[int](t, world, "SELECT count(*)::int FROM instance_metrics"); left != 0 {
		t.Fatalf("%d readings that nothing declares were kept", left)
	}
}

func TestMetricsOfOthersAreIgnored(t *testing.T) {
	world := newWorld(t)
	main := world.main
	node, instances := main.measuring(t, 1)
	other := main.enrol(t, "two", 1<<30)
	id := instances[0].ID

	other.publish(t, gauge(id, 1))
	undeclared, renamed := gauge(id, 1), gauge(id, 1)
	undeclared.Name, renamed.Unit = "secrets", "people"
	invalid := gauge(id, 1)
	invalid.InstanceID = "nonsense"
	node.publish(t, undeclared, renamed, invalid, protocol.Metric{InstanceID: id.String(), Name: "players", Unit: "players", Kind: "gauge"})
	if stored := query[int](t, world, "SELECT count(*)::int FROM instance_metrics"); stored != 0 {
		t.Fatalf("%d readings were stored", stored)
	}

	node.publish(t, gauge(id, 1), gauge(id, 2))
	if metric := main.metric(t, id, "players"); *metric.Value != 1 {
		t.Fatalf("got %+v", metric)
	}

	path := "/instances/" + id.String() + "/metrics"
	stranger := world.tenant(t, "stranger")
	stranger.refuse(t, "not_found", http.MethodGet, path, nil)
	stranger.refuse(t, "not_found", http.MethodGet, "/metrics?scopeId="+main.application.String(), nil)
	main.refuse(t, "invalid_request", http.MethodGet, "/metrics/a%00b/instances", nil)
}

func TestMetricsAreSummarisedOverScopes(t *testing.T) {
	world := newWorld(t)
	main := world.main
	node, instances := main.measuring(t, 4)
	first, second, third := instances[0].ID, instances[1].ID, instances[2].ID

	counter := func(id uuid.UUID, value float64, rate *float64) protocol.Metric {
		return protocol.Metric{InstanceID: id.String(), Name: "logins", Kind: "counter", Value: &value, Rate: rate}
	}
	node.publish(t, gauge(third, 1000))
	world.clock.advance(2 * time.Minute)
	node.publish(t, gauge(first, 10), gauge(second, 0), counter(first, 500, real(2)), counter(second, 900, nil))

	players := main.summary(t, "players", "")
	if players.Fresh != 2 || players.Stale != 1 || players.Missing != 1 || players.Covered != 2 {
		t.Fatalf("got %+v", players)
	}
	// Neither the old value nor the missing one takes part.
	if *players.Sum != 10 || *players.Average != 5 || *players.Minimum != 0 || *players.Maximum != 10 {
		t.Fatalf("got %+v", players)
	}
	if logins := main.summary(t, "logins", ""); logins.Fresh != 2 || logins.Covered != 1 || *logins.Sum != 2 || logins.Missing != 2 {
		t.Fatalf("got %+v", logins)
	}
	if other := main.summary(t, "players", "environmentId="+uuid.NewString()); other.Name != "" {
		t.Fatalf("got %+v in another environment", other)
	}

	// One of the instances belongs to a group as well, and an application that the group includes brings all of them.
	group, outer, empty := uuid.New(), uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{group, outer, empty} {
		world.exec(t, `INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
			VALUES ($1, $2, $3, 'group', $4, $4, ARRAY[$3::uuid, $1::uuid])`, id, main.id, main.root, id.String())
	}
	world.exec(t, "INSERT INTO included_instances (workspace_id, group_id, instance_id) VALUES ($1, $2, $3)", main.id, group, first)
	world.exec(t, "INSERT INTO scope_inclusions (workspace_id, group_id, member_id) VALUES ($1, $2, $3), ($1, $2, $4)",
		main.id, outer, group, main.application)
	for scope, fresh := range map[uuid.UUID]int{main.application: 2, group: 1, outer: 2, empty: 0} {
		if found := main.summary(t, "players", "scopeId="+scope.String()); found.Fresh != fresh {
			t.Errorf("got %+v, want %d fresh instances", found, fresh)
		}
	}

	list := call[generated.InstanceMetricPage](t, main, 200, http.MethodGet, "/metrics/players/instances?state=stale", nil)
	if len(list.Items) != 1 || list.Items[0].InstanceID != third || *list.Items[0].Value != 1000 {
		t.Fatalf("got %+v", list.Items)
	}

	seen := 0
	for _, path := range []string{"/metrics?limit=1", "/metrics/players/instances?limit=3"} {
		cursor := ""
		for {
			page := call[struct {
				Items      []object
				NextCursor *string
			}](t, main, 200, http.MethodGet, path+cursor, nil)
			seen += len(page.Items)
			if page.NextCursor == nil {
				break
			}
			cursor = "&cursor=" + *page.NextCursor
		}
	}
	if seen != 6 {
		t.Fatalf("the pages have %d items, want 2 metrics and 4 instances", seen)
	}
}

func TestMetricsRespectAccessToInstances(t *testing.T) {
	world := newWorld(t)
	main := world.main
	node, instances := main.measuring(t, 2)
	node.publish(t, gauge(instances[0].ID, 1), gauge(instances[1].ID, 2))

	guest := *main
	guest.user = uuid.New()
	world.exec(t, "INSERT INTO users (id, email, name, password_hash) VALUES ($1, 'guest@example.com', 'Guest', '')", guest.user)
	world.exec(t, "INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)", main.id, guest.user)
	guest.refuse(t, "not_found", http.MethodGet, "/metrics", nil)
	world.exec(t, `INSERT INTO instance_grants (id, workspace_id, user_id, role, instance_id)
		VALUES (gen_random_uuid(), $1, $2, 'viewer', $3)`, main.id, guest.user, instances[0].ID)

	page := call[generated.MetricPage](t, &guest, 200, http.MethodGet, "/metrics?scopeId="+main.application.String(), nil)
	if len(page.Items) != 2 || *page.Items[1].Sum != 1 || !page.Incomplete {
		t.Fatalf("got %+v", page)
	}
	whole := call[generated.MetricPage](t, main, 200, http.MethodGet, "/metrics?scopeId="+main.application.String(), nil)
	if *whole.Items[1].Sum != 3 || whole.Incomplete {
		t.Fatalf("got %+v", whole)
	}
	list := call[generated.InstanceMetricPage](t, &guest, 200, http.MethodGet, "/metrics/players/instances", nil)
	if len(list.Items) != 1 || list.Items[0].InstanceID != instances[0].ID {
		t.Fatalf("got %+v", list.Items)
	}
	guest.refuse(t, "not_found", http.MethodGet, "/instances/"+instances[1].ID.String()+"/metrics", nil)
}
