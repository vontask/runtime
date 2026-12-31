package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

var panelProducts = []string{"pterodactyl", "pelican"}

// eachPanel runs a test against both products, because everything that is shared must hold for both.
func eachPanel(t *testing.T, run func(t *testing.T, fake *fakePanel)) {
	for _, product := range panelProducts {
		t.Run(product, func(t *testing.T) { run(t, newFakePanel(t, product)) })
	}
}

func (fake *fakePanel) manifest(variant string) release.Manifest {
	return release.Manifest{Workload: release.Workload{
		Image: "app:1", Command: []string{"serve"}, Mount: panelMount, Environment: map[string]string{"GREETING": variant},
		Ports:     []release.Port{{Name: "web", Container: fake.ports[2]}},
		Readiness: release.Readiness{Kind: "http", Port: "web", Path: "/index.html"},
	}}
}

func (fake *fakePanel) count(request string) int {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()

	return count(fake.log, request)
}

// only returns a copy of the single server.
func (fake *fakePanel) only() fakeServer {
	fake.t.Helper()
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	if len(fake.servers) != 1 {
		fake.t.Fatalf("the panel has %d servers", len(fake.servers))
	}
	for _, server := range fake.servers {
		return *server
	}

	return fakeServer{}
}

func TestPanelContract(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		testContract(t, bench{
			provider: fake.provider(t.TempDir()), other: fake.provider(t.TempDir()), manifest: fake.manifest, settled: 30 * time.Millisecond,
		})
	})
}

// A creation that took effect without an answer is found again, by the same call or by a later one after a restart.
func TestPanelNeverCreatesTwice(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		records := t.TempDir()
		panel := fake.provider(records)
		panel.Attach("agent")
		fake.with(func() { fake.lose = 1 })
		if _, err := panel.Provision(context.Background(), "i1", "lobby", fake.manifest("")); err != nil {
			t.Fatal(err)
		}
		fake.only()

		// The caller gives up while the panel is silent, and the next process knows nothing but the instance's name.
		fake.with(func() { clear(fake.servers); fake.lose = 1 })
		ctx, cancel := context.WithCancel(context.Background())
		panel = fake.provider(t.TempDir())
		panel.Attach("agent")
		go func() {
			for fake.count("POST /servers") < 2 {
				time.Sleep(time.Millisecond)
			}
			cancel()
		}()
		_, _ = panel.Provision(ctx, "i1", "lobby", fake.manifest(""))
		panel = fake.provider(t.TempDir())
		panel.Attach("agent")
		var group sync.WaitGroup
		for range 4 {
			group.Go(func() {
				if _, err := panel.Provision(context.Background(), "i1", "lobby", fake.manifest("")); err != nil {
					t.Error(err)
				}
			})
		}
		group.Wait()
		if server := fake.only(); server.mark != "runtime:agent:i1" || fake.count("POST /servers") != 2 {
			t.Fatalf("server = %+v after %d creations", server, fake.count("POST /servers"))
		}
	})
}

func TestPanelRefusesWhatItCannotApply(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	panel := fake.provider(t.TempDir())
	panel.Attach("agent")
	secret := "s"
	for name, change := range map[string]func(manifest *release.Manifest){
		"user":        func(manifest *release.Manifest) { manifest.Workload.User = "1000" },
		"mount":       func(manifest *release.Manifest) { manifest.Workload.Mount = "/data" },
		"shell":       func(manifest *release.Manifest) { manifest.Workload.Command = []string{"sh", "-c", "echo $HOME"} },
		"placeholder": func(manifest *release.Manifest) { manifest.Workload.Command = []string{"{{SERVER_IP}}"} },
		"port":        func(manifest *release.Manifest) { manifest.Workload.Ports[0].Host = 1234 },
		"secret": func(manifest *release.Manifest) {
			manifest.Workload.Environment["GREETING"] = "a ${password}"
			manifest.Variables = []release.Variable{{Name: "password", Secret: &release.Secret{ID: secret, Version: 1}}}
		},
	} {
		manifest := fake.manifest("")
		change(&manifest)
		if err := panel.Check(manifest); !errors.Is(err, ErrWorkload) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(fake.log) != 0 {
		t.Errorf("checking contacted the panel: %v", fake.log)
	}

	unknown := fake.manifest("")
	unknown.Workload.Environment["OTHER"] = "1"
	if _, err := panel.Provision(context.Background(), "i1", "lobby", unknown); !errors.Is(err, ErrWorkload) {
		t.Errorf("an environment variable that the egg does not define: %v", err)
	}
	fake.with(func() { fake.rewritten = "server.properties" })
	rewritten := fake.manifest("")
	rewritten.Files = []release.File{{Path: "server.properties"}}
	if _, err := panel.Provision(context.Background(), "i1", "lobby", rewritten); !errors.Is(err, ErrWorkload) {
		t.Errorf("a file that Wings rewrites: %v", err)
	}
	if fake.count("POST /servers") != 0 {
		t.Error("a refused workload created a server")
	}
}

func TestPanelRefusesWrongPanelAndKey(t *testing.T) {
	for index, product := range panelProducts {
		fake := newFakePanel(t, product)
		other := &fakePanel{t: t, product: panelProducts[1-index], server: fake.server, volumes: fake.volumes}
		if _, err := other.provider(t.TempDir()).Probe(context.Background()); err == nil || !strings.Contains(err.Error(), "not a supported version") {
			t.Errorf("%s was accepted as %s: %v", product, other.product, err)
		}
		fake.with(func() { fake.admin = true })
		if _, err := fake.provider(t.TempDir()).Probe(context.Background()); err == nil || !strings.Contains(err.Error(), "administrator") {
			t.Errorf("an administrator's key was accepted: %v", err)
		}
	}
	for _, address := range []string{"", "panel", "ftp://panel", "https://user:hunter2@panel", "https://panel/?key=hunter2"} {
		_, err := newPanelClient(address, "a", "b")
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// Installations can fail without any sign, and Wings can drop an accepted power action.
func TestPanelJudgesByEffect(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		ctx := context.Background()
		panel := fake.provider(t.TempDir())
		panel.Attach("agent")
		fake.with(func() { fake.refuse = true })
		if _, err := panel.Provision(ctx, "i1", "lobby", fake.manifest("")); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("a refused creation: %v", err)
		}
		fake.with(func() { fake.refuse, fake.stuck = false, true })
		if _, err := panel.Provision(ctx, "i1", "lobby", fake.manifest("")); !errors.Is(err, errStatus) {
			t.Fatalf("an installation that never ends: %v", err)
		}
		fake.with(func() {
			fake.stuck = false
			for _, server := range fake.servers {
				server.status = ""
			}
		})
		manifest := fake.manifest("")
		if _, err := panel.Provision(ctx, "i1", "lobby", manifest); err != nil {
			t.Fatal(err)
		}
		manifest.Workload.Ports[0].Host = manifest.Workload.Ports[0].Container
		spec := Spec{Instance: "i1", Owner: "agent", Workload: manifest.Workload}
		if err := panel.Ensure(ctx, spec); err != nil {
			t.Fatal(err)
		}
		fake.with(func() { fake.drop = 1 })
		if err := panel.Start(ctx, "i1"); err != nil || !fake.only().running {
			t.Fatalf("start = %v", err)
		}
		fake.with(func() { fake.drop = 1 })
		if err := panel.Stop(ctx, "i1"); err != nil || fake.only().running {
			t.Fatalf("stop = %v", err)
		}

		// A refusal for too many requests says nothing about the server.
		fake.with(func() { fake.throttled = 1 })
		if err := panel.Start(ctx, "i1"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		fake.with(func() { fake.throttled = 1 })
		scope, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		if found, err := panel.List(scope); !errors.Is(err, errThrottled) || found != nil {
			t.Fatalf("list = %v, %v", found, err)
		}
	})
}

func TestPanelRespectsAdministrators(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		ctx := context.Background()
		panel := fake.provider(t.TempDir())
		panel.Attach("agent")
		manifest := fake.manifest("")
		if _, err := panel.Provision(ctx, "i1", "lobby", manifest); err != nil {
			t.Fatal(err)
		}
		change := func(change func(server *fakeServer)) {
			fake.with(func() {
				for _, server := range fake.servers {
					change(server)
				}
			})
		}
		change(func(server *fakeServer) { server.status = "suspended" })
		spec := Spec{Instance: "i1", Owner: "agent", Workload: manifest.Workload}
		if err := errors.Join(panel.Release(ctx, "i1")); err != nil || fake.only().status != "suspended" {
			t.Fatalf("release = %v, status = %s", err, fake.only().status)
		}
		for name, err := range map[string]error{"prepare": panel.Prepare(ctx, spec), "hold": panel.Hold(ctx, "i1")} {
			if !errors.Is(err, errStatus) {
				t.Errorf("%s = %v", name, err)
			}
		}

		// A server that lost its mark is not replaced by a second one, and not controlled any more.
		change(func(server *fakeServer) { server.status, server.mark = "", "billing-7" })
		if _, err := panel.Provision(ctx, "i1", "lobby", manifest); !errors.Is(err, errStatus) {
			t.Errorf("provision = %v", err)
		}
		if err := panel.Remove(ctx, "i1"); !errors.Is(err, errStatus) {
			t.Errorf("remove = %v", err)
		}
		fake.only()

		// An unmarked server needs its number, and a mark of another system is never replaced.
		panel = fake.provider(t.TempDir())
		panel.Attach("agent")
		if err := panel.Adopt(ctx, Claim{Instance: "i1"}); err == nil {
			t.Error("a server was adopted without being named")
		}
		if err := panel.Adopt(ctx, Claim{Instance: "i1", Object: "1"}); err == nil {
			t.Error("the mark of another system was replaced")
		}
		change(func(server *fakeServer) { server.mark = "" })
		if err := panel.Adopt(ctx, Claim{Instance: "i1", Object: "1"}); err != nil || fake.only().mark != "runtime:agent:i1" {
			t.Errorf("adopt = %v", err)
		}
	})
}

type panelRig struct {
	*rig
	fake *fakePanel
	stop func()
}

func newPanelRig(t *testing.T, fake *fakePanel) *panelRig {
	r := &panelRig{rig: newRig(t), fake: fake}
	r.restart()

	return r
}

// restart begins a new process with the same data directory.
func (r *panelRig) restart() {
	if r.stop != nil {
		r.stop()
	}
	r.provider = r.fake.provider(filepath.Join(r.directory, "providers", r.fake.product))
	r.stop = r.start()
}

func (r *panelRig) release(id, content string, serves bool) *protocol.Release {
	r.t.Helper()
	source := r.rig.release(id, "app:1", content)
	source.Manifest.Workload = r.fake.manifest("").Workload
	source.Manifest.Workload.Readiness.Path = "/app.yml"
	if !serves {
		source.Manifest.Workload.Command = []string{"idle"}
	}
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func (r *panelRig) operate(id string, kind protocol.Kind, source *protocol.Release) protocol.Result {
	r.t.Helper()
	r.push(protocol.Operation{ID: id, Kind: kind, Running: true, Release: source, Provider: r.fake.product})

	return r.result(id)
}

func (r *panelRig) file(name string) string {
	content, _ := os.ReadFile(filepath.Join(r.fake.volumes, r.fake.only().uuid, name))

	return string(content)
}

func TestPanelInstanceThroughItsLife(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		r := newPanelRig(t, fake)
		first := r.operate("o1", protocol.KindDeploy, r.release("r1", "first ${password}", true))
		succeed(t, first)
		server := fake.only()
		if r.file("app.yml") != "first hunter2" || !first.Instance.Ready || first.Instance.Ports[0].Host != fake.ports[2] || server.status != "" {
			t.Fatalf("instance = %+v, server = %+v", first.Instance, server)
		}
		if want := map[string]any{"pterodactyl": false, "pelican": true}[fake.product]; server.killer != want {
			t.Errorf("the out of memory setting is %v", server.killer)
		}

		// Files change only while nobody can start the server.
		suspended := fake.count("POST /servers/1/suspend")
		succeed(t, r.operate("o2", protocol.KindDeploy, r.release("r2", "second", true)))
		if r.file("app.yml") != "second" || fake.count("POST /servers/1/suspend") != suspended+1 || fake.only().status != "" {
			t.Fatalf("server = %+v", fake.only())
		}

		third := r.operate("o3", protocol.KindDeploy, r.release("r3", "third", false))
		if !third.RolledBack || !third.Instance.Ready || r.file("app.yml") != "second" || fake.only().startup != "serve" || fake.only().status != "" {
			t.Fatalf("result = %+v, server = %+v", third, fake.only())
		}

		// Somebody changes a setting in the panel, which is reported and then replaced.
		fake.with(func() { fake.servers[1].startup = "serve other" })
		r.latest(func(report protocol.Report) bool {
			return len(report.Instances) == 1 && strings.Contains(report.Instances[0].Message, "startup command")
		})
		succeed(t, r.operate("o4", protocol.KindDeploy, r.release("r2", "second", true)))
		if fake.only().startup != "serve" {
			t.Error("the changed setting was kept")
		}

		succeed(t, r.operate("o5", protocol.KindStop, nil))
		succeed(t, r.operate("o6", protocol.KindStart, nil))
		if err := os.WriteFile(filepath.Join(fake.volumes, server.uuid, "world.dat"), []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
		succeed(t, r.operate("o7", protocol.KindDeploy, r.release("r4", "again ${password}", true)))
		succeed(t, r.operate("o8", protocol.KindRemove, nil))
		retained, _ := filepath.Glob(filepath.Join(r.directory, "retired", "*", "files", "*"))
		if len(retained) != 1 || filepath.Base(retained[0]) != "world.dat" || len(fake.servers) != 0 {
			t.Fatalf("retained = %v, servers = %d", retained, len(fake.servers))
		}
		if text := r.logs.String(); strings.Contains(text, "secret") {
			t.Errorf("a key or the panel's text was logged:\n%s", text)
		}
	})
}

// While the panel is down, applications keep running and nothing is taken for removed.
func TestPanelOutage(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		r := newPanelRig(t, fake)
		succeed(t, r.operate("o1", protocol.KindDeploy, r.release("r1", "first", true)))
		fake.with(func() { fake.down = true })
		outage := func(report protocol.Report) bool {
			for _, provider := range report.Providers {
				if provider.Name == fake.product && !provider.Available {
					return len(report.Instances) == 1 && report.Instances[0].State == protocol.StateRunning
				}
			}

			return false
		}
		r.latest(outage)
		if result := r.operate("o2", protocol.KindDeploy, r.release("r2", "second", true)); result.Status != protocol.StatusFailed || strings.Contains(result.Message, "secret") {
			t.Fatalf("result = %+v", result)
		}
		if !fake.only().running || r.file("app.yml") != "first" {
			t.Fatal("a failed deployment changed the instance")
		}
		fake.with(func() { fake.down = false })
		succeed(t, r.operate("o3", protocol.KindDeploy, r.release("r2", "second", true)))
	})
}

// A crash at any change of the live files leaves a held server, which only the next process releases.
func TestPanelRecoversInterruptedPromotion(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		for _, step := range []string{"files:create:app.yml", "files:rename:app.yml", "state:create:state.json"} {
			r := newPanelRig(t, fake)
			succeed(t, r.operate("o1", protocol.KindDeploy, r.release("r1", "first", true)))
			r.stop()
			interrupted := make(chan struct{})
			var once sync.Once
			r.fault = func(reached string) error {
				if reached == step {
					once.Do(func() { close(interrupted) })
				}
				select {
				case <-interrupted:
					return errors.New("power lost")
				default:
					return nil
				}
			}
			r.stop = nil
			r.restart()
			r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Release: r.release("r2", "second", true), Provider: fake.product})
			r.until("the promotion is interrupted", func() bool {
				select {
				case <-interrupted:
					return true
				default:
					return false
				}
			})
			r.stop()
			if server := fake.only(); server.status != "suspended" || server.running {
				t.Errorf("%s: the interrupted server is %+v", step, server)
			}
			r.fault, r.stop = nil, nil
			r.plane.with(func() { r.plane.queue = nil })
			r.restart()
			r.until("the application runs again", func() bool {
				server := fake.only()

				return server.running && server.status == ""
			})
			if content := r.file("app.yml"); !slices.Contains([]string{"first", "second"}, content) {
				t.Errorf("%s: content = %q", step, content)
			}
			r.plane.with(func() { delete(r.plane.results, "o3") })
			succeed(t, r.operate("o3", protocol.KindRemove, nil))
			r.stop()
		}
	})
}

// An agent that lost its data does not create a second server. It works again once an operator has decided.
func TestPanelAdoptionAfterLostState(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	r := newPanelRig(t, fake)
	succeed(t, r.operate("o1", protocol.KindDeploy, r.release("r1", "first", true)))
	fake.with(func() { fake.servers[1].mark = "runtime:earlier:i1" })
	r.stop()
	r.directory, r.stop = t.TempDir(), nil
	r.plane.with(func() { r.plane.enrolled = 0 })
	r.restart()
	refused := r.operate("o2", protocol.KindDeploy, r.release("r2", "second", true))
	if refused.Code != codeForeign || fake.only().starts != 1 {
		t.Fatalf("result = %+v", refused)
	}
	adoption, err := NewAdoption(r.directory, fake.provider(filepath.Join(r.directory, "providers", fake.product)))
	if err != nil {
		t.Fatal(err)
	}
	strays, err := adoption.List(context.Background())
	if err != nil || len(strays) != 1 || strays[0].Instance != "i1" || strays[0].Owner != "earlier" {
		t.Fatalf("strays = %+v, %v", strays, err)
	}
	if err := adoption.Take(context.Background(), "i1", ""); err != nil {
		t.Fatal(err)
	}
	r.until("the adoption is evidence", r.recorded("instance.adopted:observed"))
	succeed(t, r.operate("o3", protocol.KindDeploy, r.release("r2", "second", true)))
	if r.file("app.yml") != "second" {
		t.Error("the release was not deployed")
	}
}

func TestPanelClientFollowsNoRedirect(t *testing.T) {
	fake := newFakePanel(t, "pterodactyl")
	reached := false
	fake.server.Config.Handler = http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/login" {
			reached = true

			return
		}
		http.Redirect(writer, request, "/login", http.StatusFound)
	})
	if _, err := fake.provider(t.TempDir()).Probe(context.Background()); err == nil || reached {
		t.Errorf("err = %v, followed = %v", err, reached)
	}
}
