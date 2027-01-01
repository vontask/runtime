package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

func TestAgentSuppliesPanelValues(t *testing.T) {
	r := newRig(t)

	r.start()

	const text = "${runtime.panel.uuid} ${runtime.panel.port} ${runtime.panel.memory} ${runtime.panel.cpu} ${runtime.panel.location}|"

	push := func(id, server, content string, memory int64, container int) string {
		t.Helper()

		source := r.release(id, id, content)
		source.Manifest.Format = release.FormatPanel
		source.Manifest.Workload.Ports = []release.Port{{Name: "other", Container: 80}, {Name: "primary", Container: container}}
		source.Manifest.Workload.Resources = release.Resources{MemoryBytes: memory}

		var err error

		if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
			t.Fatal(err)
		}

		r.push(protocol.Operation{ID: id, Kind: protocol.KindDeploy, Running: true, Release: source, ServerUUID: server})
		succeed(t, r.result(id))

		return r.live("i1", "app.yml")
	}

	// Without a chosen UUID the application sees that of its instance, and zero means that there is no limit.
	if got := push("o1", "", text, 0, 25565); got != "i1 25565 0 0 |" {
		t.Errorf("first = %q", got)
	}

	// Another port, limit, and identity arrive with the next deployment.
	if got := push("o2", "original", text+" ", 512<<20, 25566); got != "original 25566 512 0 | " {
		t.Errorf("second = %q", got)
	}
}

func TestTimezoneOfMachine(t *testing.T) {
	t.Setenv("TZ", "")

	root := t.TempDir()

	if got := detectTimezone(root); got != "UTC" {
		t.Errorf("without any: %s", got)
	}

	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o750); err != nil {
		t.Fatal(err)
	}

	for content, want := range map[string]string{"Europe/Berlin\n": "Europe/Berlin", "../../secret": "UTC", "Local": "UTC"} {
		if err := os.WriteFile(filepath.Join(root, "etc", "timezone"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		if got := detectTimezone(root); got != want {
			t.Errorf("%q: %s", content, got)
		}
	}

	t.Setenv("TZ", ":Asia/Tokyo")

	if got := detectTimezone(root); got != "Asia/Tokyo" {
		t.Errorf("environment: %s", got)
	}
}

func TestPanelSetsItsOwnVariables(t *testing.T) {
	egg := panelEgg{}
	workload := release.Workload{Environment: resolve.PanelEnvironment()}

	if err := egg.checkSupplied(workload); err != nil {
		t.Errorf("the usual values: %v", err)
	}

	if err := egg.admits(release.Manifest{Workload: workload}); err != nil {
		t.Errorf("the usual values: %v", err)
	}

	if fitted := egg.fit(workload, nil); len(fitted.Environment) != 0 {
		t.Errorf("sent to the panel: %v", fitted.Environment)
	}

	workload.Environment["SERVER_MEMORY"] = "1"

	if err := egg.checkSupplied(workload); !errors.Is(err, ErrWorkload) || !strings.Contains(err.Error(), "SERVER_MEMORY") {
		t.Errorf("another value: %v", err)
	}

	ports := []release.Port{{Name: "web"}, {Name: "admin"}}
	told := release.Workload{Ports: ports, Environment: map[string]string{"SERVER_PORT": "${runtime.panel.port}"}}

	if !learnsPort(told, "web") || learnsPort(told, "admin") {
		t.Error("only the primary port is told")
	}
}
