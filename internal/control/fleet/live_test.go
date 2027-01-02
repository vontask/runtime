package fleet_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// follows answers for the policies: the patterns of a place are the path prefixes it applies by itself.
type follows struct {
	mutex  sync.Mutex
	places map[fleet.Place][]string
	owner  uuid.UUID
}

func (follows *follows) set(tenant *tenant, prefixes ...string) {
	follows.mutex.Lock()
	defer follows.mutex.Unlock()
	follows.owner, follows.places = tenant.id, map[fleet.Place][]string{}
	if len(prefixes) > 0 {
		follows.places[fleet.Place{Application: tenant.application, Environment: tenant.env}] = prefixes
	}
}

func (follows *follows) List(context.Context, database.Source) ([]uuid.UUID, error) {
	follows.mutex.Lock()
	defer follows.mutex.Unlock()
	if len(follows.places) == 0 {
		return nil, nil
	}
	return []uuid.UUID{follows.owner}, nil
}

func (follows *follows) Select(
	_ context.Context, _ database.Source, _ uuid.UUID, places []fleet.Place,
) (map[fleet.Place]fleet.Selector, error) {
	follows.mutex.Lock()
	defer follows.mutex.Unlock()
	selected := map[fleet.Place]fleet.Selector{}
	for _, place := range places {
		if prefixes := follows.places[place]; prefixes != nil {
			selected[place] = func(path string) bool {
				return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(path, prefix) })
			}
		}
	}
	return selected, nil
}

// stage is an application that runs its first published configuration while live application is on.
type stage struct {
	*tenant
	agent *machine
}

func newStage(t *testing.T, replicas int, governed bool) *stage {
	t.Helper()
	world := buildWorld(t, governed)
	made := &stage{tenant: world.main, agent: world.main.enrol(t, "one", 100*mebibyte)}
	made.agent.capabilities = []protocol.Capability{protocol.CapabilityLive}
	made.agent.report(t)
	made.publish(t, made.file("live/config.yml", "level: 1\n"), made.file("manual/plugin.yml", "level: 1\n"),
		object{"scopeId": made.application, "kind": "workload", "path": "workload",
			"workload": object{"image": "app:1"}})
	made.scale(t, replicas, max(replicas, 1))
	made.ordinary(t)
	world.follows.set(made.tenant, "live/")
	return made
}

func (stage *stage) file(path, text string) object {
	return object{"scopeId": stage.application, "kind": "file", "path": path, "file": object{"text": text}}
}

func (stage *stage) publish(t *testing.T, changes ...object) {
	t.Helper()
	draft := call[generated.Draft](t, stage.tenant, 201, http.MethodPost, "/drafts", object{"title": "Draft"})
	path := "/drafts/" + draft.ID.String()
	for _, change := range changes {
		call[any](t, stage.tenant, 200, http.MethodPut, path+"/changes", change)
	}
	call[any](t, stage.tenant, 201, http.MethodPost, path+"/publish", object{})
}

// ordinary releases the newest revision and deploys it as a person would.
func (stage *stage) ordinary(t *testing.T) generated.Deployment {
	t.Helper()
	made := call[generated.Release](t, stage.tenant, 201, http.MethodPost, "/releases",
		object{"applicationId": stage.application, "environmentId": stage.env})
	deployment := stage.deploy(t, made.ID)
	drain(t, stage.agent)
	return stage.expect(t, deployment.ID, generated.DeploymentStateSucceeded)
}

// tick is one pass of the loop, after everything that rests has become due again.
func (stage *stage) tick(t *testing.T) {
	t.Helper()
	stage.world.clock.advance(time.Minute)
	stage.agent.report(t)
	if err := stage.world.handler.ApplyRevisions(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (stage *stage) read(t *testing.T) generated.Target {
	t.Helper()
	path := "/applications/" + stage.application.String() + "/targets/" + stage.env.String()
	return call[generated.Target](t, stage.tenant, 200, http.MethodGet, path, nil)
}

func (stage *stage) state(t *testing.T, state generated.LiveApplicationState, code string) generated.LiveApplication {
	t.Helper()
	found := stage.read(t).Live
	if found == nil {
		t.Fatalf("live application is not recorded, want %s", state)
	}
	if found.State != state || text(found.Code) != code {
		t.Fatalf("live application is %s %q (%s), want %s %q",
			found.State, text(found.Code), text(found.Message), state, code)
	}
	return *found
}

func (stage *stage) deployments(t *testing.T) []generated.Deployment {
	t.Helper()
	return call[generated.DeploymentPage](t, stage.tenant, 200, http.MethodGet, "/deployments?limit=200", nil).Items
}

// live finishes one live operation and checks that the agent was told what it is.
func (stage *stage) live(t *testing.T) *protocol.Operation {
	t.Helper()
	operation := stage.agent.must(t)
	if !operation.Live || operation.Kind != protocol.KindDeploy {
		t.Fatalf("the operation is not live: %+v", operation)
	}
	stage.agent.succeed(t, operation)
	return operation
}

func TestBurstBecomesOneLiveDeployment(t *testing.T) {
	stage := newStage(t, 2, false)
	stage.tick(t)
	stage.state(t, "current", "")
	for _, level := range []string{"2", "3", "4"} {
		stage.publish(t, stage.file("live/config.yml", "level: "+level+"\n"))
	}

	// Two servers look at the same moment.
	other := newHandler(stage.world, stage.world.pool, nil)
	var group sync.WaitGroup
	for _, handler := range []*fleet.Handler{stage.world.handler, other, stage.world.handler, other} {
		group.Go(func() {
			if err := handler.ApplyRevisions(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	made := stage.deployments(t)
	if len(made) != 2 || !made[0].Live || made[1].Live || made[0].Author.Name != "Live changes" ||
		made[0].Author.Kind != "system" {
		t.Fatalf("unexpected deployments %+v", made)
	}
	applying := stage.state(t, "applying", "")
	if applying.DeploymentID == nil || *applying.DeploymentID != made[0].ID || applying.Revision != 5 {
		t.Fatalf("unexpected state %+v", applying)
	}
	digest := stage.live(t).Release.Manifest.Files[0].Digest
	if digest != release.HashContent([]byte("level: 4\n")) {
		t.Fatal("the deployment did not bring the newest revision")
	}
	stage.live(t)
	stage.expect(t, made[0].ID, generated.DeploymentStateSucceeded)

	// Nothing is left to do, however often somebody looks.
	for range 3 {
		stage.tick(t)
	}
	stage.state(t, "current", "")
	if len(stage.deployments(t)) != 2 {
		t.Fatal("live application deployed what was in place")
	}
	if count := query[int](t, stage.world, `SELECT count(*) FROM audits WHERE action IN
		('release.created', 'deployment.created', 'deployment.started') AND actor_name = 'Runtime Loop'`); count != 3 {
		t.Fatalf("%d audit records name live application", count)
	}
}

func TestOnlyFilesUnderThePolicyAreApplied(t *testing.T) {
	stage := newStage(t, 1, false)
	stage.tick(t)
	stage.publish(t, stage.file("live/config.yml", "level: 2\n"),
		object{"scopeId": stage.application, "kind": "workload", "path": "workload", "workload": object{"image": "app:2"}})
	stage.tick(t)
	stage.tick(t)
	if found := stage.state(t, "blocked", "restart_required"); found.Revision != 3 || text(found.Message) == "" {
		t.Fatalf("unexpected state %+v", found)
	}
	if count := query[int](t, stage.world, `SELECT count(*) FROM audits
		WHERE action = 'target.live_blocked' AND code = 'restart_required' AND outcome = 'denied'`); count != 1 {
		t.Fatalf("the refusal was recorded %d times", count)
	}
	if releases := query[int](t, stage.world, "SELECT count(*) FROM releases"); releases != 1 {
		t.Fatalf("a refused revision left %d releases", releases)
	}

	stage.ordinary(t)
	stage.tick(t)
	stage.state(t, "current", "")
	stage.publish(t, stage.file("live/config.yml", "level: 3\n"), stage.file("manual/plugin.yml", "level: 3\n"))
	stage.tick(t)
	if found := stage.state(t, "blocked", "path_manual"); text(found.Path) != "manual/plugin.yml" {
		t.Fatalf("unexpected state %+v", found)
	}
	if len(stage.deployments(t)) != 2 {
		t.Fatal("a refused revision was deployed")
	}

	// The application may hold a binary open, even one that is not in asset storage.
	stage.ordinary(t)
	stage.publish(t, object{"scopeId": stage.application, "kind": "file", "path": "live/plugin.bin",
		"file": object{"base64": "AAEC/w=="}})
	stage.tick(t)
	if found := stage.state(t, "blocked", "restart_required"); text(found.Path) != "live/plugin.bin" {
		t.Fatalf("unexpected state %+v", found)
	}

	// Without the policy the target behaves as if it had never had one.
	stage.world.follows.set(stage.tenant)
	stage.tick(t)
	if stage.read(t).Live != nil {
		t.Fatal("the state outlived its policy")
	}
}

func TestVariablesCountWhereTheyAreUsed(t *testing.T) {
	stage := newStage(t, 1, false)
	variable := func(name, value string) object {
		return object{"scopeId": stage.application, "kind": "variable", "path": name, "variable": object{"literal": value}}
	}
	stage.publish(t, variable("level", "1"), variable("mode", "a"),
		object{"scopeId": stage.application, "kind": "file", "path": "live/template.yml",
			"file": object{"text": "level: ${level}\n", "template": true}},
		object{"scopeId": stage.application, "kind": "workload", "path": "workload",
			"workload": object{"image": "app:1", "environment": object{"MODE": "${mode}"}}})
	stage.ordinary(t)
	stage.publish(t, variable("level", "2"))
	stage.tick(t)
	stage.state(t, "applying", "")
	stage.live(t)
	stage.publish(t, variable("mode", "b"))
	stage.tick(t)
	stage.state(t, "blocked", "restart_required")
}

func TestDecisionsOfPeopleAreKept(t *testing.T) {
	stage := newStage(t, 1, false)
	first := *stage.read(t).ActiveReleaseID
	stage.publish(t, stage.file("live/config.yml", "level: 2\n"))
	stage.tick(t)
	stage.live(t)
	stage.tick(t)
	stage.state(t, "current", "")

	// Somebody returns to the first release. It stays until configuration for this application changes again.
	stage.deploy(t, first)
	if operation := stage.agent.must(t); operation.Live {
		t.Fatal("an ordinary deployment was marked as live")
	} else {
		stage.agent.succeed(t, operation)
	}
	stage.tick(t)
	stage.state(t, "paused", "deployment_succeeded")
	stage.publish(t, object{"scopeId": stage.scope(t, "neighbour"), "kind": "file", "path": "live/config.yml",
		"file": object{"text": "level: 9\n"}})
	stage.tick(t)
	stage.tick(t)
	stage.state(t, "paused", "deployment_succeeded")
	if *stage.read(t).ActiveReleaseID != first {
		t.Fatal("live application replaced a rollback")
	}
	stage.publish(t, stage.file("live/config.yml", "level: 3\n"))
	stage.tick(t)
	stage.live(t)
	if *stage.read(t).ActiveReleaseID == first {
		t.Fatal("a newer revision was not applied")
	}

	// A failure is not repeated, and the next revision is another attempt.
	stage.publish(t, stage.file("live/config.yml", "level: broken\n"))
	stage.tick(t)
	stage.agent.fail(t, stage.agent.must(t), "validation_failed", "no")
	for range 3 {
		stage.tick(t)
	}
	stage.state(t, "paused", "deployment_failed")
	if stage.agent.claim(t) != nil {
		t.Fatal("a failed revision was tried again")
	}
	stage.publish(t, stage.file("live/config.yml", "level: 4\n"))
	stage.tick(t)
	stage.live(t)
}

func TestReversalOfALiveDeploymentIsLive(t *testing.T) {
	stage := newStage(t, 2, false)
	stage.publish(t, object{"scopeId": stage.application, "kind": "workload", "path": "workload",
		"workload": object{"image": "app:1", "rollout": object{"rollback": true}}})
	stage.ordinary(t)
	before := *stage.read(t).ActiveReleaseID
	stage.publish(t, stage.file("live/config.yml", "level: broken\n"))
	stage.tick(t)
	stage.live(t)
	stage.agent.fail(t, stage.agent.must(t), "validation_failed", "no")
	if last := stage.deployments(t)[0]; last.RollbackOf == nil || !last.Live || last.ReleaseID != before {
		t.Fatalf("unexpected deployment %+v", last)
	}
	for operation := stage.agent.claim(t); operation != nil; operation = stage.agent.claim(t) {
		if !operation.Live {
			t.Fatal("the reversal would restart the application")
		}
		stage.agent.succeed(t, operation)
	}
	stage.expect(t, stage.deployments(t)[0].ID, generated.DeploymentStateSucceeded)
	stage.tick(t)
	stage.state(t, "paused", "deployment_failed")
}

func TestLiveDeploymentWaitsForApproval(t *testing.T) {
	stage := newStage(t, 1, true)
	first := *stage.read(t).ActiveReleaseID
	stage.world.gate.set(fleet.DecisionHold, nil)
	stage.publish(t, stage.file("live/config.yml", "level: 2\n"))
	stage.tick(t)
	waiting := stage.state(t, "waiting", "approval_required")
	stage.tick(t)
	stage.publish(t, object{"scopeId": stage.scope(t, "neighbour"), "kind": "file", "path": "a.yml",
		"file": object{"text": "a"}})
	stage.tick(t)
	if again := stage.state(t, "waiting", "approval_required"); *again.DeploymentID != *waiting.DeploymentID {
		t.Fatal("an unrelated revision replaced the deployment")
	}
	stage.publish(t, stage.file("live/config.yml", "level: 3\n"))
	stage.tick(t)
	newer := stage.state(t, "waiting", "approval_required")
	stage.expect(t, *waiting.DeploymentID, generated.DeploymentStateCancelled)
	if stage.agent.claim(t) != nil {
		t.Fatal("work was issued without approval")
	}

	// Another deployment changes what the waiting one was compared with.
	stage.world.gate.set(fleet.DecisionAllow, nil)
	stage.publish(t, object{"scopeId": stage.application, "kind": "workload", "path": "workload",
		"workload": object{"image": "app:2"}})
	stage.ordinary(t)
	if err := stage.start(t, *newer.DeploymentID); err == nil || !strings.Contains(err.Error(), "deployment_outdated") &&
		!strings.Contains(err.Error(), "Another deployment") {
		t.Fatalf("the outdated deployment started: %v", err)
	}
	stage.tick(t)
	stage.state(t, "current", "")
	stage.expect(t, *newer.DeploymentID, generated.DeploymentStateCancelled)

	// A rollback while one waits is the newer decision, so the waiting one goes.
	latest := *stage.read(t).ActiveReleaseID
	stage.world.gate.set(fleet.DecisionHold, nil)
	stage.publish(t, stage.file("live/config.yml", "level: 3b\n"))
	stage.tick(t)
	pending := stage.state(t, "waiting", "approval_required")
	stage.world.gate.set(fleet.DecisionAllow, nil)
	stage.deploy(t, first)
	drain(t, stage.agent)
	stage.tick(t)
	stage.state(t, "paused", "deployment_succeeded")
	stage.expect(t, *pending.DeploymentID, generated.DeploymentStateCancelled)
	stage.deploy(t, latest)
	drain(t, stage.agent)

	// Rejecting it is a decision about this configuration.
	stage.world.gate.set(fleet.DecisionHold, nil)
	stage.publish(t, stage.file("live/config.yml", "level: 4\n"))
	stage.tick(t)
	held := stage.state(t, "waiting", "approval_required")
	call[any](t, stage.tenant, 202, http.MethodPost, "/deployments/"+held.DeploymentID.String()+"/cancel", nil)
	stage.tick(t)
	stage.state(t, "paused", "deployment_cancelled")

	stage.world.gate.set(fleet.DecisionRefuse, nil)
	stage.publish(t, stage.file("live/config.yml", "level: 5\n"))
	stage.tick(t)
	stage.state(t, "blocked", "deployment_refused")
	stage.world.gate.set(fleet.DecisionAllow, nil)
	stage.tick(t)
	stage.live(t)
}

func TestLiveDeploymentNeedsReadyInstancesAndAgents(t *testing.T) {
	stage := newStage(t, 1, false)
	stage.agent.capabilities = nil
	stage.agent.report(t)
	stage.publish(t, stage.file("live/config.yml", "level: 2\n"))
	stage.tick(t)
	stage.state(t, "blocked", "agent_unsupported")
	stage.agent.capabilities = []protocol.Capability{protocol.CapabilityLive}

	id := stage.instances(t)[0].ID.String()
	seen := stage.agent.instances[id]
	seen.Ready = false
	stage.agent.instances[id] = seen
	stage.tick(t)
	stage.state(t, "waiting", "instance_unavailable")

	// A stopped instance takes the files and stays stopped.
	call[any](t, stage.tenant, 202, http.MethodPost, "/instances/"+id+"/commands", object{"action": "stop"})
	drain(t, stage.agent)
	stage.tick(t)
	if operation := stage.live(t); operation.Running {
		t.Fatal("a live deployment starts a stopped instance")
	}
	stage.tick(t)
	stage.state(t, "current", "")

	stage.world.exec(t, "UPDATE environments SET archived_at = now() WHERE id = $1", stage.env)
	stage.publish(t, stage.file("live/config.yml", "level: 3\n"))
	stage.tick(t)
	if stage.read(t).Live != nil || len(stage.deployments(t)) != 2 {
		t.Fatal("live application goes on in an archived environment")
	}
}

func TestLiveApplicationNeverComesFirst(t *testing.T) {
	stage := newStage(t, 1, false)
	other := stage.scope(t, "fresh")
	stage.target(t, other, object{"replicas": 1})
	fresh := &tenant{world: stage.world, id: stage.id, user: stage.user, application: other, env: stage.env}
	stage.world.follows.set(fresh, "")
	stage.publish(t, object{"scopeId": other, "kind": "file", "path": "a.yml", "file": object{"text": "a"}})
	stage.tick(t)
	path := "/applications/" + other.String() + "/targets/" + stage.env.String()
	found := call[generated.Target](t, stage.tenant, 200, http.MethodGet, path, nil).Live
	if found == nil || found.State != "waiting" || text(found.Code) != "release_missing" {
		t.Fatalf("unexpected state %+v", found)
	}
}

func TestSuspensionStopsLiveApplication(t *testing.T) {
	stage := newStage(t, 1, false)
	suspend := func(value string) {
		t.Helper()
		_, err := stage.world.pool.Exec(t.Context(), `
			INSERT INTO loop_targets (workspace_id, application_id, environment_id) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, stage.id, stage.application, stage.env)
		if err == nil {
			_, err = stage.world.pool.Exec(t.Context(), `UPDATE loop_targets t SET `+value+` WHERE application_id = $1`,
				stage.application)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	suspend(`suspended_at = now(), suspension_code = 'loss', suspension_missing = 5, suspension_managed = 6,
		suspension_message = 'Files are missing.', suspension_instance_id = (
			SELECT id FROM instances WHERE application_id = t.application_id LIMIT 1)`)
	stage.publish(t, stage.file("live/config.yml", "level: 2\n"))
	stage.tick(t)
	stage.state(t, generated.LiveApplicationStateBlocked, "loop_suspended")
	if count := len(stage.deployments(t)); count != 1 {
		t.Fatalf("%d deployments while Loop is suspended, want the first one only", count)
	}
	suspend(`suspended_at = NULL, suspension_code = NULL, suspension_missing = NULL, suspension_managed = NULL,
		suspension_message = NULL, suspension_instance_id = NULL`)
	stage.tick(t)
	stage.state(t, generated.LiveApplicationStateApplying, "")
}
