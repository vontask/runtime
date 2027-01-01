package panelimports_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/release"
)

const originalUUID = "11111111-2222-3333-4444-555555555555"

// alter serves the fake panel with changed attributes of its servers.
func alter(t *testing.T, fake *fakePanel, change func(attributes map[string]any)) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/application/servers" {
			fake.serve(w, r)

			return
		}

		recorder := httptest.NewRecorder()
		fake.serve(recorder, r)

		var document map[string]any

		if err := json.Unmarshal(recorder.Body.Bytes(), &document); err != nil {
			t.Error(err)
		}

		for _, item := range document["data"].([]any) {
			change(item.(map[string]any)["attributes"].(map[string]any))
		}

		fake.reply(w, document)
	}))
	t.Cleanup(server.Close)

	return server.URL
}

type importer struct {
	control     *controltest.Control
	root        *controltest.Caller
	workspace   generated.Workspace
	environment generated.Environment
	prefix      string
	connection  uuid.UUID
}

func newImporter(t *testing.T, address string) *importer {
	t.Helper()

	control := controltest.Start(t, allowLoopback)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	environment := controltest.Expect[generated.Environment](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/environments", object{"slug": "live", "name": "Live"})
	connection := controltest.Expect[generated.PanelConnection](t, root, http.StatusCreated, http.MethodPost,
		prefix+"/panel-connections", object{
			"name": "Panel", "product": "pterodactyl", "address": address, "applicationKey": appKey, "clientKey": clientKey,
		})

	return &importer{
		control: control, root: root, workspace: workspace, environment: environment, prefix: prefix,
		connection: connection.ID,
	}
}

func (importer *importer) run(t *testing.T) []generated.PanelImportItem {
	t.Helper()

	started := controltest.Expect[generated.PanelImport](t, importer.root, http.StatusCreated, http.MethodPost,
		importer.prefix+"/panel-imports", object{
			"connectionId": importer.connection, "scopeId": importer.workspace.RootScopeID,
			"environmentId": importer.environment.ID, "dryRun": false,
		})

	if done := waitImport(t, importer.root, importer.prefix, started.ID); done.State != generated.PanelImportSucceeded || done.Failed != 0 {
		t.Fatalf("import = %+v, %+v", done, allItems(t, importer.root, importer.prefix, started.ID))
	}

	return allItems(t, importer.root, importer.prefix, started.ID)
}

// latest returns the workload of the newest release of the only application.
func (importer *importer) latest(t *testing.T) release.Manifest {
	t.Helper()

	var content []byte

	if err := importer.control.Pool.QueryRow(context.Background(),
		"SELECT manifest FROM releases ORDER BY created_at DESC, id DESC LIMIT 1").Scan(&content); err != nil {
		t.Fatal(err)
	}

	var manifest release.Manifest

	if err := json.Unmarshal(content, &manifest); err != nil {
		t.Fatal(err)
	}

	return manifest
}

func describePorts(ports []release.Port) string {
	described := []string{}

	for _, port := range ports {
		described = append(described, fmt.Sprintf("%s:%d:%d/%s", port.Name, port.Host, port.Container, port.Protocol))
	}

	return strings.Join(described, " ")
}

func TestImportKeepsPortsLimitsAndIdentity(t *testing.T) {
	memory := 2048
	address := alter(t, newFakePanel(t, "pterodactyl"), func(attributes map[string]any) {
		attributes["limits"] = map[string]any{"memory": memory, "swap": 512, "disk": 10240, "io": 500, "cpu": 150}
		attributes["container"].(map[string]any)["startup_command"] = "java -Xmx{{SERVER_MEMORY}}M -jar {{SERVER_JARFILE}}"

		// The default allocation is an ID, and it need not come first.
		relationships := attributes["relationships"].(map[string]any)
		relationships["allocations"] = map[string]any{"data": []any{
			wrap("allocation", map[string]any{"id": 11, "ip": "203.0.113.10", "port": 25566, "assigned": true}),
			wrap("allocation", map[string]any{"id": 10, "ip": "203.0.113.10", "port": 25565, "assigned": true}),
		}}
	})
	importer := newImporter(t, address)
	items := importer.run(t)
	manifest := importer.latest(t)
	workload := manifest.Workload

	if manifest.Format != release.FormatPanel {
		t.Errorf("format = %d", manifest.Format)
	}

	if got := describePorts(workload.Ports); got !=
		"primary:25565:25565/tcp primary-udp:25565:25565/udp port-25566:25566:25566/tcp port-25566-udp:25566:25566/udp" &&
		got != "primary:25565:25565/ primary-udp:25565:25565/udp port-25566:25566:25566/ port-25566-udp:25566:25566/udp" {
		t.Errorf("ports = %s", got)
	}

	if workload.Resources.MemoryBytes != 2<<30 || workload.Limits.MemoryBytes != 2<<30 || workload.Limits.SwapBytes != 512<<20 ||
		workload.Limits.DiskBytes != 10<<30 || workload.Resources.CPUMillis != 1500 {
		t.Errorf("limits = %+v, %+v", workload.Resources, workload.Limits)
	}

	if environment := workload.Environment; environment["SERVER_PORT"] != "${runtime.panel.port}" ||
		environment["STARTUP"] != "java -Xmx{{SERVER_MEMORY}}M -jar {{SERVER_JARFILE}}" ||
		environment["P_SERVER_UUID"] != "${runtime.panel.uuid}" {
		t.Errorf("environment = %v", environment)
	}

	if item := findItem(items, generated.PanelImportItemKindInstance, "server:42"); item == nil {
		t.Error("no instance item")
	}

	instances := controltest.Expect[generated.InstancePage](t, importer.root, http.StatusOK, http.MethodGet,
		importer.prefix+"/instances", nil).Items

	if len(instances) != 1 || instances[0].ServerUUID.Value.String() != originalUUID || !instances[0].ServerUUID.Chosen {
		t.Fatalf("instances = %+v", instances)
	}

	// A later import follows the panel's limits and leaves an identity that somebody changed.
	chosen := uuid.New()
	controltest.Expect[generated.Instance](t, importer.root, http.StatusOK, http.MethodPut,
		importer.prefix+"/instances/"+instances[0].ID.String()+"/server-uuid", object{"serverUuid": chosen})

	memory = 0
	importer.run(t)

	if workload := importer.latest(t).Workload; workload.MemoryLimit() != 0 {
		t.Errorf("unlimited memory = %+v, %+v", workload.Resources, workload.Limits)
	}

	found := controltest.Expect[generated.Instance](t, importer.root, http.StatusOK, http.MethodGet,
		importer.prefix+"/instances/"+instances[0].ID.String(), nil)

	if found.ServerUUID.Value != chosen {
		t.Errorf("server UUID = %+v", found.ServerUUID)
	}
}

func TestImportNeverTakesIdentityOfAnother(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	fake.twoServers = true
	address := alter(t, fake, func(attributes map[string]any) { attributes["uuid"] = originalUUID })
	importer := newImporter(t, address)

	importer.run(t)

	if got := count(t, importer.control, "SELECT count(*) FROM instances"); got < 1 {
		t.Fatalf("instances = %d", got)
	}

	if got := count(t, importer.control, "SELECT count(*) FROM instances WHERE server_uuid = $1", originalUUID); got != 1 {
		t.Errorf("%d instances have the UUID", got)
	}
}
