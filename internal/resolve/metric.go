package resolve

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vontask/runtime/internal/release"
)

const (
	minInterval = 10
	maxInterval = 3600

	maxUnit   = 32
	maxLabels = 10

	// maxLabel is the longest label value that can be selected.
	maxLabel = 200
)

func checkMetricRules(workload release.Workload) []string {
	metrics := workload.Metrics

	if metrics == nil {
		return nil
	}

	var problems []string

	report := func(reason string) {
		problems = append(problems, "metrics."+reason)
	}

	position := slices.IndexFunc(workload.Ports, func(port release.Port) bool { return port.Name == metrics.Port })

	if metrics.Port == "" || position < 0 {
		report("port must name one of the workload's ports")
	} else if workload.Ports[position].Protocol == "udp" {
		report("port must name a tcp port")
	}

	if metrics.Path != "" && !validMetricPath(metrics.Path) {
		report("path must be a valid path that begins with a slash and contains no variables")
	}

	if seconds := metrics.IntervalSeconds; seconds != 0 && (seconds < minInterval || seconds > maxInterval) {
		report(fmt.Sprintf("intervalSeconds must be between %d and %d", minInterval, maxInterval))
	}

	if count := len(metrics.Values); count == 0 || count > release.MetricLimit {
		report(fmt.Sprintf("values must have between 1 and %d metrics", release.MetricLimit))
	}

	for _, name := range slices.Sorted(maps.Keys(metrics.Values)) {
		checkMetricFields(name, metrics.Values[name], report)
	}

	return problems
}

func checkMetricFields(name string, metric release.Metric, report func(reason string)) {
	if !release.ValidMetric(name) {
		report("values need names of up to 100 letters, digits, underscores, and colons that do not begin with a digit")

		return
	}

	prefix := "values." + name + "."

	if metric.Series != "" && !release.ValidMetric(metric.Series) {
		report(prefix + "series is not a valid series name")
	}

	if metric.Kind != "" && metric.Kind != release.KindGauge && metric.Kind != release.KindCounter {
		report(prefix + "kind must be gauge or counter")
	}

	if utf8.RuneCountInString(metric.Unit) > maxUnit || !plainText(metric.Unit) {
		report(fmt.Sprintf("%sunit must be plain text of at most %d characters", prefix, maxUnit))
	}

	if len(metric.Labels) > maxLabels {
		report(fmt.Sprintf("%slabels must have at most %d items", prefix, maxLabels))
	}

	for _, label := range slices.Sorted(maps.Keys(metric.Labels)) {
		if !release.ValidMetric(label) || strings.Contains(label, ":") {
			report(prefix + "labels need valid label names")
		}

		if value := metric.Labels[label]; utf8.RuneCountInString(value) > maxLabel || !plainText(value) {
			report(fmt.Sprintf("%slabels need plain values of at most %d characters", prefix, maxLabel))
		}
	}
}

func validMetricPath(path string) bool {
	_, err := url.ParseRequestURI(path)

	return err == nil && strings.HasPrefix(path, "/") && !strings.Contains(path, "#") && plainText(path)
}

// plainText refuses variables too, because the declaration is stored and shown as it was written.
func plainText(text string) bool {
	return !hasControlCharacter(text) && len(Scan([]byte(text))) == 0
}
