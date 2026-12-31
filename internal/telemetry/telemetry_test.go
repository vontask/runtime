package telemetry_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/telemetry"
)

type record struct {
	Level   string `json:"level"`
	Address string `json:"address"`
}

func serve(t *testing.T, address string) (record, func()) {
	t.Helper()

	var output bytes.Buffer

	stop, err := telemetry.Serve(address, telemetry.NewRegistry(), slog.New(slog.NewJSONHandler(&output, nil)))

	if err != nil {
		t.Fatal(err)
	}

	var announced record

	// The announcement is written before Serve returns, and nothing else logs until a request fails.
	if err := json.Unmarshal(output.Bytes(), &announced); err != nil {
		stop()

		t.Fatal(err)
	}

	return announced, stop
}

func get(t *testing.T, address string) (int, string) {
	t.Helper()

	client := &http.Client{Timeout: 5 * time.Second}

	response, err := client.Get("http://" + address)

	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = response.Body.Close() }()

	body, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	return response.StatusCode, string(body)
}

func TestServeAnswersOnlyMetricsUntilStopped(t *testing.T) {
	announced, stop := serve(t, "127.0.0.1:0")

	status, body := get(t, announced.Address+"/metrics")

	if status != http.StatusOK || !strings.Contains(body, "runtime_build_info{version=") {
		t.Errorf("GET /metrics returned %d without the build information", status)
	}

	if status, _ := get(t, announced.Address+"/"); status != http.StatusNotFound {
		t.Errorf("GET / returned %d, want 404", status)
	}

	if announced.Level != "INFO" {
		t.Errorf("a loopback address was announced at %s, want INFO", announced.Level)
	}

	stop()

	if connection, err := net.DialTimeout("tcp", announced.Address, time.Second); err == nil {
		_ = connection.Close()

		t.Error("the listener still accepts connections after it was stopped")
	}
}

func TestServeWarnsWhenOtherMachinesCanReachIt(t *testing.T) {
	announced, stop := serve(t, "0.0.0.0:0")

	stop()

	if announced.Level != "WARN" {
		t.Errorf("a public address was announced at %s, want WARN", announced.Level)
	}
}

func TestServeReportsAnAddressInUse(t *testing.T) {
	announced, stop := serve(t, "127.0.0.1:0")

	defer stop()

	second, err := telemetry.Serve(announced.Address, telemetry.NewRegistry(), slog.New(slog.DiscardHandler))

	if err == nil {
		second()

		t.Fatal("a second listener started on an address in use")
	}
}
