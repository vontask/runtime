package dispatch

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type pluginMetrics struct {
	calls    *prometheus.CounterVec
	duration *prometheus.HistogramVec
	loaded   prometheus.Gauge
}

func newPluginMetrics(registry prometheus.Registerer) *pluginMetrics {
	metrics := &pluginMetrics{
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "runtime_extension_calls_total", Help: "Plugin backend invocations by kind and outcome.",
		}, []string{"kind", "outcome"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "runtime_extension_call_duration_seconds", Help: "Plugin backend invocation duration by kind.",
			Buckets: prometheus.DefBuckets,
		}, []string{"kind"}),
		loaded: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "runtime_extension_modules_loaded", Help: "Plugin backend modules loaded on this server.",
		}),
	}

	if registry != nil {
		registry.MustRegister(metrics.calls, metrics.duration, metrics.loaded)
	}

	return metrics
}

func (metrics *pluginMetrics) observe(kind, outcome string, elapsed time.Duration) {
	if metrics == nil {
		return
	}

	metrics.calls.WithLabelValues(kind, outcome).Inc()
	metrics.duration.WithLabelValues(kind).Observe(elapsed.Seconds())
}

func (metrics *pluginMetrics) setLoaded(count int) {
	if metrics == nil {
		return
	}

	metrics.loaded.Set(float64(count))
}
