package metrics_test

import (
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/metrics"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/telemetry"
)

// reserve returns an address that was free a moment ago.
func reserve(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	defer listener.Close()

	return listener.Addr().String()
}

func scrape(t *testing.T, source prometheus.Gatherer) string {
	t.Helper()

	address := reserve(t)
	stop, err := telemetry.Serve(address, source, slog.New(slog.DiscardHandler))

	if err != nil {
		t.Fatal(err)
	}

	defer stop()

	response, err := http.Get("http://" + address + "/metrics")

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("scrape: %d %v", response.StatusCode, err)
	}

	return string(content)
}

func TestInventoryCountsWithoutNames(t *testing.T) {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "canary-tenant")

	for _, name := range []string{"canary-one", "canary-two"} {
		controltest.Expect[any](t, root, 201, "POST", prefix+"/webhooks", map[string]any{
			"name": name, "url": "https://1.1.1.1/", "enabled": false,
		})
	}

	registry := prometheus.NewRegistry()

	registry.MustRegister(metrics.NewInventory(control.Pool, slog.New(slog.DiscardHandler)))

	content := scrape(t, registry)

	for _, line := range []string{
		`runtime_webhooks{state="disabled"} 2`, `runtime_agents{state="online"} 0`, "runtime_unplaced_instances 0",
		"runtime_inventory_up 1", `runtime_operations{state="queued"} 0`,
	} {
		if !strings.Contains(content, line+"\n") {
			t.Errorf("the metrics lack %q:\n%s", line, content)
		}
	}

	if strings.Contains(content, "canary") || strings.Contains(content, workspace.ID.String()) {
		t.Errorf("the metrics name a tenant:\n%s", content)
	}
}

func TestInventoryFailureIsVisible(t *testing.T) {
	pool := databasetest.Open(t)

	if _, err := pool.Exec(t.Context(), "ALTER TABLE webhooks RENAME TO misplaced"); err != nil {
		t.Fatal(err)
	}

	registry := prometheus.NewRegistry()

	registry.MustRegister(metrics.NewInventory(pool, slog.New(slog.DiscardHandler)))

	content := scrape(t, registry)

	if !strings.Contains(content, "runtime_inventory_up 0\n") || strings.Contains(content, "runtime_agents") {
		t.Errorf("a failed reading must not look like an empty installation:\n%s", content)
	}
}

func TestRequestLabelsAreBounded(t *testing.T) {
	registry := prometheus.NewRegistry()
	requests := metrics.NewRequests(registry)

	for range 3 {
		requests.Record("GET", "GET /api/v1/workspaces/{workspaceId}", 200, 0)
	}

	requests.Record("CANARY", "", 404, 0)

	content := scrape(t, registry)

	for _, line := range []string{
		`runtime_http_requests_total{method="GET",route="/api/v1/workspaces/{workspaceId}",status="2xx"} 3`,
		`runtime_http_requests_total{method="other",route="none",status="4xx"} 1`,
	} {
		if !strings.Contains(content, line+"\n") {
			t.Errorf("the metrics lack %q:\n%s", line, content)
		}
	}

	if strings.Contains(content, "CANARY") {
		t.Error("a caller chose a label")
	}

	if problems, err := testutil.GatherAndLint(registry); err != nil || len(problems) != 0 {
		t.Errorf("got %v and %v", problems, err)
	}
}

func TestServerCountsRoutesAndKeepsMetricsPrivate(t *testing.T) {
	configured, err := settings.Load(func(string) string { return "" })

	if err == nil || configured.Metrics != "" {
		t.Errorf("metrics are served on %q by default", configured.Metrics)
	}

	started := controltest.Start(t)
	root := started.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	controltest.Expect[any](t, root, 200, "GET", prefix, nil)

	content := scrape(t, started.Server.Metrics())

	if !strings.Contains(content, `route="/api/v1/workspaces/{workspaceId}",status="2xx"}`) {
		t.Errorf("the route is missing:\n%s", content)
	}

	if strings.Contains(content, prefix) {
		t.Error("a path with an identifier became a label")
	}

	response, err := http.Get(started.URL + "/metrics")

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusNotFound {
		t.Errorf("the public listener answers /metrics with %d", response.StatusCode)
	}
}
