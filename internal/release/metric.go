package release

import (
	"cmp"
	"regexp"
	"time"
)

// FormatMetrics adds the application's own metrics, which an agent that does not know them must refuse instead of
// leaving out.
// Format 6 is reserved for file patterns.
const FormatMetrics = 7

// MetricLimit is the most metrics one workload may declare.
const MetricLimit = 20

const (
	// KindGauge is a value that can rise and fall. It applies to a metric that names no kind.
	KindGauge = "gauge"

	// KindCounter is a total that only rises until the application starts again.
	KindCounter = "counter"
)

const (
	metricPath = "/metrics"

	metricInterval = 30
)

var metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]{0,99}$`)

// Metrics declares numbers that the application publishes about itself in the Prometheus text format.
type Metrics struct {
	// Port names a TCP port of the workload.
	Port string `json:"port"`

	// Path is /metrics when it is empty.
	Path string `json:"path,omitempty"`

	// IntervalSeconds is 30 when it is zero.
	IntervalSeconds int `json:"intervalSeconds,omitempty"`

	// Values holds every metric that is read, by the name it is shown under. Everything else is ignored.
	Values map[string]Metric `json:"values"`
}

// Metric is one number. The application publishes it as one series, or as several that are added together.
type Metric struct {
	// Series is the name that the application uses. Empty means the metric's own name.
	Series string `json:"series,omitempty"`

	// Labels selects the series that have all of these values.
	Labels map[string]string `json:"labels,omitempty"`

	// Unit is shown beside the value. Runtime never converts it.
	Unit string `json:"unit,omitempty"`

	// Kind is KindGauge or KindCounter. Empty means KindGauge.
	Kind string `json:"kind,omitempty"`

	// Sum adds every selected series. Without it, more than one is a problem.
	Sum bool `json:"sum,omitempty"`
}

// ValidMetric accepts the names that Prometheus calls valid without quotes, up to 100 characters.
func ValidMetric(name string) bool {
	return metricName.MatchString(name)
}

// UsesMetrics reports whether the workload needs FormatMetrics.
func (workload Workload) UsesMetrics() bool {
	return workload.Metrics != nil
}

// Location returns the path with its default.
func (metrics Metrics) Location() string {
	return cmp.Or(metrics.Path, metricPath)
}

// Interval returns the time between two readings with its default.
func (metrics Metrics) Interval() time.Duration {
	return time.Duration(cmp.Or(metrics.IntervalSeconds, metricInterval)) * time.Second
}

// Variety returns the kind with its default.
func (metric Metric) Variety() string {
	return cmp.Or(metric.Kind, KindGauge)
}

// Origin returns the name of the series that the metric called name is read from.
func (metric Metric) Origin(name string) string {
	return cmp.Or(metric.Series, name)
}
