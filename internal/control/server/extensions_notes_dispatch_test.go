package server_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
)

func buildMaintenanceNotesBackend(t *testing.T) []byte {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", ".."))

	if err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(t.TempDir(), "plugin.wasm")
	ctx, cancel := contextWithTimeout(t, 2*time.Minute)
	defer cancel()

	command := exec.CommandContext(ctx, "go", "build", "-buildmode=c-shared", "-o", output, ".")
	command.Dir = filepath.Join(root, "examples", "extensions", "maintenance-notes", "backend")
	command.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")

	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build maintenance-notes backend: %v\n%s", err, combined)
	}

	wasm, err := os.ReadFile(output)

	if err != nil {
		t.Fatal(err)
	}

	return wasm
}

func TestMaintenanceNotesDashboardPayloadReachesRealBackend(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	wasm := buildMaintenanceNotesBackend(t)

	manifest := &extension.Manifest{
		API: extension.APIVersion, ID: "examples/maintenance-notes", Name: "Maintenance notes", Version: "1.0.0",
		Kind: extension.KindPlugin, Runtime: ">=1.0.0 <2.0.0",
		Publisher: extension.Publisher{Name: "Vontask Runtime examples"}, Description: "Maintenance notes.",
		Backend: "backend.wasm",
		Requests: &extension.Requests{
			Permissions: []string{"instance.read"}, Storage: &extension.StorageLimit{Bytes: 262144},
		},
		Settings: map[string]extension.Setting{
			"authorName":      {Type: extension.SettingString, Default: "Maintenance"},
			"defaultSeverity": {Type: extension.SettingString, Default: "info"},
		},
	}

	archive := buildExtensionArchive(t, manifest, map[string][]byte{"backend.wasm": wasm})
	extensionInstallOK(t, root, archive, true)

	activation := create[generated.ExtensionActivation](t, root, prefix+"/extensions/activations", object{
		"packageId": "examples/maintenance-notes", "version": "1.0.0",
	})
	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.State != generated.ExtensionActivationStateActive {
		t.Fatalf("activation state = %s", activation.State)
	}

	payload := object{
		"scopeKind": "workspace", "scopeId": workspace.ID.String(),
		"title": "Disk check", "body": "Replace the failing disk.", "severity": "warn",
	}

	created := callPluginBackend(t, root, prefix, activation.ID, object{
		"method": "POST /notes", "params": payload,
	})
	if created["body"] != "Replace the failing disk." || created["title"] != "Disk check" ||
		created["severity"] != "warn" || created["scopeId"] != workspace.ID.String() {
		t.Fatalf("created note = %v", created)
	}

	listed := callPluginBackend(t, root, prefix, activation.ID, object{
		"method": "GET /notes", "params": object{"severity": "warn", "scopeKind": "workspace"},
	})
	if listed["count"] != float64(1) {
		t.Fatalf("listed notes = %v", listed)
	}
}
