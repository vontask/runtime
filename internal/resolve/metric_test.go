package resolve

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

const exposed = `{"image":"a","ports":[{"name":"web","container":80},{"name":"game","container":90,"protocol":"udp"}],"metrics":%s}`

func TestMetricsNeedTheirOwnFormat(t *testing.T) {
	declared := `{"port":"web","values":{"players":{"series":"app_players","labels":{"world":"a"},"unit":"players"},"logins":{"kind":"counter"}}}`
	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer("group", workload(fmt.Sprintf(exposed, declared))),
		// A narrower layer changes one metric and removes another.
		layer("app", workload(`{"metrics":{"intervalSeconds":60,"values":{"players":{"sum":true},"logins":null}}}`)),
	}})
	if len(violations) > 0 {
		t.Fatalf("got %+v", violations)
	}
	metrics := result.Manifest.Workload.Metrics
	if result.Manifest.Format != release.FormatMetrics || len(metrics.Values) != 1 || metrics.Interval().Seconds() != 60 {
		t.Fatalf("got format %d and %+v", result.Manifest.Format, metrics)
	}
	players := metrics.Values["players"]
	if players.Origin("players") != "app_players" || !players.Sum || players.Variety() != "gauge" || metrics.Location() != "/metrics" {
		t.Fatalf("got %+v", players)
	}
}

func TestInvalidMetricsAreRefused(t *testing.T) {
	var many []string
	for index := range release.MetricLimit + 1 {
		many = append(many, fmt.Sprintf(`"m%d":{}`, index))
	}

	for name, declared := range map[string]string{
		"no port":         `{"values":{"a":{}}}`,
		"unknown port":    `{"port":"other","values":{"a":{}}}`,
		"udp port":        `{"port":"game","values":{"a":{}}}`,
		"address as path": `{"port":"web","path":"http://example.com/","values":{"a":{}}}`,
		"variable path":   `{"port":"web","path":"/${token}","values":{"a":{}}}`,
		"short interval":  `{"port":"web","intervalSeconds":9,"values":{"a":{}}}`,
		"long interval":   `{"port":"web","intervalSeconds":3601,"values":{"a":{}}}`,
		"no metrics":      `{"port":"web"}`,
		"many metrics":    `{"port":"web","values":{` + strings.Join(many, ",") + `}}`,
		"metric name":     `{"port":"web","values":{"a-b":{}}}`,
		"series name":     `{"port":"web","values":{"a":{"series":"1a"}}}`,
		"kind":            `{"port":"web","values":{"a":{"kind":"histogram"}}}`,
		"unit":            `{"port":"web","values":{"a":{"unit":"` + strings.Repeat("a", 33) + `"}}}`,
		"variable label":  `{"port":"web","values":{"a":{"labels":{"b":"${token}"}}}}`,
		"label name":      `{"port":"web","values":{"a":{"labels":{"b:c":"d"}}}}`,
		"unknown field":   `{"port":"web","values":{"a":{"scale":2}}}`,
	} {
		_, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("app", workload(fmt.Sprintf(exposed, declared)))}})
		if len(violations) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
