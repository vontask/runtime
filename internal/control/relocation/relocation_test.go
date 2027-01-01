package relocation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	remove = http.MethodDelete

	sourceName = "source"
	destName   = "destination"

	patience = 90 * time.Second
)

type object = map[string]any

// memoryProvider is a lifecycle provider for one agent. It records starts, stops and running state without a container
// engine, while the real agent executor, transfer executor, and control-plane handlers do all the work.
type memoryProvider struct {
	mutex      sync.Mutex
	owner      string
	instances  map[string]*memoryInstance
	starts     map[string]int
	startCalls map[string]int
	stopCalls  map[string]int
	history    []string
	counter    int
	failStops  int
	failStarts int
	onStop     func()
}

type memoryInstance struct {
	spec    agent.Spec
	digest  string
	running bool
	process int
	started time.Time
}

func newMemoryProvider() *memoryProvider {
	return &memoryProvider{
		instances: map[string]*memoryInstance{}, starts: map[string]int{}, startCalls: map[string]int{},
		stopCalls: map[string]int{},
	}
}

func (*memoryProvider) Name() string { return "memory" }

func (*memoryProvider) Capabilities() []protocol.Capability {
	return []protocol.Capability{
		protocol.CapabilityFiles, protocol.CapabilityLifecycle, protocol.CapabilityResources,
		protocol.CapabilityVolumes, protocol.CapabilityPorts,
	}
}

func (provider *memoryProvider) Attach(owner string) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	provider.owner = owner
}

func (*memoryProvider) Check(release.Manifest) error { return nil }

func (*memoryProvider) Probe(context.Context) (release.Resources, error) {
	return release.Resources{MemoryBytes: 2 << 30, CPUMillis: 200000}, nil
}

func (provider *memoryProvider) observation(item *memoryInstance) agent.Observation {
	state := protocol.StateStopped

	if item.running {
		state = protocol.StateRunning
	}

	started := item.started

	return agent.Observation{
		Exists: true, Owner: provider.owner, State: state, Process: fmt.Sprint(item.process), Digest: item.digest,
		Started: &started, Ports: item.spec.Workload.Ports,
	}
}

func (provider *memoryProvider) List(context.Context) (map[string]agent.Observation, error) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	found := make(map[string]agent.Observation, len(provider.instances))

	for id, item := range provider.instances {
		found[id] = provider.observation(item)
	}

	return found, nil
}

func (provider *memoryProvider) Observe(_ context.Context, instance string) (agent.Observation, error) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	if item := provider.instances[instance]; item != nil {
		return provider.observation(item), nil
	}

	return agent.Observation{State: protocol.StateStopped}, nil
}

func (*memoryProvider) Prepare(context.Context, agent.Spec) error { return nil }

func (provider *memoryProvider) Ensure(_ context.Context, spec agent.Spec) error {
	digest, err := spec.Digest()

	if err != nil {
		return err
	}

	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	item := provider.instances[spec.Instance]

	if item == nil {
		provider.instances[spec.Instance] = &memoryInstance{spec: spec, digest: digest}
		provider.history = append(provider.history, "create "+spec.Instance)

		return nil
	}

	if item.digest != digest {
		item.running = false
	}

	item.spec, item.digest = spec, digest

	return nil
}

func (provider *memoryProvider) Start(_ context.Context, instance string) error {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	item := provider.instances[instance]

	if item == nil {
		return errors.New("no instance")
	}

	provider.startCalls[instance]++

	if provider.failStarts > 0 {
		provider.failStarts--

		return errors.New("injected start failure")
	}

	if !item.running {
		provider.counter++
		item.running, item.process, item.started = true, provider.counter, time.Now()
		provider.starts[instance]++
		provider.history = append(provider.history, "start "+instance)
	}

	return nil
}

func (provider *memoryProvider) Stop(_ context.Context, instance string) error {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	provider.stopCalls[instance]++

	if provider.failStops > 0 {
		provider.failStops--

		return errors.New("injected stop failure")
	}

	if item := provider.instances[instance]; item != nil && item.running {
		item.running = false
		provider.history = append(provider.history, "stop "+instance)
	}

	hook := provider.onStop
	if hook != nil {
		hook()
	}

	return nil
}

func (*memoryProvider) Ready(context.Context, agent.Spec, agent.Observation) error { return nil }

func (provider *memoryProvider) Remove(_ context.Context, instance string) error {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	delete(provider.instances, instance)
	provider.history = append(provider.history, "remove "+instance)

	return nil
}

func (provider *memoryProvider) running(instance uuid.UUID) bool {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	item := provider.instances[instance.String()]

	return item != nil && item.running
}

func (provider *memoryProvider) startCount(instance uuid.UUID) (starts int, calls int) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	return provider.starts[instance.String()], provider.startCalls[instance.String()]
}

func (provider *memoryProvider) injectStopFailure() {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()

	provider.failStops = 1
}

// fixture is a real control plane with two real agents enrolled on it.
type fixture struct {
	t *testing.T

	control *controltest.Control
	root    *controltest.Caller
	prefix  string

	application generated.Scope
	environment generated.Environment
	release     generated.Release

	source      *memoryProvider
	sourceDir   string
	sourceToken string
	sourceID    uuid.UUID
	stopSource  func()

	dest      *memoryProvider
	destDir   string
	destToken string
	destID    uuid.UUID
	stopDest  func()

	instance uuid.UUID

	// imports lists the directories that agents may import from.
	imports []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	return newFixtureWith(t)
}

func newFixtureWith(t *testing.T, options ...func(*settings.Settings)) *fixture {
	t.Helper()

	found := &fixture{t: t, control: controltest.Start(t, options...)}
	found.root = found.control.Setup(t)
	workspace, prefix := controltest.Tenant(t, found.root, "main")
	found.prefix = prefix

	found.application = controltest.Expect[generated.Scope](t, found.root, 201, post, prefix+"/scopes",
		object{"parentId": workspace.RootScopeID, "kind": "application", "slug": "app", "name": "App"})
	found.environment = controltest.Expect[generated.Environment](t, found.root, 201, post, prefix+"/environments",
		object{"slug": "live", "name": "Live"})
	found.release = found.publishRelease()
	return found
}

func (found *fixture) publishRelease() generated.Release {
	found.t.Helper()

	draft := controltest.Expect[generated.Draft](found.t, found.root, 201, post, found.prefix+"/drafts",
		object{"title": "Base"})
	path := found.prefix + "/drafts/" + draft.ID.String()
	controltest.Expect[any](found.t, found.root, 200, put, path+"/changes", object{
		"scopeId": found.application.ID, "kind": "workload", "path": "workload",
		"workload": object{
			"image": "memory:test", "mount": "/data",
			"volumes": []object{{"name": "data", "mount": "/var/lib/data"}},
		},
	})
	controltest.Expect[any](found.t, found.root, 201, post, path+"/publish", object{})

	return controltest.Expect[generated.Release](found.t, found.root, 201, post, found.prefix+"/releases",
		object{"applicationId": found.application.ID, "environmentId": found.environment.ID})
}

func (found *fixture) enrol(name string) (uuid.UUID, string) {
	found.t.Helper()

	created := controltest.Expect[generated.EnrolmentCreated](found.t, found.root, 201, post,
		found.prefix+"/enrolments", object{"name": name})

	return created.Enrolment.ID, created.Token
}

func (found *fixture) startAgent(name, token, directory string, provider *memoryProvider) func() {
	found.t.Helper()

	process, err := agent.New(agent.Settings{
		Address: found.control.URL, Token: token, Directory: directory, Name: name,
		Providers: []agent.Provider{provider}, Substitute: resolve.Substitute, Grace: time.Second,
		Concurrency: 4, Transfers: 4, Imports: found.imports,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	if err != nil {
		found.t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- process.Run(ctx) }()

	var once sync.Once

	stop := func() {
		once.Do(func() {
			cancel()

			if err := <-done; err != nil {
				found.t.Errorf("agent %s: %v", name, err)
			}
		})
	}

	found.t.Cleanup(stop)
	return stop
}

func (found *fixture) awaitAgent(name string) uuid.UUID {
	found.t.Helper()

	var id uuid.UUID

	await(found.t, "agent "+name+" to report with transfers", func() bool {
		err := found.control.Pool.QueryRow(found.t.Context(), `
			SELECT id FROM agents
			WHERE workspace_id = $1 AND name = $2 AND revoked_at IS NULL
				AND reported_at > now() - interval '30 seconds' AND 'transfers' = ANY (capabilities)
				AND report_sequence > 0
			ORDER BY created_at DESC LIMIT 1`, found.controlTenant(), name).Scan(&id)

		return err == nil
	})

	return id
}

func (found *fixture) controlTenant() uuid.UUID {
	found.t.Helper()

	var workspace uuid.UUID

	if err := found.control.Pool.QueryRow(found.t.Context(), `
		SELECT workspace_id FROM scopes WHERE id = $1`, found.application.ID).Scan(&workspace); err != nil {
		found.t.Fatal(err)
	}

	return workspace
}

// deployOnSource places the first instance on the only enrolled agent, then enrolls the destination.
func (found *fixture) deployOnSource() {
	found.t.Helper()

	_, found.sourceToken = found.enrol(sourceName)
	found.source = newMemoryProvider()
	found.sourceDir = found.t.TempDir()
	found.stopSource = found.startAgent(sourceName, found.sourceToken, found.sourceDir, found.source)
	found.sourceID = found.awaitAgent(sourceName)

	controltest.Expect[generated.Target](found.t, found.root, 200, put,
		found.prefix+"/applications/"+found.application.ID.String()+"/targets/"+found.environment.ID.String(),
		object{"replicas": 1, "provider": "memory"})

	deployment := controltest.Expect[generated.Deployment](found.t, found.root, 201, post, found.prefix+"/deployments",
		object{"releaseId": found.release.ID})

	await(found.t, "the deployment to succeed", func() bool {
		state, err := query[string](found.t, found.control, "SELECT state FROM deployments WHERE id = $1", deployment.ID)

		return err == nil && state == "succeeded"
	})

	if err := found.control.Pool.QueryRow(found.t.Context(), `
		SELECT id FROM instances WHERE application_id = $1 AND environment_id = $2 AND removed_at IS NULL`,
		found.application.ID, found.environment.ID).Scan(&found.instance); err != nil {
		found.t.Fatal(err)
	}

	_, found.destToken = found.enrol(destName)
	found.dest = newMemoryProvider()
	found.destDir = found.t.TempDir()
	found.stopDest = found.startAgent(destName, found.destToken, found.destDir, found.dest)
	found.destID = found.awaitAgent(destName)
}

// seedData writes one file and one volume file on the source machine.
func (found *fixture) seedData(level, rows []byte) {
	found.t.Helper()

	writeFile(found.t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "world", "level.dat"), level)
	writeFile(found.t, filepath.Join(found.sourceDir, "volumes", found.instance.String(), "data", "db.bin"), rows)
}

func (found *fixture) createMigration(body object) generated.InstanceMigration {
	found.t.Helper()

	return controltest.Expect[generated.InstanceMigration](found.t, found.root, 201, post,
		found.prefix+"/instance-migrations", body)
}

func (found *fixture) migration(id uuid.UUID) generated.InstanceMigration {
	found.t.Helper()

	return controltest.Expect[generated.InstanceMigration](found.t, found.root, 200, get,
		found.prefix+"/instance-migrations/"+id.String(), nil)
}

func (found *fixture) waitMigration(id uuid.UUID, states ...generated.InstanceMigrationState) generated.InstanceMigration {
	found.t.Helper()

	var foundMigration generated.InstanceMigration

	await(found.t, "migration to reach "+fmt.Sprint(states), func() bool {
		foundMigration = found.migration(id)

		for _, state := range states {
			if foundMigration.State == state {
				return true
			}
		}

		return false
	})

	return foundMigration
}

func (found *fixture) instanceRow(id uuid.UUID) (agentID uuid.UUID, placement int64, running bool) {
	found.t.Helper()

	if err := found.control.Pool.QueryRow(found.t.Context(), `
		SELECT agent_id, placement, desired_running FROM instances WHERE id = $1`, id).
		Scan(&agentID, &placement, &running); err != nil {
		found.t.Fatal(err)
	}

	return agentID, placement, running
}

func (found *fixture) moved() []generated.MovedData {
	found.t.Helper()

	page := controltest.Expect[generated.RetainedDataPage](found.t, found.root, 200, get,
		found.prefix+"/retained-data", nil)

	if page.Moved == nil {
		found.t.Fatal("the first page lacks moved data")
	}

	return *page.Moved
}

func TestRelocationBetweenRealAgentsLeavesSourceUsableAndDeletesMovedData(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	level := []byte("level-data-from-source")
	rows := []byte("rows-from-source")
	found.seedData(level, rows)

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})

	started := found.waitMigration(created.ID, generated.InstanceMigrationStateStarted)
	if started.SwitchedAt == nil || started.AcceptedAt != nil {
		t.Fatalf("relocation state: %+v", started)
	}

	if agentID, placement, running := found.instanceRow(found.instance); agentID != found.destID ||
		placement != 2 || !running {
		t.Fatalf("instance is on %s at placement %d, running=%v", agentID, placement, running)
	}

	// One writer: the source stopped, the destination started once, and the source never started again.
	if found.source.running(found.instance) {
		t.Fatal("the source is still running after cutover")
	}

	if !found.dest.running(found.instance) {
		t.Fatal("the destination is not running after cutover")
	}

	if starts, calls := found.source.startCount(found.instance); starts != 1 || calls != 1 {
		t.Fatalf("source starts=%d calls=%d, want exactly the initial start", starts, calls)
	}

	if starts, calls := found.dest.startCount(found.instance); starts != 1 || calls != 1 {
		t.Fatalf("destination starts=%d calls=%d, want one", starts, calls)
	}

	// The destination holds the copied files and volumes.
	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "world", "level.dat"), level)
	assertFile(t, filepath.Join(found.destDir, "volumes", found.instance.String(), "data", "db.bin"), rows)

	// The source learns of the fence from its report, sets the old data aside, and reports its size.
	await(t, "the moved data to be reported", func() bool {
		items := found.moved()

		if len(items) != 1 {
			return false
		}

		entry := items[0]

		return entry.InstanceID == found.instance && entry.AgentID == found.sourceID && entry.Placement == 1 &&
			entry.FilesBytes != nil && *entry.FilesBytes == int64(len(level)) && len(entry.Volumes) == 1 &&
			entry.Volumes[0].Name == "data" && entry.Volumes[0].Bytes != nil &&
			*entry.Volumes[0].Bytes == int64(len(rows)) && entry.AcceptedAt == nil
	})

	// The source keeps the old placement's data under a separate moved directory.
	assertFile(t, filepath.Join(found.sourceDir, "moved", found.instance.String(), "1", "instance", "files", "world", "level.dat"), level)
	assertFile(t, filepath.Join(found.sourceDir, "moved", found.instance.String(), "1", "volumes", "data", "db.bin"), rows)

	if _, err := os.Stat(filepath.Join(found.sourceDir, "instances", found.instance.String())); !os.IsNotExist(err) {
		t.Fatalf("the old instance directory remains on the source: %v", err)
	}

	if _, calls := found.source.startCount(found.instance); calls != 1 {
		t.Fatalf("the source was started again after its fence: %d calls", calls)
	}

	// Accepting starts retention and makes deletion possible without confirmation.
	accepted := controltest.Expect[generated.InstanceMigration](t, found.root, 200, post,
		found.prefix+"/instance-migrations/"+created.ID.String()+"/accept", nil)

	if accepted.State != generated.InstanceMigrationStateAccepted || accepted.AcceptedAt == nil {
		t.Fatalf("accepted: %+v", accepted)
	}

	await(t, "moved data to record acceptance", func() bool {
		items := found.moved()

		return len(items) == 1 && items[0].AcceptedAt != nil
	})

	// Stop the source agent before queuing the erasure, then start it again so the detached erasure resumes.
	found.stopSource()

	deleted := controltest.Expect[generated.Operation](t, found.root, 202, remove,
		found.prefix+"/retained-data/"+found.instance.String()+"?agentId="+found.sourceID.String()+"&placement=1", nil)

	if deleted.Kind != generated.OperationKindErase {
		t.Fatalf("queued operation: %+v", deleted)
	}

	// The source agent is stopped and joined, so only a queued operation can remain. No other worker may erase the data.
	state, err := query[string](t, found.control, "SELECT state FROM operations WHERE id = $1", deleted.ID)

	if err != nil || state != "queued" {
		t.Fatalf("erasure without its agent is %q, %v", state, err)
	}

	if _, err := os.Stat(filepath.Join(found.sourceDir, "moved", found.instance.String(), "1")); err != nil {
		t.Fatalf("moved data vanished while the source agent was away: %v", err)
	}

	found.stopSource = found.startAgent(sourceName, "", found.sourceDir, found.source)

	await(t, "the detached erasure to finish after the agent returns", func() bool {
		state, err := query[string](t, found.control, "SELECT state FROM operations WHERE id = $1", deleted.ID)

		return err == nil && state == "succeeded"
	})

	if _, err := os.Stat(filepath.Join(found.sourceDir, "moved", found.instance.String())); !os.IsNotExist(err) {
		t.Fatalf("moved data remains after erasure: %v", err)
	}

	if items := found.moved(); len(items) != 0 {
		t.Fatalf("moved data still listed: %+v", items)
	}

	// The destination's live data was never touched by the erasure on the former agent.
	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "world", "level.dat"), level)
	assertFile(t, filepath.Join(found.destDir, "volumes", found.instance.String(), "data", "db.bin"), rows)
	if _, err := os.Stat(filepath.Join(found.destDir, "moved")); !os.IsNotExist(err) {
		t.Fatalf("moved data appeared on the destination: %v", err)
	}
}

func TestRetentionRuleDeletesMovedDataThroughRealAgent(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	found.seedData([]byte("rule-level"), []byte("rule-rows"))

	rule := controltest.Expect[generated.MovedDataRetention](t, found.root, 200, put,
		found.prefix+"/retained-data/retention", object{"days": 1})

	if rule.Days == nil || *rule.Days != 1 {
		t.Fatalf("rule: %+v", rule)
	}

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})
	found.waitMigration(created.ID, generated.InstanceMigrationStateStarted)

	await(t, "moved data to be reported", func() bool {
		return len(found.moved()) == 1
	})

	controltest.Expect[generated.InstanceMigration](t, found.root, 200, post,
		found.prefix+"/instance-migrations/"+created.ID.String()+"/accept", nil)

	// Move the acceptance time past the retention period without waiting a day.
	if _, err := found.control.Pool.Exec(t.Context(), `
		UPDATE moved_data SET accepted_at = now() - interval '2 days' WHERE instance_id = $1`,
		found.instance); err != nil {
		t.Fatal(err)
	}

	await(t, "the server to queue the expired deletion and the real agent to perform it", func() bool {
		if len(found.moved()) != 0 {
			return false
		}

		_, err := os.Stat(filepath.Join(found.sourceDir, "moved", found.instance.String()))

		return os.IsNotExist(err)
	})

	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "world", "level.dat"), []byte("rule-level"))
	assertFile(t, filepath.Join(found.destDir, "volumes", found.instance.String(), "data", "db.bin"), []byte("rule-rows"))
}

func TestRelocationStopFailureRestoresSourceAndOtherWorkContinues(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	found.seedData([]byte("level"), []byte("rows"))
	found.source.injectStopFailure()

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})

	failed := found.waitMigration(created.ID, generated.InstanceMigrationStateFailed)

	if failed.Code == nil || *failed.Code == "" || failed.SwitchedAt != nil {
		t.Fatalf("failed relocation: %+v", failed)
	}

	if agentID, placement, running := found.instanceRow(found.instance); agentID != found.sourceID ||
		placement != 1 || !running {
		t.Fatalf("source after failure is on %s at placement %d, running=%v", agentID, placement, running)
	}

	if !found.source.running(found.instance) {
		t.Fatal("the source application is not running after the failed relocation")
	}

	if found.dest.running(found.instance) {
		t.Fatal("the destination ran the instance after a failed stop")
	}

	if starts, _ := found.dest.startCount(found.instance); starts != 0 {
		t.Fatalf("destination started %d times", starts)
	}

	// The source still accepts normal commands after the failure.
	if starts, _ := found.source.startCount(found.instance); starts != 1 {
		t.Fatalf("source started %d times before the recovery command", starts)
	}

	commandPath := found.prefix + "/instances/" + found.instance.String() + "/commands"
	controltest.Expect[generated.Operation](t, found.root, 202, post, commandPath, object{"action": "restart"})

	await(t, "the source to restart after recovery", func() bool {
		starts, _ := found.source.startCount(found.instance)

		return starts == 2 && found.source.running(found.instance)
	})

	if items := found.moved(); len(items) != 0 {
		t.Fatalf("a failed relocation recorded moved data: %+v", items)
	}

	if _, err := os.Stat(filepath.Join(found.sourceDir, "moved")); !os.IsNotExist(err) {
		t.Fatalf("a failed relocation moved source data: %v", err)
	}

	assertFile(t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "world", "level.dat"), []byte("level"))
}

func TestCloneBetweenRealAgentsDoesNotStopSource(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	level := []byte("clone-level")
	rows := []byte("clone-rows")
	found.seedData(level, rows)

	created := found.createMigration(object{
		"kind": "clone", "instanceId": found.instance, "targetAgentId": found.destID, "name": "copy",
	})

	completed := found.waitMigration(created.ID, generated.InstanceMigrationStateAccepted)
	if completed.TargetInstanceID == found.instance || completed.AcceptedAt == nil {
		t.Fatalf("clone record: %+v", completed)
	}

	cloneID := completed.TargetInstanceID

	if agentID, placement, running := found.instanceRow(found.instance); agentID != found.sourceID ||
		placement != 1 || !running {
		t.Fatalf("source after clone is on %s at placement %d, running=%v", agentID, placement, running)
	}

	if agentID, placement, running := found.instanceRow(cloneID); agentID != found.destID ||
		placement != 1 || !running {
		t.Fatalf("clone is on %s at placement %d, running=%v", agentID, placement, running)
	}

	if !found.source.running(found.instance) {
		t.Fatal("the source stopped for a clone")
	}

	if starts, calls := found.source.startCount(found.instance); starts != 1 || calls != 1 {
		t.Fatalf("source starts=%d calls=%d during clone", starts, calls)
	}

	if !found.dest.running(cloneID) {
		t.Fatal("the clone is not running")
	}

	if starts, calls := found.dest.startCount(cloneID); starts != 1 || calls != 1 {
		t.Fatalf("clone starts=%d calls=%d", starts, calls)
	}

	if replicas, err := query[int](t, found.control, `
		SELECT replicas FROM targets WHERE application_id = $1 AND environment_id = $2`,
		found.application.ID, found.environment.ID); err != nil || replicas != 2 {
		t.Fatalf("target replicas = %d, %v", replicas, err)
	}

	assertFile(t, filepath.Join(found.destDir, "instances", cloneID.String(), "files", "world", "level.dat"), level)
	assertFile(t, filepath.Join(found.destDir, "volumes", cloneID.String(), "data", "db.bin"), rows)
	assertFile(t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "world", "level.dat"), level)
	assertFile(t, filepath.Join(found.sourceDir, "volumes", found.instance.String(), "data", "db.bin"), rows)

	if items := found.moved(); len(items) != 0 {
		t.Fatalf("a clone recorded moved data: %+v", items)
	}

	if _, err := os.Stat(filepath.Join(found.sourceDir, "moved")); !os.IsNotExist(err) {
		t.Fatalf("a clone moved source data aside: %v", err)
	}
}

func TestRelocationCopiesChangesMadeWhileRunningAndFinalPassIsIncremental(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	level := []byte("level-before-stop")
	rows := []byte("rows-before-stop")
	found.seedData(level, rows)
	large := bytes.Repeat([]byte("unchanged-"), 8192)
	writeFile(t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "large.bin"), large)
	writeFile(t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "removed.txt"), []byte("remove"))
	found.source.onStop = func() {
		writeFile(t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "world", "level.dat"),
			[]byte("level-changed-while-running"))
		writeFile(t, filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "new.txt"),
			[]byte("created-while-running"))
		_ = os.Remove(filepath.Join(found.sourceDir, "instances", found.instance.String(), "files", "removed.txt"))
		writeFile(t, filepath.Join(found.sourceDir, "volumes", found.instance.String(), "data", "db.bin"),
			[]byte("rows-changed-while-running"))
	}

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})
	started := found.waitMigration(created.ID, generated.InstanceMigrationStateStarted)
	if started.ListDigest == nil || *started.ListDigest == "" || started.Entries == nil || *started.Entries == 0 ||
		started.Bytes == nil || *started.Bytes <= 0 || started.FinalTransferID == nil || started.TransferID == nil {
		t.Fatalf("verified summary: %+v", started)
	}

	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "world", "level.dat"),
		[]byte("level-changed-while-running"))
	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "new.txt"),
		[]byte("created-while-running"))
	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "large.bin"), large)
	assertFile(t, filepath.Join(found.destDir, "volumes", found.instance.String(), "data", "db.bin"),
		[]byte("rows-changed-while-running"))
	if _, err := os.Stat(filepath.Join(found.destDir, "instances", found.instance.String(), "files", "removed.txt")); !os.IsNotExist(err) {
		t.Fatalf("removed file reached the destination: %v", err)
	}

	// The final pass carried only changed and new files, not the large unchanged one.
	initialSize, err := query[int64](t, found.control, "SELECT size FROM transfers WHERE id = $1", *started.TransferID)
	if err != nil {
		t.Fatal(err)
	}
	finalSize, err := query[int64](t, found.control, "SELECT size FROM transfers WHERE id = $1", *started.FinalTransferID)
	if err != nil {
		t.Fatal(err)
	}
	if finalSize >= initialSize-int64(len(large))/2 {
		t.Fatalf("initial transfer %d bytes, final %d bytes: the final pass did not reuse unchanged content", initialSize, finalSize)
	}

	if starts, calls := found.source.startCount(found.instance); starts != 1 || calls != 1 {
		t.Fatalf("source starts=%d calls=%d, want only the initial start", starts, calls)
	}
	if starts, calls := found.dest.startCount(found.instance); starts != 1 || calls != 1 {
		t.Fatalf("destination starts=%d calls=%d, want one", starts, calls)
	}
	if found.source.running(found.instance) {
		t.Fatal("the source is running after the switch")
	}
}

func TestRelocationCancelDuringSettlingRestoresSourceAndLeavesDestinationEmpty(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	found.seedData([]byte("cancel-level"), []byte("cancel-rows"))
	found.source.onStop = func() {
		found.stopDest()
	}

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})
	found.waitMigration(created.ID, generated.InstanceMigrationStateSettling)
	// Restore the destination before cancelling so the cancelled final transfer and its working files can be cleaned.
	found.stopDest = found.startAgent(destName, "", found.destDir, found.dest)
	await(t, "the destination to return", func() bool {
		return found.destID != uuid.Nil
	})

	cancelled := controltest.Expect[generated.InstanceMigration](t, found.root, 200, post,
		found.prefix+"/instance-migrations/"+created.ID.String()+"/cancel", nil)
	if cancelled.State != generated.InstanceMigrationStateCancelled || cancelled.SwitchedAt != nil {
		t.Fatalf("cancel: %+v", cancelled)
	}
	await(t, "the source to start again", func() bool {
		starts, _ := found.source.startCount(found.instance)

		return found.source.running(found.instance) && starts >= 2
	})
	if agentID, placement, running := found.instanceRow(found.instance); agentID != found.sourceID ||
		placement != 1 || !running {
		t.Fatalf("source after cancel is on %s at placement %d, running=%v", agentID, placement, running)
	}
	if found.dest.running(found.instance) {
		t.Fatal("the destination ran after a cancelled relocation")
	}
	if _, err := os.Stat(filepath.Join(found.destDir, "instances", found.instance.String())); !os.IsNotExist(err) {
		t.Fatalf("destination holds live files after cancel: %v", err)
	}
	if items := found.moved(); len(items) != 0 {
		t.Fatalf("cancel recorded moved data: %+v", items)
	}
}

func TestRelocationFinalPassTimeoutRestoresSource(t *testing.T) {
	found := newFixtureWith(t, func(configured *settings.Settings) {
		configured.Settling = 2 * time.Second
	})
	found.deployOnSource()
	found.seedData([]byte("timeout-level"), []byte("timeout-rows"))
	found.source.onStop = func() {
		found.stopDest()
	}

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})
	failed := found.waitMigration(created.ID, generated.InstanceMigrationStateFailed)
	if failed.Code == nil || *failed.Code != "settling_timeout" || failed.SwitchedAt != nil {
		t.Fatalf("timeout failure: %+v", failed)
	}
	await(t, "the source to resume after the timeout", func() bool {
		starts, _ := found.source.startCount(found.instance)

		return found.source.running(found.instance) && starts >= 2
	})
	if agentID, placement, running := found.instanceRow(found.instance); agentID != found.sourceID ||
		placement != 1 || !running {
		t.Fatalf("source after timeout is on %s at placement %d, running=%v", agentID, placement, running)
	}
	if found.dest.running(found.instance) {
		t.Fatal("the destination ran after a final-pass timeout")
	}
	if _, err := os.Stat(filepath.Join(found.destDir, "instances", found.instance.String())); !os.IsNotExist(err) {
		t.Fatalf("destination holds live files after timeout: %v", err)
	}
	if items := found.moved(); len(items) != 0 {
		t.Fatalf("timeout recorded moved data: %+v", items)
	}
}

func TestRelocationDestinationFailureAfterSwitchKeepsSourceStopped(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	level := []byte("after-switch-level")
	found.seedData(level, []byte("after-switch-rows"))
	found.dest.failStarts = 1

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})
	failed := found.waitMigration(created.ID, generated.InstanceMigrationStateFailed)
	if failed.SwitchedAt == nil || failed.Code == nil || *failed.Code == "" {
		t.Fatalf("destination failure: %+v", failed)
	}
	if agentID, placement, _ := found.instanceRow(found.instance); agentID != found.destID || placement != 2 {
		t.Fatalf("instance after failed destination start is on %s at placement %d", agentID, placement)
	}
	if starts, calls := found.source.startCount(found.instance); starts != 1 || calls != 1 {
		t.Fatalf("source starts=%d calls=%d after switch; it must never start again", starts, calls)
	}
	if found.source.running(found.instance) || found.dest.running(found.instance) {
		t.Fatalf("running source=%v destination=%v after destination failure", found.source.running(found.instance),
			found.dest.running(found.instance))
	}
	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "world", "level.dat"), level)
	await(t, "the source to retain moved data after the switch", func() bool {
		return len(found.moved()) == 1
	})
}

func TestRelocationOfStoppedSourceStaysStoppedAtDestination(t *testing.T) {
	found := newFixture(t)
	found.deployOnSource()
	level := []byte("stopped-source-level")
	found.seedData(level, []byte("stopped-source-rows"))

	commandPath := found.prefix + "/instances/" + found.instance.String() + "/commands"
	controltest.Expect[generated.Operation](t, found.root, 202, post, commandPath, object{"action": "stop"})
	await(t, "the source to stop before relocation", func() bool {
		if found.source.running(found.instance) {
			return false
		}

		open, err := query[bool](t, found.control, `
			SELECT EXISTS (SELECT 1 FROM operations WHERE instance_id = $1 AND state IN ('queued', 'leased'))`,
			found.instance)

		return err == nil && !open
	})
	starts, _ := found.source.startCount(found.instance)

	created := found.createMigration(object{
		"kind": "relocate", "instanceId": found.instance, "targetAgentId": found.destID,
	})
	found.waitMigration(created.ID, generated.InstanceMigrationStateStarted)
	if agentID, placement, running := found.instanceRow(found.instance); agentID != found.destID ||
		placement != 2 || running {
		t.Fatalf("stopped relocation is on %s at placement %d, running=%v", agentID, placement, running)
	}
	if found.source.running(found.instance) || found.dest.running(found.instance) {
		t.Fatal("a stopped source was started by relocation")
	}
	if after, _ := found.source.startCount(found.instance); after != starts {
		t.Fatalf("source starts changed from %d to %d", starts, after)
	}
	assertFile(t, filepath.Join(found.destDir, "instances", found.instance.String(), "files", "world", "level.dat"), level)
}

func writeFile(t *testing.T, name string, content []byte) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(name, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, name string, wanted []byte) {
	t.Helper()

	content, err := os.ReadFile(name)

	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}

	if string(content) != string(wanted) {
		t.Fatalf("%s contains %q, want %q", name, content, wanted)
	}
}

func await(t *testing.T, what string, condition func() bool) {
	t.Helper()

	limit := time.Now().Add(patience)

	for !condition() {
		if time.Now().After(limit) {
			t.Fatalf("timed out waiting until %s", what)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

func query[T any](t *testing.T, control *controltest.Control, statement string, arguments ...any) (T, error) {
	t.Helper()

	var value T
	err := control.Pool.QueryRow(t.Context(), statement, arguments...).Scan(&value)

	return value, err
}
