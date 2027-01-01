package agent

import (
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

// sustain runs a deployment that must not restart the application.
func (r *rig) sustain(id string, source *protocol.Release, running bool) protocol.Result {
	r.t.Helper()
	r.push(protocol.Operation{ID: id, Kind: protocol.KindDeploy, Running: running, Live: true, Release: source})

	return r.result(id)
}

// joined adds a file whose content is the same in every release.
func (r *rig) joined(source *protocol.Release) *protocol.Release {
	r.t.Helper()
	content := "same"
	digest := release.HashContent([]byte(content))
	r.plane.with(func() { r.plane.blobs[digest] = []byte(content) })
	source.Manifest.Files = append(source.Manifest.Files, release.File{Path: "same.yml", Digest: digest, Size: int64(len(content))})
	var err error
	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func (r *rig) steady(want ...string) {
	r.t.Helper()
	equal(r.t, "engine history", r.engine.history(), want)
}

func TestLiveDeploymentKeepsTheProcess(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	if report := r.latest(func(protocol.Report) bool { return true }); !slices.Contains(report.Capabilities, protocol.CapabilityLive) {
		t.Fatalf("capabilities = %v", report.Capabilities)
	}

	// Nothing runs before the first release, so it is an ordinary deployment whatever the operation says.
	hooks := balancer.hooks("")
	succeed(t, r.sustain("o1", r.joined(r.hooked("r1", "one", "first ${password}", hooks)), true))
	balancer.take()
	same := filepath.Join(r.directory, "instances", "i1", "files", "same.yml")
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(same, past, past); err != nil {
		t.Fatal(err)
	}

	result := r.sustain("o2", r.joined(r.hooked("r2", "one", "second ${password}", hooks)), true)
	succeed(t, result)
	if result.Instance.ReleaseID != "r2" || !result.Instance.Ready || r.live("i1", "app.yml") != "second hunter2" {
		t.Fatalf("result = %+v", result)
	}
	r.steady("create one", "start one")
	equal(t, "hooks", balancer.take(), []string{"validate"})
	if info, err := os.Stat(same); err != nil || !info.ModTime().Equal(past) {
		t.Fatalf("a file that stayed the same was written: %v, %v", info, err)
	}

	// Somebody edited the file in the meantime. It is replaced as in any deployment, after a backup.
	edited := filepath.Join(r.directory, "instances", "i1", "files", "app.yml")
	if err := os.WriteFile(edited, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	succeed(t, r.sustain("o3", r.joined(r.hooked("r3", "one", "third", hooks)), true))
	if r.backups() == 0 || r.live("i1", "app.yml") != "third" {
		t.Fatal("the edit was not backed up and replaced")
	}
	r.steady("create one", "start one")
}

func TestLiveDeploymentRefusesARestart(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	altered := r.release("r3", "one", "third")
	altered.Secrets = map[string]string{"password": "swordfish"}
	for id, source := range map[string]*protocol.Release{"o2": r.release("r2", "two", "second"), "o3": altered} {
		result := r.sustain(id, source, true)
		if result.Status != protocol.StatusFailed || result.Code != codeRestart || result.Instance.ReleaseID != "r1" || !result.Instance.Ready {
			t.Fatalf("%s: result = %+v", id, result)
		}
	}
	if r.live("i1", "app.yml") != "first" {
		t.Fatal("a refused release changed the files")
	}
	r.steady("create one", "start one")

	// The application ended by itself, so nothing could keep running.
	r.engine.with(func() { r.engine.processes["i1"].running = false })
	if result := r.sustain("o4", r.release("r4", "one", "fourth"), true); result.Code != codeRestart || r.live("i1", "app.yml") != "first" {
		t.Fatalf("result = %+v", result)
	}
}

func TestLiveRollbackKeepsTheProcess(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()
	hooks := balancer.hooks("")
	hooks.Validate.Repeatable = true
	succeed(t, r.deploy("o1", r.hooked("r1", "one", "first", hooks)))
	balancer.take()

	balancer.respond(func(string, *http.Request) (int, string) {
		if r.live("i1", "app.yml") == "second" {
			return 418, "no"
		}

		return 200, ""
	})
	result := r.sustain("o2", r.hooked("r2", "one", "second", hooks), true)
	if result.Code != codeValidate || !result.RolledBack || result.Instance.ReleaseID != "r1" || !result.Instance.Ready {
		t.Fatalf("result = %+v", result)
	}
	if r.live("i1", "app.yml") != "first" {
		t.Fatal("the earlier file did not return")
	}
	r.steady("create one", "start one")
	if log := balancer.take(); slices.Contains(log, "drain") || slices.Contains(log, "restore") || log[len(log)-1] != "validate" {
		t.Fatalf("hooks = %v", log)
	}
}

func TestStoppedInstanceTakesLiveFiles(t *testing.T) {
	r := newRig(t)
	r.start()
	succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
	succeed(t, r.act("o2", protocol.KindStop))
	succeed(t, r.sustain("o3", r.release("r2", "one", "second"), false))
	if r.live("i1", "app.yml") != "second" {
		t.Fatal("the files were not replaced")
	}
	r.steady("create one", "start one", "stop one")
}

// The agent ends at every change of a live promotion. The next one finishes or undoes it under the same process.
func TestInterruptedLiveDeploymentKeepsTheProcess(t *testing.T) {
	for _, step := range []string{"files:create:app.yml", "files:rename:app.yml", "state:create:state.json"} {
		t.Run(strings.ReplaceAll(step, ":", " "), func(t *testing.T) {
			r := newRig(t)
			stop := r.start()
			succeed(t, r.deploy("o1", r.release("r1", "one", "first")))
			stop()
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
			stop = r.start()
			source := r.release("r2", "one", "second")
			r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Live: true, Release: source})
			r.until("the promotion is interrupted", func() bool {
				select {
				case <-interrupted:
					return true
				default:
					return false
				}
			})
			stop()
			r.fault = nil
			r.plane.with(func() { delete(r.plane.results, "o2") })
			if err := os.RemoveAll(filepath.Join(r.directory, "outbox")); err != nil {
				t.Fatal(err)
			}
			r.start()
			r.push(protocol.Operation{ID: "o2", Attempt: 2, Kind: protocol.KindDeploy, Running: true, Live: true, Release: source})
			result := r.result("o2")
			succeed(t, result)
			if result.Instance.ReleaseID != "r2" || r.live("i1", "app.yml") != "second" {
				t.Fatalf("result = %+v", result)
			}
			r.steady("create one", "start one")
		})
	}
}

func TestPanelTakesLiveFilesWithoutARestart(t *testing.T) {
	eachPanel(t, func(t *testing.T, fake *fakePanel) {
		r := newPanelRig(t, fake)
		succeed(t, r.operate("o1", protocol.KindDeploy, r.release("r1", "first", true)))
		starts, suspended := fake.only().starts, fake.count("POST /servers/1/suspend")
		live := func(id string, source *protocol.Release) protocol.Result {
			r.push(protocol.Operation{
				ID: id, Kind: protocol.KindDeploy, Running: true, Live: true, Release: source, Provider: fake.product,
			})

			return r.result(id)
		}
		succeed(t, live("o2", r.release("r2", "second", true)))
		if result := live("o3", r.release("r3", "third", false)); result.Code != codeRestart {
			t.Fatalf("result = %+v", result)
		}
		if server := fake.only(); r.file("app.yml") != "second" || server.starts != starts || !server.running ||
			fake.count("POST /servers/1/suspend") != suspended {
			t.Fatalf("server = %+v", server)
		}
	})
}
