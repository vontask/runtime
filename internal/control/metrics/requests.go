// Package metrics counts what the control plane does. No label holds a name, an identifier, or anything else that a
// tenant or a caller chooses.
package metrics

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Requests counts HTTP requests by route.
type Requests struct {
	total *prometheus.CounterVec

	duration *prometheus.HistogramVec
}

func NewRequests(registry prometheus.Registerer) *Requests {
	requests := &Requests{
		total: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "runtime_http_requests_total",
			Help: "Finished HTTP requests by method, route, and class of status, such as 2xx.",
		}, []string{"method", "route", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "runtime_http_request_duration_seconds",
			Help:    "Duration of HTTP requests by route. Event streams and long polls wait on purpose.",
			Buckets: []float64{0.005, 0.025, 0.1, 0.25, 1, 2.5, 10, 30},
		}, []string{"route"}),
	}

	registry.MustRegister(requests.total, requests.duration)

	return requests
}

// Record expects the pattern that the router matched. Methods and paths outside the contract share one label each.
func (requests *Requests) Record(method string, pattern string, status int, duration time.Duration) {
	_, route, found := strings.Cut(pattern, " ")

	if !found {
		route = pattern
	}

	if route == "" {
		route = "none"
	}

	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		method = "other"
	}

	// A handler that writes nothing answers with 200.
	if status == 0 {
		status = http.StatusOK
	}

	requests.total.WithLabelValues(method, route, strconv.Itoa(status/100)+"xx").Inc()
	requests.duration.WithLabelValues(route).Observe(duration.Seconds())
}
