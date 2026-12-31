package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

func TestOnlyDeclaredSeriesAreRead(t *testing.T) {
	var crowd strings.Builder
	for index := range seriesLimit + 1 {
		fmt.Fprintf(&crowd, "crowd{user=\"%d\"} 1\n", index)
	}
	content := `# HELP players People who are online.
# TYPE players gauge
players{world="a"} 3
players{world="b"} 4
zero 0
nothing NaN
endless +Inf
huge 1e200
broken{a="b" 5
not even close to a metric line
latency_bucket{le="1"} 2
stamped 9 1700000000000
` + crowd.String() + "windows 6\r\nlast{text=\"a } b\\n\"} 8"

	for name, test := range map[string]struct {
		metric  release.Metric
		value   float64
		problem string
	}{
		"selected":       {release.Metric{Series: "players", Labels: map[string]string{"world": "b"}}, 4, ""},
		"added":          {release.Metric{Series: "players", Sum: true}, 7, ""},
		"players":        {release.Metric{}, 0, protocol.ProblemAmbiguous},
		"other label":    {release.Metric{Series: "players", Labels: map[string]string{"world": "c"}}, 0, protocol.ProblemAbsent},
		"zero":           {release.Metric{}, 0, ""},
		"player":         {release.Metric{}, 0, protocol.ProblemAbsent},
		"nothing":        {release.Metric{}, 0, protocol.ProblemRange},
		"endless":        {release.Metric{}, 0, protocol.ProblemRange},
		"huge":           {release.Metric{}, 0, protocol.ProblemRange},
		"broken":         {release.Metric{}, 0, protocol.ProblemMalformed},
		"latency_bucket": {release.Metric{}, 2, ""},
		"stamped":        {release.Metric{}, 9, ""},
		"crowd":          {release.Metric{Sum: true}, 0, protocol.ProblemLarge},
		"windows":        {release.Metric{}, 6, ""},
		"last":           {release.Metric{Labels: map[string]string{"text": "a } b\n"}}, 8, ""},
	} {
		found := selectMetrics([]byte(content), map[string]release.Metric{name: test.metric})[name]
		if found.problem != test.problem || found.value != test.value {
			t.Errorf("%s: got %+v", name, found)
		}
		if (found.stamp != nil) != (name == "stamped") {
			t.Errorf("%s: got the time %v", name, found.stamp)
		}
	}
}

func TestCounterRatesNeverMixProcesses(t *testing.T) {
	origin := moment{elapsed: time.Hour, wall: time.Unix(1_800_000_000, 0)}
	later := func(delay time.Duration) moment {
		return moment{elapsed: origin.elapsed + delay, wall: origin.wall.Add(delay)}
	}
	described := protocol.Metric{Name: "logins", Kind: release.KindCounter}

	first := figure{}.advance(described, selection{value: 100}, "a", origin)
	if first.metric.Rate != nil || *first.metric.Value != 100 {
		t.Fatalf("one reading has a rate: %+v", first.metric)
	}
	second := first.advance(described, selection{value: 130}, "a", later(10*time.Second))
	if *second.metric.Rate != 3 {
		t.Fatalf("got %v", *second.metric.Rate)
	}

	failed := second.advance(described, selection{problem: protocol.ProblemTimeout}, "", later(20*time.Second))
	if failed.metric.Value != nil || failed.metric.Rate != nil || failed.metric.Problem != protocol.ProblemTimeout {
		t.Fatalf("got %+v", failed.metric)
	}
	if after := failed.advance(described, selection{value: 190}, "a", later(30*time.Second)); *after.metric.Rate != 3 {
		t.Fatalf("got %v after a gap", *after.metric.Rate)
	}
	if other := second.advance(described, selection{value: 200}, "b", later(20*time.Second)); other.metric.Rate != nil {
		t.Fatal("two processes share a rate")
	}
	if reset := second.advance(described, selection{value: 5}, "a", later(20*time.Second)); reset.metric.Rate != nil {
		t.Fatal("a counter that fell has a rate")
	}

	stamp := origin.wall.Add(-time.Minute).UnixMilli()
	old := figure{}.advance(described, selection{value: 1, stamp: &stamp}, "a", origin)
	if age := origin.wall.Sub(old.taken.wall); age != time.Minute {
		t.Fatalf("the value is %s old", age)
	}
	ahead := origin.wall.Add(time.Minute).UnixMilli()
	if early := (figure{}).advance(described, selection{value: 1, stamp: &ahead}, "a", origin); early.taken != origin {
		t.Fatal("a value comes from the future")
	}
}

func TestAnswersAreBounded(t *testing.T) {
	var visited atomic.Bool
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/redirect":
			http.Redirect(writer, request, "/secret", http.StatusFound)
		case "/secret":
			visited.Store(true)
		case "/declared":
			writer.Header().Set("Content-Length", fmt.Sprint(answerLimit+1))
		case "/endless":
			for request.Context().Err() == nil {
				if _, err := writer.Write(make([]byte, 64<<10)); err != nil {
					return
				}
			}
		case "/slow":
			_, _ = writer.Write([]byte("a 1\n"))
			_ = http.NewResponseController(writer).Flush()
			<-release
		default:
			_, _ = writer.Write([]byte("a 1\n"))
		}
	}))
	defer server.Close()
	defer close(release)

	scraper := newScraper()
	scraper.client.Timeout = 2 * time.Second
	for path, want := range map[string]string{
		"/redirect": protocol.ProblemStatus, "/declared": protocol.ProblemLarge, "/endless": protocol.ProblemLarge,
		"/slow": protocol.ProblemTimeout, "/": "",
	} {
		if content, problem := scraper.fetch(t.Context(), server.URL+path); problem != want || (problem != "" && content != nil) {
			t.Errorf("%s: got %q", path, problem)
		}
	}
	if visited.Load() {
		t.Error("a redirect was followed")
	}
	if _, problem := scraper.fetch(t.Context(), "http://127.0.0.1:1/"); problem != protocol.ProblemUnreachable {
		t.Errorf("a closed port is %q", problem)
	}
}

func TestReportsCarryApplicationMetrics(t *testing.T) {
	var logins, requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path != "/stats" {
			writer.WriteHeader(http.StatusNotFound)

			return
		}
		fmt.Fprintf(writer, "players 0\nlogins %d\nprivate 5\n", logins.Add(60))
	}))
	defer server.Close()

	r := newRig(t)
	r.engine.address = strings.TrimPrefix(server.URL, "http://")
	r.start()
	declare := func(id string, values map[string]release.Metric) *protocol.Release {
		source := r.native(id, id, func(workload *release.Workload) {
			workload.Ports = []release.Port{{Name: "web", Container: 80, Host: 8080}}
			workload.Metrics = &release.Metrics{Port: "web", Path: "/stats", IntervalSeconds: 10, Values: values}
		})
		source.Manifest.Format = release.FormatMetrics
		var err error
		if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
			t.Fatal(err)
		}

		return source
	}
	succeed(t, r.deploy("op-1", declare("one", map[string]release.Metric{
		"players": {Unit: "players"}, "logins": {Kind: release.KindCounter}, "queue": {},
	})))

	find := func(report protocol.Report, name string) protocol.Metric {
		for _, metric := range report.Metrics {
			if metric.Name == name && metric.InstanceID == "i1" {
				return metric
			}
		}

		return protocol.Metric{}
	}
	report := r.latest(func(report protocol.Report) bool { return find(report, "logins").Rate != nil })
	if players := find(report, "players"); players.Value == nil || *players.Value != 0 || players.Unit != "players" || players.Kind != "gauge" {
		t.Fatalf("got %+v", players)
	}
	if queue := find(report, "queue"); queue.Value != nil || queue.Problem != protocol.ProblemAbsent {
		t.Fatalf("got %+v", queue)
	}
	if rate := *find(report, "logins").Rate; rate <= 0 || rate > 7 {
		t.Fatalf("60 logins in at least 10 seconds are %v per second", rate)
	}
	if len(report.Metrics) != 3 {
		t.Fatalf("got %+v", report.Metrics)
	}

	r.push(protocol.Operation{ID: "op-2", Kind: protocol.KindStop})
	succeed(t, r.result("op-2"))
	r.latest(func(report protocol.Report) bool { return find(report, "players").Problem == protocol.ProblemStopped })

	// Another release declares other metrics without a new container, and one that declares none ends the requests.
	succeed(t, r.deploy("op-3", declare("two", map[string]release.Metric{"private": {}})))
	report = r.latest(func(report protocol.Report) bool { return find(report, "private").Value != nil })
	if len(report.Metrics) != 1 {
		t.Fatalf("got %+v", report.Metrics)
	}
	succeed(t, r.deploy("op-4", r.release("three", "image:3", "three")))
	r.latest(func(report protocol.Report) bool { return len(report.Metrics) == 0 })
	before, limit := requests.Load(), r.clock.Elapsed()+time.Minute
	r.until("a minute has passed", func() bool { return r.clock.Elapsed() > limit })
	if after := requests.Load(); after > before+1 {
		t.Fatalf("%d requests followed", after-before)
	}
}
