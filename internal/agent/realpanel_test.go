//go:build panel

package agent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// realPanel is the disposable panel that test/panel starts. The tests run in a container beside it.
type realPanel struct {
	t        *testing.T
	product  string
	settings PanelSettings
	ports    []int
}

func openRealPanel(t *testing.T) *realPanel {
	number := func(name string) int {
		value, err := strconv.Atoi(os.Getenv("PANEL_" + name))
		if err != nil {
			t.Fatalf("PANEL_%s is not set, so run these tests with go run ./test/panel", name)
		}

		return value
	}
	first := number("PORT")

	return &realPanel{t: t, product: os.Getenv("PANEL_PRODUCT"), ports: []int{first, first + 1, first + 2}, settings: PanelSettings{
		Address: os.Getenv("PANEL_URL"), ApplicationKey: os.Getenv("PANEL_APPLICATION_KEY"), ClientKey: os.Getenv("PANEL_CLIENT_KEY"),
		Node: number("NODE"), User: number("USER"), Egg: number("EGG"), Volumes: os.Getenv("PANEL_VOLUMES"), Create: true,
		Install: 2 * time.Minute,
	}}
}

func (real *realPanel) provider(address string) *Panel {
	real.t.Helper()
	build := map[string]func(PanelSettings) (*Panel, error){"pterodactyl": NewPterodactyl, "pelican": NewPelican}[real.product]
	settings := real.settings
	settings.Records = real.t.TempDir()
	if address != "" {
		settings.Address = address
	}
	panel, err := build(settings)
	if err != nil {
		real.t.Fatal(err)
	}
	real.t.Cleanup(func() { _ = panel.Close() })
	panel.tempo.fresh = time.Second

	return panel
}

func (real *realPanel) manifest(variant string) release.Manifest {
	port := real.ports[0]

	return release.Manifest{Format: release.Format, Workload: release.Workload{
		Image: os.Getenv("PANEL_IMAGE"), Command: []string{"httpd", "-f", "-p", strconv.Itoa(port), "-h", panelMount},
		Mount: panelMount, Environment: map[string]string{"GREETING": variant}, StopSeconds: 2,
		Resources: release.Resources{MemoryBytes: 64 << 20, CPUMillis: 500},
		Ports:     []release.Port{{Name: "web", Container: port}},
		Readiness: release.Readiness{Kind: "http", Port: "web", Path: "/index.html", TimeoutSeconds: 60},
	}}
}

func TestRealPanelContract(t *testing.T) {
	real := openRealPanel(t)
	testContract(t, bench{provider: real.provider(""), other: real.provider(""), manifest: real.manifest, settled: 2 * time.Second})
}

func TestRealPanelRefusesOtherProduct(t *testing.T) {
	real := openRealPanel(t)
	real.product = map[string]string{"pterodactyl": "pelican", "pelican": "pterodactyl"}[real.product]
	if _, err := real.provider("").Probe(t.Context()); err == nil || !strings.Contains(err.Error(), "not a supported version") {
		t.Fatalf("err = %v", err)
	}
}

// The panel creates the server and the answer never arrives.
func TestRealPanelLostCreation(t *testing.T) {
	real := openRealPanel(t)
	target, err := url.Parse(real.settings.Address)
	if err != nil {
		t.Fatal(err)
	}
	var creations, lost atomic.Int32
	proxy := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) { request.SetURL(target) },
		ModifyResponse: func(response *http.Response) error {
			if response.Request.Method == http.MethodPost && response.Request.URL.Path == "/api/application/servers" {
				creations.Add(1)
				if response.StatusCode == http.StatusCreated && lost.Add(1) == 1 {
					return errors.New("the answer is lost")
				}
			}

			return nil
		},
		ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
	})
	t.Cleanup(proxy.Close)
	panel := real.provider(proxy.URL)
	panel.Attach("lost")
	instance := "lost-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	t.Cleanup(func() {
		if err := panel.Remove(context.Background(), instance); err != nil {
			t.Error(err)
		}
	})
	if _, err := panel.Provision(t.Context(), instance, "lost", real.manifest("")); err != nil {
		t.Fatal(err)
	}
	if lost.Load() != 1 {
		t.Fatalf("%d answers were lost", lost.Load())
	}
	// A process that knows nothing finds the same server.
	again := real.provider("")
	again.Attach("lost")
	if _, err := again.Provision(t.Context(), instance, "lost", real.manifest("")); err != nil {
		t.Fatal(err)
	}
	servers, err := fetchList[panelServer](t.Context(), again.client, "/servers", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || creations.Load() != 1 {
		t.Fatalf("%d servers after %d creations", len(servers), creations.Load())
	}
}

// Nobody can start a held server, and its files stay where they are.
func TestRealPanelHold(t *testing.T) {
	real := openRealPanel(t)
	panel := real.provider("")
	panel.Attach("held")
	manifest := real.manifest("")
	if _, err := panel.Provision(t.Context(), "held", "held", manifest); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := panel.Remove(context.Background(), "held"); err != nil {
			t.Error(err)
		}
	})
	if err := panel.Hold(t.Context(), "held"); err != nil {
		t.Fatal(err)
	}
	server, err := panel.find(t.Context(), "held")
	if err != nil {
		t.Fatal(err)
	}
	err = panel.client.call(t.Context(), clientSide, http.MethodPost, "/servers/"+server.UUID+"/power", map[string]string{"signal": "start"}, nil)
	if !hasStatus(err, http.StatusConflict) {
		t.Errorf("starting a held server = %v", err)
	}
	if err := panel.Release(t.Context(), "held"); err != nil {
		t.Fatal(err)
	}
}

func TestRealPanelDeployments(t *testing.T) {
	real := openRealPanel(t)
	panel := real.provider("")
	r := newRig(t)
	r.provider, r.step, r.patience = panel, time.Millisecond, 4*time.Minute
	r.start()
	build := func(id, content, path string) *protocol.Release {
		t.Helper()
		source := r.release(id, "", content)
		source.Manifest.Workload = real.manifest("").Workload
		source.Manifest.Workload.Readiness.Path = path
		source.Manifest.Workload.Readiness.TimeoutSeconds = 20
		var err error
		if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
			t.Fatal(err)
		}

		return source
	}
	operate := func(id string, kind protocol.Kind, source *protocol.Release) protocol.Result {
		t.Helper()
		r.push(protocol.Operation{ID: id, Kind: kind, Running: true, Release: source, Provider: real.product})

		return r.result(id)
	}
	served := func(process Observation) string {
		t.Helper()
		host, err := panel.prober.locate(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Get("http://" + host + ":" + strconv.Itoa(process.Ports[0].Host) + "/app.yml")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		content, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}

		return string(content)
	}
	observe := func() Observation {
		t.Helper()
		observation, err := panel.Observe(t.Context(), "i1")
		if err != nil {
			t.Fatal(err)
		}

		return observation
	}

	first := operate("o1", protocol.KindDeploy, build("r1", "first ${password}", "/app.yml"))
	succeed(t, first)
	if !first.Instance.Ready || served(observe()) != "first hunter2" {
		t.Fatalf("instance = %+v", first.Instance)
	}
	succeed(t, operate("o2", protocol.KindDeploy, build("r2", "second", "/app.yml")))
	third := operate("o3", protocol.KindDeploy, build("r3", "third", "/missing"))
	if !third.RolledBack || served(observe()) != "second" {
		t.Fatalf("result = %+v", third)
	}

	server, err := panel.find(t.Context(), "i1")
	if err != nil {
		t.Fatal(err)
	}
	if err := panel.client.call(t.Context(), applicationSide, http.MethodPatch, "/servers/"+strconv.Itoa(server.ID)+"/startup", map[string]any{
		"startup": "sleep 1000", "environment": map[string]string{"GREETING": "x"}, "egg": panel.settings.Egg, "image": os.Getenv("PANEL_IMAGE"), "skip_scripts": true,
	}, nil); err != nil {
		t.Fatal(err)
	}
	r.latest(func(report protocol.Report) bool {
		return len(report.Instances) == 1 && strings.Contains(report.Instances[0].Message, "startup command")
	})
	succeed(t, operate("o4", protocol.KindDeploy, build("r2", "second", "/app.yml")))
	if served(observe()) != "second" {
		t.Error("the changed startup command was kept")
	}

	engine, err := client.New(client.FromEnv)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	name := os.Getenv("PANEL_CONTAINER")
	before := observe()
	if _, err := engine.ContainerStop(t.Context(), name, client.ContainerStopOptions{}); err != nil {
		t.Fatal(err)
	}
	r.latest(func(report protocol.Report) bool {
		for _, provider := range report.Providers {
			if provider.Name == real.product && !provider.Available {
				return len(report.Instances) == 1 && report.Instances[0].State == protocol.StateRunning
			}
		}

		return false
	})
	if result := operate("o5", protocol.KindDeploy, build("r4", "fourth", "/app.yml")); result.Status != protocol.StatusFailed {
		t.Fatalf("result = %+v", result)
	}
	if served(before) != "second" {
		t.Error("the outage changed the application")
	}
	if _, err := engine.ContainerStart(t.Context(), name, client.ContainerStartOptions{}); err != nil {
		t.Fatal(err)
	}
	r.until("the panel answers", func() bool {
		_, err := panel.Probe(t.Context())

		return err == nil
	})
	if after := observe(); after.Process != before.Process {
		t.Error("the outage restarted the application")
	}
	succeed(t, operate("o6", protocol.KindDeploy, build("r4", "fourth", "/app.yml")))
	succeed(t, operate("o7", protocol.KindStop, nil))
	if observe().running() {
		t.Error("the application was not stopped")
	}

	directory, err := panel.Locate(t.Context(), "i1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "world.dat"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	succeed(t, operate("o8", protocol.KindRemove, nil))
	retained, _ := filepath.Glob(filepath.Join(r.directory, "retired", "*", "files", "world.dat"))
	servers, err := fetchList[panelServer](t.Context(), panel.client, "/servers", url.Values{})
	if err != nil || len(servers) != 0 || len(retained) != 1 {
		t.Fatalf("%d servers left, retained = %v, %v", len(servers), retained, err)
	}
	for _, key := range []string{real.settings.ApplicationKey, real.settings.ClientKey} {
		if strings.Contains(r.logs.String(), key) {
			t.Error("a key was logged")
		}
	}
}
