package mcp_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vontask/runtime/internal/client"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/mcp"
	"github.com/vontask/runtime/internal/protocol"
)

const (
	someScope = "33333333-3333-3333-3333-333333333333"
	someApp   = "44444444-4444-4444-4444-444444444444"
	someEnv   = "55555555-5555-5555-5555-555555555555"
)

func TestReadMonitoringPreservesFlagsAndBounds(t *testing.T) {
	var query url.Values
	var path string

	content, failed := ask(t, "read_monitoring", object{
		"workspace": someSpace, "scope": someScope, "application": someApp, "environment": someEnv,
		"provider": "docker", "label": "region=asia", "limit": 5000, "cursor": "next-page",
	}, func(request *http.Request) any {
		path = request.URL.Path
		query = request.URL.Query()

		return object{
			"scope":       object{"id": someScope, "kind": "group", "name": "Operations", "path": "operations"},
			"generatedAt": "2026-12-31T00:00:00Z", "incomplete": true, "retentionSeconds": 86400,
			"freshnessDeadlineSeconds": 90,
			"counts": object{
				"total": 2, "running": 1, "failed": 1, "fresh": 1, "stale": 1, "neverMeasured": 0,
			},
			"usage": object{
				"cpu":    object{"aggregation": "sum", "known": 1, "unknown": 1, "value": 120},
				"memory": object{"aggregation": "sum", "known": 0, "unknown": 2},
			},
			"attention": []object{{
				"instanceId": someInstance, "name": "Broken", "severity": "critical", "code": "failed",
				"message": "The instance failed.",
			}},
			"members": []object{{
				"instanceId": someInstance, "name": "Stale", "health": "running",
				"usage": object{
					"fresh": false, "measuredAt": "2026-12-30T23:58:00Z", "source": "docker",
					"unknown": []string{"memory", "disk"}, "cpuMillis": 120,
				},
			}},
			"nextCursor": "next-page",
		}
	})

	if failed {
		t.Fatalf("read_monitoring: %v", content)
	}

	if path != "/workspaces/"+someSpace+"/monitoring/overview" {
		t.Fatalf("path: %s", path)
	}

	for name, want := range map[string]string{
		"scopeId": someScope, "applicationId": someApp, "environmentId": someEnv, "provider": "docker",
		"label": "region=asia", "limit": "100", "cursor": "next-page",
	} {
		if got := query.Get(name); got != want {
			t.Errorf("query %s = %q, want %q", name, got, want)
		}
	}

	record := content["record"].(object)

	if record["incomplete"] != true || record["nextCursor"] != "next-page" {
		t.Fatalf("overview flags: %v", record)
	}

	if next := field(content, "nextStep"); !strings.Contains(next, "nextCursor") {
		t.Fatalf("next step: %q", next)
	}

	usage := record["usage"].(object)

	if _, present := usage["memory"].(object)["value"]; present {
		t.Fatalf("unknown sum carried a value: %v", usage["memory"])
	}

	memberUsage := record["members"].([]any)[0].(object)["usage"].(object)

	if memberUsage["fresh"] != false {
		t.Fatalf("stale measurement was marked fresh: %v", memberUsage)
	}

	if _, present := memberUsage["memoryBytes"]; present {
		t.Fatalf("unknown value was fabricated: %v", memberUsage)
	}

	if unknown := memberUsage["unknown"].([]any); !slices.Contains(unknown, "memory") {
		t.Fatalf("unknown metrics: %v", unknown)
	}

	if attention := record["attention"].([]any); len(attention) != 1 {
		t.Fatalf("attention: %v", attention)
	}
}

func TestReadUsageForwardsRangeAndCutsPoints(t *testing.T) {
	var query url.Values
	var path string

	current := object{
		"fresh": false, "measuredAt": "2026-12-30T23:58:00Z", "unknown": []string{"cpu", "memory"},
		"diskBytes": 20,
	}
	points := make([]object, 205)

	for index := range points {
		points[index] = object{"fresh": true, "unknown": []string{}, "cpuMillis": index}
	}

	content, failed := ask(t, "read_usage", object{
		"workspace": someSpace, "instance": someInstance, "from": "2026-12-31T00:00:00Z",
		"to": "2026-12-31T01:00:00Z", "bucket": "15m", "aggregate": "max",
	}, func(request *http.Request) any {
		path = request.URL.Path
		query = request.URL.Query()

		return object{
			"current": current, "points": points, "from": "2026-12-31T00:00:00Z", "to": "2026-12-31T01:00:00Z",
			"bucketSeconds": 900, "aggregation": "max", "retentionSeconds": 86400,
			"freshnessDeadlineSeconds": 90,
		}
	})

	if failed {
		t.Fatalf("read_usage: %v", content)
	}

	if path != "/workspaces/"+someSpace+"/instances/"+someInstance+"/usage" {
		t.Fatalf("path: %s", path)
	}

	for name, want := range map[string]string{
		"bucket": "15m", "aggregate": "max", "from": "2026-12-31T00:00:00Z", "to": "2026-12-31T01:00:00Z",
	} {
		if got := query.Get(name); got != want {
			t.Errorf("query %s = %q, want %q", name, got, want)
		}
	}

	record := content["record"].(object)

	if record["bucketSeconds"] != float64(900) || record["aggregation"] != "max" ||
		record["retentionSeconds"] != float64(86400) {
		t.Fatalf("resolved range: %v", record)
	}

	gotCurrent := record["current"].(object)

	if gotCurrent["fresh"] != false {
		t.Fatalf("stale current was marked fresh: %v", gotCurrent)
	}

	if _, present := gotCurrent["cpuMillis"]; present {
		t.Fatalf("unknown value was fabricated: %v", gotCurrent)
	}

	gotPoints := record["points"].([]any)

	if len(gotPoints) != 201 || !strings.Contains(gotPoints[200].(string), "5 items omitted") {
		t.Fatalf("bounded points: %d %v", len(gotPoints), gotPoints[len(gotPoints)-1])
	}
}

func TestReadUsageRejectsInvalidRangeBeforeCallingServer(t *testing.T) {
	calls := 0
	handler := func(*http.Request) any {
		calls++

		return object{}
	}

	for _, arguments := range []object{
		{"instance": someInstance, "from": "yesterday"},
		{"instance": someInstance, "bucket": "2m"},
		{"instance": someInstance, "aggregate": "median"},
	} {
		content, failed := ask(t, "read_usage", arguments, handler)

		if !failed || field(content, "error", "code") != "usage" {
			t.Fatalf("%v: %v", arguments, content)
		}
	}

	if calls != 0 {
		t.Fatalf("invalid input reached the server %d times", calls)
	}
}

func TestSampleUsageReturnsBoundedFreshAndStaleEvents(t *testing.T) {
	stream := "id: 2026-12-31T00:00:00Z\nevent: usage\n" +
		"data: {\"fresh\":true,\"unknown\":[\"disk\"],\"cpuMillis\":120,\"measuredAt\":\"2026-12-31T00:00:00Z\"}\n\n" +
		"event: usage.reset\ndata: {\"at\":\"2026-12-31T00:01:00Z\",\"reason\":\"Ahead\"}\n\n" +
		"id: 2026-12-31T00:01:00Z\nevent: usage\n" +
		"data: {\"fresh\":false,\"unknown\":[\"memory\",\"network\"],\"cpuMillis\":240," +
		"\"measuredAt\":\"2026-12-31T00:01:00Z\"}\n\n"

	var header http.Header
	var path string

	started := time.Now()
	content, failed := askStream(t, "sample_usage", object{
		"workspace": someSpace, "instance": someInstance, "after": "2026-12-30T23:00:00Z", "waitSeconds": 1,
	}, stream, 5*time.Second, func(request *http.Request) {
		header = request.Header.Clone()
		path = request.URL.Path
	})
	elapsed := time.Since(started)

	if failed {
		t.Fatalf("sample_usage: %v", content)
	}

	if elapsed < 800*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("bounded wait took %s", elapsed)
	}

	if path != "/workspaces/"+someSpace+"/instances/"+someInstance+"/usage/stream" {
		t.Fatalf("path: %s", path)
	}

	if got := header.Get("Last-Event-ID"); got != "2026-12-30T23:00:00Z" {
		t.Fatalf("Last-Event-ID: %q", got)
	}

	record := content["record"].(object)

	if record["waitSeconds"] != float64(1) || record["lastEventId"] != "2026-12-31T00:01:00Z" ||
		record["truncated"] != false {
		t.Fatalf("sample record: %v", record)
	}

	if events := record["events"].([]any); len(events) != 3 {
		t.Fatalf("events: %v", events)
	}

	usage := record["usage"].(object)

	if usage["fresh"] != false || usage["measuredAt"] != "2026-12-31T00:01:00Z" {
		t.Fatalf("stale latest usage: %v", usage)
	}

	if _, present := usage["memoryBytes"]; present {
		t.Fatalf("unknown value was fabricated: %v", usage)
	}

	if unknown := usage["unknown"].([]any); !slices.Contains(unknown, "memory") {
		t.Fatalf("unknown metrics: %v", unknown)
	}

	if next := field(content, "nextStep"); !strings.Contains(next, "after") {
		t.Fatalf("next step: %q", next)
	}
}

func TestSampleUsageReportsForbiddenEndAndBoundsEvents(t *testing.T) {
	ended := "event: usage\n" +
		"data: {\"fresh\":true,\"unknown\":[],\"cpuMillis\":120}\n\n" +
		"event: end\ndata: {\"code\":\"forbidden\",\"message\":\"No longer allowed.\"}\n\n"

	content, failed := askStream(t, "sample_usage", object{
		"instance": someInstance, "waitSeconds": 30,
	}, ended, time.Second, nil)

	if !failed || field(content, "error", "code") != "forbidden" ||
		!strings.Contains(field(content, "error", "nextStep"), "Do not try another route") {
		t.Fatalf("end event: %v", content)
	}

	var stream strings.Builder

	for index := range 55 {
		stream.WriteString("id: 2026-12-31T00:00:00Z\nevent: usage\ndata: {\"fresh\":true,\"unknown\":[],")
		stream.WriteString("\"cpuMillis\":")
		stream.WriteString(strings.Repeat("1", 1+index%3))
		stream.WriteString("}\n\n")
	}

	content, failed = askStream(t, "sample_usage", object{
		"instance": someInstance, "waitSeconds": 5,
	}, stream.String(), time.Second, nil)

	if failed {
		t.Fatalf("event limit: %v", content)
	}

	record := content["record"].(object)

	if len(record["events"].([]any)) != 50 || record["truncated"] != true {
		t.Fatalf("bounded events: %d truncated=%v", len(record["events"].([]any)), record["truncated"])
	}
}

// askStream calls one tool against a server that answers with a server-sent event stream.
func askStream(
	t *testing.T,
	name string,
	arguments object,
	stream string,
	delay time.Duration,
	inspect func(*http.Request),
) (object, bool) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if inspect != nil {
			inspect(request)
		}

		writer.Header().Set("Content-Type", "text/event-stream")
		writer.WriteHeader(http.StatusOK)

		if flusher, ok := writer.(http.Flusher); ok {
			flusher.Flush()
		}

		_, _ = io.WriteString(writer, stream)

		if flusher, ok := writer.(http.Flusher); ok {
			flusher.Flush()
		}

		select {
		case <-request.Context().Done():
		case <-time.After(delay):
		}
	}))

	defer server.Close()

	api, err := client.NewClient(server.URL)

	if err != nil {
		t.Fatal(err)
	}

	near, far := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(t.Context())

	defer cancel()

	if _, err := mcp.New(api, mcp.Options{Workspace: someSpace}).Connect(ctx, far, nil); err != nil {
		t.Fatal(err)
	}

	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, near, nil)

	if err != nil {
		t.Fatal(err)
	}

	defer session.Close()

	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: arguments})

	if err != nil {
		t.Fatal(err)
	}

	var content object

	if err := json.Unmarshal([]byte(result.Content[0].(*sdk.TextContent).Text), &content); err != nil {
		t.Fatal(err)
	}

	return content, result.IsError
}

func quantity(value int64) *int64 {
	return &value
}

func refusedByEither(t *testing.T, session *session, name string, arguments object, codes ...string) object {
	t.Helper()

	content, failed := session.invoke(name, arguments)

	if !failed || !slices.Contains(codes, field(content, "error", "code")) {
		t.Fatalf("%s: want one of %v, got %v", name, codes, content)
	}

	return content
}

func TestMonitoringToolsUseCallerPermissionsAndKeepUnknowns(t *testing.T) {
	h := newHarness(t)
	node := h.enrol()
	admin := h.connect(h.token(h.root, "agent-admin", "admin"))

	admin.release("one")

	listed := admin.call("find", object{"kind": "instance"})["items"].([]any)

	if len(listed) != 1 {
		t.Fatalf("instances: %v", listed)
	}

	instance := field(listed[0].(object), "id")
	node.measure(t.Context(), protocol.Usage{
		InstanceID: instance, Source: "docker", Age: 1000, CPUMillis: quantity(120), MemoryBytes: quantity(2048),
	})

	history := admin.call("read_usage", object{
		"instance": instance, "bucket": "15m", "aggregate": "max",
	})
	record := history["record"].(object)
	current := record["current"].(object)

	if current["fresh"] != true || current["cpuMillis"] != float64(120) ||
		record["bucketSeconds"] != float64(900) || record["aggregation"] != "max" ||
		record["freshnessDeadlineSeconds"] != float64(90) {
		t.Fatalf("usage: %v", record)
	}

	if _, present := current["diskBytes"]; present {
		t.Fatalf("unmeasured disk was fabricated: %v", current)
	}

	if unknown := current["unknown"].([]any); !slices.Contains(unknown, "disk") {
		t.Fatalf("unknown metrics: %v", unknown)
	}

	overview := admin.call("read_monitoring", object{
		"workspace": "main", "scope": "app", "application": "app", "environment": "live", "provider": "docker",
	})
	summary := overview["record"].(object)

	if summary["incomplete"] != false || summary["counts"].(object)["total"] != float64(1) ||
		summary["counts"].(object)["fresh"] != float64(1) {
		t.Fatalf("overview: %v", summary)
	}

	if value := summary["usage"].(object)["cpu"].(object)["value"]; value != float64(120) {
		t.Fatalf("cpu sum: %v", summary["usage"])
	}

	if len(overview["notice"].(string)) == 0 {
		t.Fatalf("overview is missing its data notice: %v", overview)
	}

	// Make the stored point old enough to be stale without changing its unknown values.
	_, err := h.control.Pool.Exec(t.Context(), `UPDATE usage_points
		SET measured_at = measured_at - interval '100 seconds' WHERE subject_id = $1`,
		uuid.MustParse(instance))

	if err != nil {
		t.Fatal(err)
	}

	stale := admin.call("read_usage", object{"instance": instance})
	staleCurrent := stale["record"].(object)["current"].(object)

	if staleCurrent["fresh"] != false || staleCurrent["measuredAt"] == nil ||
		staleCurrent["cpuMillis"] != float64(120) {
		t.Fatalf("stale current: %v", staleCurrent)
	}

	if _, present := staleCurrent["diskBytes"]; present {
		t.Fatalf("stale measurement fabricated disk: %v", staleCurrent)
	}

	overview = admin.call("read_monitoring", object{"workspace": "main"})
	summary = overview["record"].(object)

	if summary["counts"].(object)["stale"] != float64(1) || summary["counts"].(object)["fresh"] != float64(0) {
		t.Fatalf("stale counts: %v", summary["counts"])
	}

	if value, present := summary["usage"].(object)["cpu"].(object)["value"]; present {
		t.Fatalf("stale value entered the sum: %v", value)
	}

	// Add a second application instance that the viewer's grant does not cover.
	hidden := create[generated.Scope](t, h.root, h.prefix+"/scopes",
		object{"parentId": h.space.RootScopeID, "kind": "application", "slug": "hidden", "name": "Hidden"})
	hiddenID := uuid.New()

	_, err = h.control.Pool.Exec(t.Context(), `INSERT INTO targets
		(id, workspace_id, application_id, environment_id, replicas, provider)
		VALUES ($1, $2, $3, $4, 1, 'docker')
		ON CONFLICT (workspace_id, application_id, environment_id) DO NOTHING`,
		uuid.New(), h.space.ID, hidden.ID, h.live.ID)

	if err != nil {
		t.Fatal(err)
	}

	_, err = h.control.Pool.Exec(t.Context(), `INSERT INTO instances
		(id, workspace_id, application_id, environment_id, ordinal, name, provider, labels)
		VALUES ($1, $2, $3, $4, 1, 'Hidden One', 'docker', '{}')`,
		hiddenID, h.space.ID, hidden.ID, h.live.ID)

	if err != nil {
		t.Fatal(err)
	}

	adminOverview := admin.call("read_monitoring", object{"workspace": "main"})["record"].(object)

	if adminOverview["incomplete"] != false || adminOverview["counts"].(object)["total"] != float64(2) {
		t.Fatalf("admin overview: %v", adminOverview)
	}

	created := create[generated.TokenCreated](t, h.root, h.prefix+"/tokens", object{"name": "viewer"})
	grant := create[generated.Grant](t, h.root, h.prefix+"/grants", object{
		"subjectId": created.Token.ID, "subjectKind": "token", "role": "viewer", "scopeId": h.app.ID,
	})
	viewer := h.connect(created.Value)

	viewerOverview := viewer.call("read_monitoring", object{"workspace": "main"})["record"].(object)

	if viewerOverview["incomplete"] != true || viewerOverview["counts"].(object)["total"] != float64(1) {
		t.Fatalf("hidden member overview: %v", viewerOverview)
	}

	for _, member := range viewerOverview["members"].([]any) {
		if member.(object)["name"] == "Hidden One" || member.(object)["instanceId"] == hiddenID.String() {
			t.Fatalf("hidden member was exposed: %v", member)
		}
	}

	viewer.call("read_usage", object{"instance": instance})
	refusedByEither(t, viewer, "read_usage", object{"instance": hiddenID.String()}, "not_found", "forbidden")
	refusedByEither(t, viewer, "sample_usage", object{
		"instance": hiddenID.String(), "waitSeconds": 1,
	}, "not_found", "forbidden")

	// Withdraw the grant while a bounded live sample is open. The server ends the stream
	// on its next permission check, and the tool reports its end code as a refusal.
	sampled := make(chan struct {
		content object
		failed  bool
		err     error
	}, 1)

	go func() {
		result, callErr := viewer.client.CallTool(t.Context(), &sdk.CallToolParams{
			Name: "sample_usage", Arguments: object{"instance": instance, "waitSeconds": 15},
		})

		if callErr != nil {
			sampled <- struct {
				content object
				failed  bool
				err     error
			}{err: callErr}

			return
		}

		var content object

		decodeErr := json.Unmarshal([]byte(result.Content[0].(*sdk.TextContent).Text), &content)

		sampled <- struct {
			content object
			failed  bool
			err     error
		}{content: content, failed: result.IsError, err: decodeErr}
	}()

	time.Sleep(1500 * time.Millisecond)

	controltest.Expect[any](t, h.root, http.StatusNoContent, http.MethodDelete,
		h.prefix+"/grants/"+grant.ID.String(), nil)

	select {
	case got := <-sampled:
		if got.err != nil || !got.failed ||
			!slices.Contains([]string{"forbidden", "not_found"}, field(got.content, "error", "code")) {
			t.Fatalf("withdrawn sample: %v %v", got.content, got.err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the withdrawn usage sample did not end")
	}

	refusedByEither(t, viewer, "read_monitoring", object{"workspace": "main"}, "forbidden", "not_found")
	refusedByEither(t, viewer, "read_usage", object{"instance": instance}, "forbidden", "not_found")
}
