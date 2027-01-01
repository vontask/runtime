package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const (
	tideConfig = "plugins/Tide/config.yml"
	tideKits   = "plugins/Tide/kits/archer.yml"
	tideData   = "plugins/Tide/data/players.yml"
)

// rule sends one HTTP request, whose path is the name, when a file under the pattern changes.
func (fake *balancer) rule(name, mode string, order int, patterns ...string) release.ChangeHook {
	return release.ChangeHook{
		Hook:  release.Hook{Kind: release.HookHTTP, URL: fake.server.URL + "/" + name, TimeoutSeconds: 3600},
		Mode:  mode,
		Order: order,
		Paths: patterns,
	}
}

func (fake *balancer) tide(mode string) release.Hooks {
	tide := fake.rule("tide", mode, 0, "plugins/Tide/**/*.yml")
	tide.Exclude = []string{"plugins/Tide/data/**"}

	return release.Hooks{Changes: &release.ChangeHooks{Rules: map[string]release.ChangeHook{"tide": tide}}}
}

// changing is a release with change hooks, holding app.yml and the given files.
func (r *rig) changing(id string, hooks release.Hooks, files map[string]string) *protocol.Release {
	r.t.Helper()
	source := r.hooked(id, "one", "app", hooks)
	source.Manifest.Format = release.FormatChanges

	for path, content := range files {
		digest := release.HashContent([]byte(content))
		r.plane.with(func() { r.plane.blobs[digest] = []byte(content) })
		file := release.File{Path: path, Digest: digest, Size: int64(len(content))}
		source.Manifest.Files = append(source.Manifest.Files, file)
	}

	slices.SortFunc(source.Manifest.Files, func(left, right release.File) int {
		return strings.Compare(left.Path, right.Path)
	})

	var err error

	if _, source.Digest, err = release.EncodeManifest(source.Manifest); err != nil {
		r.t.Fatal(err)
	}

	return source
}

func (r *rig) runHooks(id string, selection protocol.SelectionKind, names ...string) protocol.Result {
	r.t.Helper()
	chosen := &protocol.HookSelection{Select: selection, Names: names}
	r.push(protocol.Operation{ID: id, Kind: protocol.KindRunHooks, Selection: chosen})

	return r.result(id)
}

func outcomes(result protocol.Result) []string {
	var found []string

	for _, hook := range result.Hooks {
		found = append(found, fmt.Sprintf("%s %s %d", hook.Name, hook.State, hook.Files))
	}

	return found
}

func pending(result protocol.Result) []string {
	var found []string

	for _, hook := range result.Instance.PendingHooks {
		found = append(found, fmt.Sprintf("%s %s", hook.Name, hook.Reason))
	}

	return found
}

func TestChangeHooksRunForTheFilesReallyWritten(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()

	hooks := balancer.tide(release.ModeAutomatic)
	hooks.Changes.Rules["motd"] = balancer.rule("motd", release.ModeAutomatic, -1, "motd.txt")
	hooks.Validate = &release.Hook{Kind: release.HookHTTP, URL: balancer.server.URL + "/validate"}

	// A new process reads its files anyway.
	files := map[string]string{tideConfig: "1", tideKits: "1", tideData: "1", "motd.txt": "1"}
	first := r.deploy("o1", r.changing("r1", hooks, files))
	succeed(t, first)
	equal(t, "hooks of the first release", balancer.take(), []string{"validate"})
	equal(t, "outcomes", outcomes(first), nil)

	files = map[string]string{tideConfig: "2", tideKits: "2", tideData: "2", "motd.txt": "2"}
	second := r.sustain("o2", r.changing("r2", hooks, files), true)
	succeed(t, second)
	equal(t, "hooks in order, once each, before validation", balancer.take(), []string{"motd", "tide", "validate"})
	equal(t, "outcomes", outcomes(second), []string{"motd succeeded 1", "tide succeeded 2"})

	// A removed file counts. Files that stay the same and excluded ones do not.
	delete(files, tideKits)
	third := r.sustain("o3", r.changing("r3", hooks, files), true)
	succeed(t, third)
	equal(t, "outcomes of a removal", outcomes(third), []string{"tide succeeded 1"})

	files[tideData] = "3"
	balancer.take()
	fourth := r.sustain("o4", r.changing("r4", hooks, files), true)
	succeed(t, fourth)
	equal(t, "hooks for an excluded file", balancer.take(), []string{"validate"})
	equal(t, "outcomes", outcomes(fourth), nil)
	r.steady("create one", "start one")
}

func TestSkippedAndDeferredChangeHooksWaitForACommand(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()

	hooks := balancer.tide("")
	hooks.Validate = &release.Hook{Kind: release.HookHTTP, URL: balancer.server.URL + "/validate"}
	release1 := r.changing("r1", hooks, map[string]string{tideConfig: "1"})
	succeed(t, r.deploy("o1", release1))
	balancer.take()

	// Skip is the default. Readiness and validation apply all the same.
	skipped := r.sustain("o2", r.changing("r2", hooks, map[string]string{tideConfig: "2"}), true)
	succeed(t, skipped)
	equal(t, "outcomes", outcomes(skipped), []string{"tide skipped 1"})
	equal(t, "pending", pending(skipped), nil)
	equal(t, "hooks", balancer.take(), []string{"validate"})

	matched := r.runHooks("o3", protocol.SelectMatched)
	succeed(t, matched)
	equal(t, "hooks that matched", balancer.take(), []string{"tide"})

	for index, content := range []string{"3", "4"} {
		source := r.changing("r"+content, hooks, map[string]string{tideConfig: content})
		id := fmt.Sprint("d", index)
		r.push(protocol.Operation{
			ID: id, Kind: protocol.KindDeploy, Running: true, Live: true, ChangeHooks: release.ModeDeferred,
			Release: source,
		})
		deferred := r.result(id)
		succeed(t, deferred)
		equal(t, "outcomes", outcomes(deferred), []string{"tide deferred 1"})
		equal(t, "one entry for several deployments", pending(deferred), []string{"tide deferred"})
	}

	balancer.take()
	run := r.runHooks("o4", protocol.SelectPending)
	succeed(t, run)
	equal(t, "pending hooks", balancer.take(), []string{"tide"})
	equal(t, "outcomes", outcomes(run), []string{"tide succeeded 0"})
	equal(t, "pending", pending(run), nil)

	nothing := r.runHooks("o5", protocol.SelectPending)
	succeed(t, nothing)
	equal(t, "hooks", balancer.take(), nil)
	r.steady("create one", "start one")
}

func TestARestartDiscardsPendingChangeHooks(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()

	hooks := balancer.tide(release.ModeDeferred)
	succeed(t, r.deploy("o1", r.changing("r1", hooks, map[string]string{tideConfig: "1"})))
	succeed(t, r.sustain("o2", r.changing("r2", hooks, map[string]string{tideConfig: "2"}), true))

	restarted := r.act("o3", protocol.KindRestart)
	succeed(t, restarted)
	equal(t, "pending", pending(restarted), nil)

	run := r.runHooks("o4", protocol.SelectPending)
	succeed(t, run)
	equal(t, "hooks", balancer.take(), nil)

	succeed(t, r.act("o5", protocol.KindStop))

	if stopped := r.runHooks("o6", protocol.SelectNamed, "tide"); stopped.Code != codeIdle {
		t.Fatalf("result = %+v", stopped)
	}

	// Files that a relocation or backup copies must not change, and the refusal has to leave the hold in place.
	r.push(protocol.Operation{ID: "o7", Kind: protocol.KindStop, Quiesce: true})
	succeed(t, r.result("o7"))

	for _, id := range []string{"o8", "o9"} {
		held := r.runHooks(id, protocol.SelectNamed, "tide")

		if held.Code != codeIdle || !strings.Contains(held.Message, "files are copied") {
			t.Fatalf("result = %+v", held)
		}
	}

	equal(t, "hooks", balancer.take(), nil)
}

func TestAFailedChangeHookKeepsTheFiles(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()

	hooks := balancer.tide(release.ModeAutomatic)
	succeed(t, r.deploy("o1", r.changing("r1", hooks, map[string]string{tideConfig: "1"})))
	balancer.respond(failing("tide"))

	result := r.sustain("o2", r.changing("r2", hooks, map[string]string{tideConfig: "2"}), true)
	succeed(t, result)
	equal(t, "outcomes", outcomes(result), []string{"tide failed 1"})
	equal(t, "pending", pending(result), []string{"tide failed"})

	if result.Instance.ReleaseID != "r2" || r.live("i1", tideConfig) != "2" {
		t.Fatalf("result = %+v", result)
	}

	// A command that runs hooks does fail, and neither the events nor the journal hold the secret.
	run := r.runHooks("o3", protocol.SelectPending)

	if run.Code != codeChange {
		t.Fatalf("result = %+v", run)
	}

	equal(t, "pending", pending(run), []string{"tide failed"})
	written, err := json.Marshal([]protocol.Result{result, run})

	if err != nil {
		t.Fatal(err)
	}

	journal, err := os.ReadDir(filepath.Join(r.directory, "journal"))

	if err == nil {
		for _, entry := range journal {
			content, _ := os.ReadFile(filepath.Join(r.directory, "journal", entry.Name()))
			written = append(written, content...)
		}
	}

	if strings.Contains(string(written)+r.logs.String(), "hunter2") {
		t.Fatalf("a secret leaked: %s", written)
	}
}

func TestAChangeHookCanReturnThePreviousFiles(t *testing.T) {
	r := newRig(t)
	balancer := newBalancer(r)
	r.start()

	hooks := balancer.tide(release.ModeAutomatic)
	hooks.Changes.Rules["early"] = balancer.rule("early", release.ModeAutomatic, -1, tideConfig)
	hooks.Changes.Rules["late"] = balancer.rule("late", release.ModeAutomatic, 9, tideConfig)
	strict := hooks.Changes.Rules["tide"]
	strict.OnFailure = release.FailureRollback
	hooks.Changes.Rules["tide"] = strict
	succeed(t, r.deploy("o1", r.changing("r1", hooks, map[string]string{tideConfig: "1"})))

	balancer.respond(func(phase string, _ *http.Request) (int, string) {
		if phase == "tide" && r.live("i1", tideConfig) == "2" {
			return http.StatusTeapot, ""
		}

		return http.StatusOK, ""
	})
	result := r.sustain("o2", r.changing("r2", hooks, map[string]string{tideConfig: "2"}), true)

	if result.Code != codeChange || !result.RolledBack || result.Instance.ReleaseID != "r1" {
		t.Fatalf("result = %+v", result)
	}

	if r.live("i1", tideConfig) != "1" {
		t.Fatal("the earlier file did not return")
	}

	equal(t, "what had begun runs again", balancer.take(), []string{"early", "tide", "early", "tide"})
	equal(t, "outcomes", outcomes(result), []string{"early succeeded 1", "tide failed 1", "late skipped 1"})
	r.steady("create one", "start one")
}

func TestAChangeHookThatTheAgentRefusesChangesNothing(t *testing.T) {
	r := newRig(t)
	r.start()

	program := release.ChangeHook{
		Hook:  release.Hook{Kind: release.HookCommand, Command: []string{"reload"}},
		Mode:  release.ModeAutomatic,
		Paths: []string{tideConfig},
	}
	hooks := release.Hooks{Changes: &release.ChangeHooks{Rules: map[string]release.ChangeHook{"tide": program}}}
	succeed(t, r.sustain("o1", r.changing("r1", release.Hooks{}, map[string]string{tideConfig: "1"}), true))
	result := r.sustain("o2", r.changing("r2", hooks, map[string]string{tideConfig: "2"}), true)

	if result.Code != codeRefused || r.live("i1", tideConfig) != "1" {
		t.Fatalf("result = %+v", result)
	}
}

func TestAnInterruptedChangeHookRunsAgainOnlyWhenRepeatable(t *testing.T) {
	for _, repeatable := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeatable=%t", repeatable), func(t *testing.T) {
			r := newRig(t)
			balancer := newBalancer(r)

			hooks := balancer.tide(release.ModeAutomatic)
			tide := hooks.Changes.Rules["tide"]
			tide.Repeatable = repeatable
			hooks.Changes.Rules["tide"] = tide

			var mutex sync.Mutex

			dead := false
			r.fault = func(step string) error {
				mutex.Lock()
				defer mutex.Unlock()

				if step == "hook:change" && len(balancer.peek()) > 0 {
					dead = true
				}

				if dead {
					return errors.New("the process has ended")
				}

				return nil
			}
			stop := r.start()
			succeed(t, r.deploy("o1", r.changing("r1", hooks, map[string]string{tideConfig: "1"})))
			balancer.note("armed")
			source := r.changing("r2", hooks, map[string]string{tideConfig: "2"})
			r.push(protocol.Operation{ID: "o2", Kind: protocol.KindDeploy, Running: true, Live: true, Release: source})
			r.until("the hook is interrupted", func() bool {
				mutex.Lock()
				defer mutex.Unlock()

				return dead
			})
			stop()
			r.plane.with(func() { delete(r.plane.results, "o2") })

			if err := os.RemoveAll(filepath.Join(r.directory, "outbox")); err != nil {
				t.Fatal(err)
			}

			balancer.take()
			r.fault = nil
			r.start()
			r.push(protocol.Operation{
				ID: "o2", Attempt: 2, Kind: protocol.KindDeploy, Running: true, Live: true, Release: source,
			})
			result := r.result("o2")
			succeed(t, result)

			if repeated := slices.Contains(balancer.take(), "tide"); repeated != repeatable {
				t.Fatalf("repeated = %t, result = %+v", repeated, result)
			}

			if repeatable {
				equal(t, "pending", pending(result), nil)

				return
			}

			equal(t, "pending", pending(result), []string{"tide interrupted"})
		})
	}
}
