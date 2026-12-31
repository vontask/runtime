package fleet_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
)

func TestInstanceUsageHistoryRangeAggregationAndUnknowns(t *testing.T) {
	world := newWorld(t)
	main := world.main
	base := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	world.clock.mutex.Lock()
	world.clock.now = base
	world.clock.mutex.Unlock()
	node := main.enrol(t, "node", 1<<30)
	instance := seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "history", agent: &node.id, state: "running", ordinal: 1,
	})
	path := "/instances/" + instance.String() + "/usage"

	for _, point := range []struct {
		after time.Duration
		cpu   int64
		mem   int64
		disk  *int64
		recv  *int64
		sent  *int64
	}{
		{0, 10, 100, nil, nil, nil},
		{5 * time.Minute, 20, 200, amount(50), amount(10), amount(20)},
		{10 * time.Minute, 30, 300, amount(70), amount(30), amount(40)},
		{20 * time.Minute, 40, 400, amount(90), amount(50), amount(60)},
	} {
		world.clock.mutex.Lock()
		world.clock.now = base.Add(point.after)
		world.clock.mutex.Unlock()

		usage := protocol.Usage{
			InstanceID: instance.String(), Source: "docker", CPUMillis: amount(point.cpu),
			MemoryBytes: amount(point.mem), DiskBytes: point.disk, ReceivedRate: point.recv, SentRate: point.sent,
		}

		if status, content := node.measure(t, usage); status != 200 {
			t.Fatalf("measure: %d %s", status, content)
		}
	}

	history := call[generated.UsageHistory](t, main, 200, http.MethodGet, path, nil)

	if len(history.Points) != 4 || history.BucketSeconds != 300 ||
		history.Aggregation != generated.UsageAggregationLast || history.RetentionSeconds != 86400 ||
		history.FreshnessDeadlineSeconds != 90 {
		t.Fatalf("default history metadata: %+v", history)
	}

	for index, want := range []int64{10, 20, 30, 40} {
		if history.Points[index].CPUMillis == nil || *history.Points[index].CPUMillis != want {
			t.Errorf("point %d cpu: %+v", index, history.Points[index].CPUMillis)
		}
	}

	if !history.From.Equal(base.Add(20*time.Minute-24*time.Hour)) || !history.To.Equal(base.Add(20*time.Minute)) {
		t.Errorf("range: %s to %s", history.From, history.To)
	}

	if history.Current.CPUMillis == nil || *history.Current.CPUMillis != 40 || !history.Current.Fresh {
		t.Errorf("current: %+v", history.Current)
	}

	values := url.Values{
		"from":   {base.Add(5 * time.Minute).Format(time.RFC3339)},
		"to":     {base.Add(15 * time.Minute).Format(time.RFC3339)},
		"bucket": {"15m"}, "aggregate": {"avg"},
	}

	average := call[generated.UsageHistory](t, main, 200, http.MethodGet, path+"?"+values.Encode(), nil)

	if len(average.Points) != 1 || average.BucketSeconds != 900 ||
		average.Aggregation != generated.UsageAggregationAverage {
		t.Fatalf("average history: %+v", average)
	}

	point := average.Points[0]
	if *point.CPUMillis != 25 || *point.MemoryBytes != 250 || *point.DiskBytes != 60 ||
		*point.ReceivedBytesPerSecond != 20 || *point.SentBytesPerSecond != 30 ||
		!point.MeasuredAt.Equal(base.Add(10*time.Minute)) {
		t.Fatalf("average point: %+v", point)
	}

	values = url.Values{
		"from":   {base.Format(time.RFC3339)},
		"to":     {base.Add(14 * time.Minute).Format(time.RFC3339)},
		"bucket": {"15m"}, "aggregate": {"max"},
	}

	maximum := call[generated.UsageHistory](t, main, 200, http.MethodGet, path+"?"+values.Encode(), nil)

	if len(maximum.Points) != 1 || *maximum.Points[0].CPUMillis != 30 || *maximum.Points[0].DiskBytes != 70 ||
		*maximum.Points[0].ReceivedBytesPerSecond != 30 || *maximum.Points[0].SentBytesPerSecond != 40 {
		t.Fatalf("maximum point: %+v", maximum.Points)
	}

	values = url.Values{
		"from":   {base.Format(time.RFC3339)},
		"to":     {base.Add(14 * time.Minute).Format(time.RFC3339)},
		"bucket": {"15m"}, "aggregate": {"avg"},
	}

	average = call[generated.UsageHistory](t, main, 200, http.MethodGet, path+"?"+values.Encode(), nil)
	point = average.Points[0]

	if *point.CPUMillis != 20 || *point.MemoryBytes != 200 || *point.DiskBytes != 60 ||
		*point.ReceivedBytesPerSecond != 20 || *point.SentBytesPerSecond != 30 {
		t.Fatalf("unknown samples skewed the average: %+v", point)
	}

	values = url.Values{
		"from": {base.Add(10 * time.Minute).Format(time.RFC3339)},
		"to":   {base.Add(5 * time.Minute).Format(time.RFC3339)},
	}

	if _, content := main.send(t, http.MethodGet, path+"?"+values.Encode(), nil); codeOf(t, content) != "invalid_request" {
		t.Fatalf("empty range: %s", content)
	}

	world.clock.advance(100 * time.Second)
	node.report(t)
	stale := call[generated.UsageHistory](t, main, 200, http.MethodGet, path, nil)

	if stale.Current.Fresh || stale.Current.CPUMillis == nil || *stale.Current.CPUMillis != 40 {
		t.Fatalf("stale current: %+v", stale.Current)
	}

	world.clock.advance(25 * time.Hour)
	expired := call[generated.UsageHistory](t, main, 200, http.MethodGet, path, nil)

	if len(expired.Points) != 0 || expired.Current.MeasuredAt != nil || len(expired.Current.Unknown) != 4 {
		t.Fatalf("expired history: %+v", expired)
	}

	if err := world.handler.PruneUsage(t.Context()); err != nil {
		t.Fatal(err)
	}

	if left := query[int](t, world, "SELECT count(*)::int FROM usage_points"); left != 0 {
		t.Fatalf("%d points remain", left)
	}
}

type streamEvent struct {
	id    string
	event string
	data  []byte
}

func openUsageStream(
	t *testing.T,
	world *world,
	tenant *tenant,
	user uuid.UUID,
	instance uuid.UUID,
	last string,
) (context.CancelFunc, <-chan streamEvent, *http.Response) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	address := world.url + "/api/v1/workspaces/" + tenant.id.String() + "/instances/" + instance.String() +
		"/usage/stream"

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)

	if err != nil {
		cancel()
		t.Fatal(err)
	}

	request.Header.Set("Test-User", user.String())

	if last != "" {
		request.Header.Set("Last-Event-ID", last)
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		cancel()
		t.Fatal(err)
	}

	events := make(chan streamEvent, 32)

	go func() {
		defer close(events)
		defer response.Body.Close()

		scanner := bufio.NewScanner(response.Body)
		var item streamEvent
		var data []string

		for scanner.Scan() {
			line := scanner.Text()

			if line == "" {
				if item.event != "" || len(data) > 0 {
					item.data = []byte(strings.Join(data, "\n"))
					events <- item
				}

				item = streamEvent{}
				data = nil

				continue
			}

			if strings.HasPrefix(line, ":") {
				continue
			}

			name, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")

			switch name {
			case "id":
				item.id = value
			case "event":
				item.event = value
			case "data":
				data = append(data, value)
			}
		}
	}()

	return cancel, events, response
}

func nextStreamEvent(t *testing.T, events <-chan streamEvent, limit time.Duration) streamEvent {
	t.Helper()

	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("the stream closed")
		}

		return event
	case <-time.After(limit):
		t.Fatal("the stream sent nothing in time")

		return streamEvent{}
	}
}

func expectNoStreamEvent(t *testing.T, events <-chan streamEvent, wait time.Duration) {
	t.Helper()

	select {
	case event, ok := <-events:
		if ok {
			t.Fatalf("received an unexpected %s event: %s", event.event, event.data)
		}
	case <-time.After(wait):
	}
}

func TestInstanceUsageStreamSendsAgesAndResumes(t *testing.T) {
	world := newWorld(t)
	main := world.main
	base := time.Date(2026, 12, 31, 1, 0, 0, 0, time.UTC)
	world.clock.mutex.Lock()
	world.clock.now = base
	world.clock.mutex.Unlock()
	node := main.enrol(t, "node", 1<<30)
	instance := seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "live", agent: &node.id, state: "running", ordinal: 1,
	})

	if status, content := node.measure(t, protocol.Usage{
		InstanceID: instance.String(), Source: "docker", CPUMillis: amount(120), MemoryBytes: amount(2048),
	}); status != 200 {
		t.Fatalf("measure: %d %s", status, content)
	}

	cancel, events, response := openUsageStream(t, world, main, main.user, instance, "")
	defer cancel()
	defer response.Body.Close()

	if response.StatusCode != 200 || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream response: %d %s", response.StatusCode, response.Header.Get("Content-Type"))
	}

	first := nextStreamEvent(t, events, 3*time.Second)

	if first.event != "usage" || first.id == "" {
		t.Fatalf("first event: %+v", first)
	}

	var usage generated.Usage

	if err := json.Unmarshal(first.data, &usage); err != nil {
		t.Fatal(err)
	}

	if !usage.Fresh || usage.CPUMillis == nil || *usage.CPUMillis != 120 || usage.MemoryBytes == nil ||
		*usage.MemoryBytes != 2048 || usage.DiskBytes != nil {
		t.Fatalf("first usage: %+v", usage)
	}

	cancel()

	invalidRequest, err := http.NewRequest(http.MethodGet, world.url+"/api/v1/workspaces/"+
		main.id.String()+"/instances/"+instance.String()+"/usage/stream", nil)

	if err != nil {
		t.Fatal(err)
	}

	invalidRequest.Header.Set("Test-User", main.user.String())
	invalidRequest.Header.Set("Last-Event-ID", "not-a-time")

	invalidResponse, err := http.DefaultClient.Do(invalidRequest)

	if err != nil {
		t.Fatal(err)
	}

	invalidResponse.Body.Close()

	if invalidResponse.StatusCode != 400 {
		t.Fatalf("invalid cursor status: %d", invalidResponse.StatusCode)
	}

	resetCancel, resetEvents, resetResponse := openUsageStream(
		t, world, main, main.user, instance, base.Add(-25*time.Hour).Format(time.RFC3339Nano),
	)
	defer resetCancel()
	defer resetResponse.Body.Close()

	resetNotice := nextStreamEvent(t, resetEvents, 3*time.Second)

	if resetNotice.event != "usage.reset" {
		t.Fatalf("reset notice: %+v", resetNotice)
	}

	resetUsage := nextStreamEvent(t, resetEvents, 3*time.Second)

	if resetUsage.event != "usage" || resetUsage.id != first.id {
		t.Fatalf("usage after reset: %+v", resetUsage)
	}

	resumeCancel, resumeEvents, resumeResponse := openUsageStream(
		t, world, main, main.user, instance, first.id,
	)
	defer resumeCancel()
	defer resumeResponse.Body.Close()

	expectNoStreamEvent(t, resumeEvents, 800*time.Millisecond)

	world.clock.advance(30 * time.Second)

	if status, content := node.measure(t, protocol.Usage{
		InstanceID: instance.String(), Source: "docker", CPUMillis: amount(240), MemoryBytes: amount(4096),
	}); status != 200 {
		t.Fatalf("measure: %d %s", status, content)
	}

	second := nextStreamEvent(t, resumeEvents, 4*time.Second)

	if second.event != "usage" || second.id == "" || second.id == first.id {
		t.Fatalf("second event: %+v", second)
	}

	if err := json.Unmarshal(second.data, &usage); err != nil {
		t.Fatal(err)
	}

	if !usage.Fresh || *usage.CPUMillis != 240 || *usage.MemoryBytes != 4096 {
		t.Fatalf("second usage: %+v", usage)
	}

	world.clock.advance(100 * time.Second)
	node.report(t)

	stale := nextStreamEvent(t, resumeEvents, 5*time.Second)

	if stale.event != "usage" || stale.id != second.id {
		t.Fatalf("stale event: %+v", stale)
	}

	if err := json.Unmarshal(stale.data, &usage); err != nil {
		t.Fatal(err)
	}

	if usage.Fresh || usage.MeasuredAt == nil || *usage.CPUMillis != 240 {
		t.Fatalf("stale usage: %+v", usage)
	}
}

func TestInstanceUsageStreamChecksPermissionsAndEnds(t *testing.T) {
	world := newWorld(t)
	main := world.main
	world.clock.mutex.Lock()
	world.clock.now = world.clock.now.Truncate(time.Second)
	world.clock.mutex.Unlock()
	node := main.enrol(t, "node", 1<<30)
	instance := seedInstance(t, world, main, main.application, main.env, instanceSpec{
		name: "guarded", agent: &node.id, state: "running", ordinal: 1,
	})
	node.measure(t, protocol.Usage{InstanceID: instance.String(), Source: "docker", CPUMillis: amount(5)})

	viewer := limitedUser(t, world, main, "viewer", main.application)
	cancel, events, response := openUsageStream(t, world, main, viewer, instance, "")
	defer cancel()
	defer response.Body.Close()

	first := nextStreamEvent(t, events, 3*time.Second)

	if first.event != "usage" {
		t.Fatalf("first event: %+v", first)
	}

	world.exec(t, "DELETE FROM grants WHERE user_id = $1", viewer)

	ended := nextStreamEvent(t, events, 8*time.Second)

	if ended.event != "end" {
		t.Fatalf("expected an end event, got %+v", ended)
	}

	var reason generated.SessionEnd

	if err := json.Unmarshal(ended.data, &reason); err != nil {
		t.Fatal(err)
	}

	if reason.Code != "not_found" && reason.Code != "forbidden" {
		t.Fatalf("end reason: %+v", reason)
	}

	stranger := world.tenant(t, "stranger")
	address := world.url + "/api/v1/workspaces/" + main.id.String() + "/instances/" + instance.String() +
		"/usage/stream"

	status, content := transmit(t, http.MethodGet, address, nil, http.Header{
		"Test-User": {stranger.user.String()},
	})

	if status != http.StatusNotFound {
		t.Fatalf("stranger stream status %d: %s", status, content)
	}

	if codeOf(t, content) != "not_found" {
		t.Fatalf("stranger error: %s", content)
	}
}
