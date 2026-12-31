// Package telemetry serves Prometheus metrics for the server and the agent.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/vontask/runtime/internal/build"
)

const farewell = 5 * time.Second

// NewRegistry returns a registry with what every Runtime process reports about itself.
func NewRegistry() *prometheus.Registry {
	registry := prometheus.NewRegistry()

	information := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "runtime_build_info",
		Help:        "Always 1. The label holds the version.",
		ConstLabels: prometheus.Labels{"version": build.Version()},
	})

	information.Set(1)

	registry.MustRegister(
		information,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	return registry
}

// Serve answers GET /metrics on an address of its own, to anybody who can reach it. The returned function stops it.
func Serve(address string, source prometheus.Gatherer, logger *slog.Logger) (func(), error) {
	listener, err := net.Listen("tcp", address)

	if err != nil {
		return nil, fmt.Errorf("listen for metrics: %w", err)
	}

	if bound, able := listener.Addr().(*net.TCPAddr); able && !bound.IP.IsLoopback() {
		logger.Warn("Metrics are served without authentication beyond this machine.", "address", bound.String())
	} else {
		logger.Info("Metrics are served.", "address", listener.Addr().String())
	}

	router := http.NewServeMux()

	router.Handle("GET /metrics", promhttp.HandlerFor(source, promhttp.HandlerOpts{
		// One failed collector must not hide the others.
		ErrorHandling:       promhttp.ContinueOnError,
		ErrorLog:            slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		MaxRequestsInFlight: 4,
	}))

	server := &http.Server{
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}

	served := make(chan struct{})

	go func() {
		defer close(served)

		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			logger.Error("Serving metrics failed.", "error", err)
		}
	}()

	return func() {
		limited, cancel := context.WithTimeout(context.Background(), farewell)

		defer cancel()

		if server.Shutdown(limited) != nil {
			_ = server.Close()
		}

		<-served
	}, nil
}
