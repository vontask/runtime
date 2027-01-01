package fleet_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// fakeTransfers records the tree transfers that relocations and clones begin.
type fakeTransfers struct {
	pool     *pgxpool.Pool
	mutex    sync.Mutex
	requests map[uuid.UUID]fleet.TreeTransferRequest
	states   map[uuid.UUID]string
	codes    map[uuid.UUID]string
	order    []uuid.UUID
}

func newFakeTransfers(pool *pgxpool.Pool) *fakeTransfers {
	return &fakeTransfers{
		pool: pool, requests: map[uuid.UUID]fleet.TreeTransferRequest{}, states: map[uuid.UUID]string{},
		codes: map[uuid.UUID]string{},
	}
}

func (fake *fakeTransfers) ServeAgent(http.ResponseWriter, *http.Request, uuid.UUID, uuid.UUID) error {
	return nil
}

func (fake *fakeTransfers) BeginTree(ctx context.Context, request fleet.TreeTransferRequest) (uuid.UUID, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	id := uuid.New()
	_, err := fake.pool.Exec(ctx, `
		INSERT INTO transfers (id, workspace_id, purpose, class, state, reason, route, author_kind, author_id,
			author_name, expires_at)
		VALUES ($1, $2, $3, $4, 'waiting', 'participant_away', 'relay', $5, $6, $7, now() + interval '1 day')`,
		id, request.Workspace, request.Purpose, request.Class, request.Author.Kind, request.Author.ID,
		request.Author.Name)

	if err != nil {
		return uuid.Nil, err
	}

	fake.requests[id] = request
	fake.states[id] = "waiting"
	fake.order = append(fake.order, id)
	return id, nil
}

func (fake *fakeTransfers) TreeOutcome(_ context.Context, _ uuid.UUID, id uuid.UUID) (string, string, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return fake.states[id], fake.codes[id], nil
}

func (fake *fakeTransfers) CancelTree(_ context.Context, _ uuid.UUID, id uuid.UUID, code string) error {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.states[id] = "cancelled"
	fake.codes[id] = code
	return nil
}

func (fake *fakeTransfers) complete(id uuid.UUID, state, code string) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.states[id] = state
	fake.codes[id] = code
}

func (fake *fakeTransfers) last() (uuid.UUID, fleet.TreeTransferRequest) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	id := fake.order[len(fake.order)-1]
	return id, fake.requests[id]
}

func (tenant *tenant) migrate(t *testing.T, status int, body object) generated.InstanceMigration {
	t.Helper()
	return call[generated.InstanceMigration](t, tenant, status, http.MethodPost, "/instance-migrations", body)
}

func (tenant *tenant) migration(t *testing.T, id uuid.UUID) generated.InstanceMigration {
	t.Helper()
	return call[generated.InstanceMigration](t, tenant, 200, http.MethodGet, "/instance-migrations/"+id.String(), nil)
}

func (world *world) advance(t *testing.T) {
	t.Helper()
	if err := world.handler.AdvanceMigrations(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestRelocationMovesOneWriterAndKeepsSourceData(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	active := main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID

	created := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	if created.State != generated.InstanceMigrationStateCopying || created.StopOperationID != nil || created.TransferID == nil {
		t.Fatalf("relocation began as %+v", created)
	}
	if active == uuid.Nil {
		t.Fatal("no release")
	}

	// A second migration of the same instance is refused while one is open.
	main.refuse(t, "migration_active", http.MethodPost, "/instance-migrations",
		object{"kind": "relocate", "instanceId": source, "targetAgentId": one.id})

	// The source keeps running while the initial copy is prepared.
	if op := one.claim(t); op != nil {
		t.Fatalf("source was given work during the initial copy: %+v", op)
	}
	if op := two.claim(t); op != nil {
		t.Fatalf("destination was given work before the copy: %+v", op)
	}
	transferID, request := world.transfers.last()
	if request.Purpose != "relocate" || request.SourceAgent != one.id || request.TargetAgent != two.id ||
		request.SourceInstance != source || request.TargetInstance != source ||
		request.SourcePlacement != 1 || request.TargetPlacement != 2 ||
		request.TreeID != created.ID.String() || request.TreePass != "initial" || request.TreeCommit ||
		transferID != *created.TransferID {
		t.Fatalf("unexpected initial transfer request %+v", request)
	}

	// A failed initial copy leaves the running source untouched.
	world.transfers.complete(transferID, "failed", "source_changed")
	world.advance(t)
	found := main.migration(t, created.ID)
	if found.State != generated.InstanceMigrationStateFailed || text(found.Code) != "source_changed" {
		t.Fatalf("failed copy: %+v", found)
	}
	if op := one.claim(t); op != nil {
		t.Fatalf("a failed initial copy queued source work: %+v", op)
	}
	if status := call[generated.Instance](t, main, 200, http.MethodGet, "/instances/"+source.String(), nil); status.AgentID == nil ||
		*status.AgentID != one.id || !status.Desired.Running {
		t.Fatalf("source after failed copy: %+v", status)
	}

	// A second attempt stops the source after its initial copy and finishes with an incremental pass.
	second := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	transferID, _ = world.transfers.last()
	world.transfers.complete(transferID, "succeeded", "")
	world.advance(t)
	found = main.migration(t, second.ID)
	if found.State != generated.InstanceMigrationStateStopping || found.StopOperationID == nil {
		t.Fatalf("after initial copy: %+v", found)
	}
	stop := one.must(t)
	if stop.Kind != protocol.KindStop || !stop.Quiesce {
		t.Fatalf("expected a quiescing stop, got %+v", stop)
	}
	// A command is refused while the source is stopping.
	main.refuse(t, "instance_moving", http.MethodPost, "/instances/"+source.String()+"/commands",
		object{"action": "restart"})
	one.succeed(t, stop)
	world.advance(t)
	found = main.migration(t, second.ID)
	if found.State != generated.InstanceMigrationStateSettling || found.FinalTransferID == nil ||
		found.SettleDeadline == nil {
		t.Fatalf("after stop: %+v", found)
	}

	var moving *fault.Error
	if err := fleet.CheckMoving(t.Context(), world.pool, source); !errors.As(err, &moving) || moving.Code != "instance_moving" {
		t.Fatalf("CheckMoving during settling = %v", err)
	}
	finalID, finalRequest := world.transfers.last()
	if finalID != *found.FinalTransferID || finalRequest.TreePass != "final" || !finalRequest.TreeCommit ||
		finalRequest.TreeID != second.ID.String() {
		t.Fatalf("unexpected final transfer request %+v", finalRequest)
	}
	if op := one.claim(t); op != nil {
		t.Fatalf("source was given work during settling: %+v", op)
	}
	main.refuse(t, "instance_moving", http.MethodPost, "/instances/"+source.String()+"/commands",
		object{"action": "start"})
	finalID, _ = world.transfers.last()
	world.transfers.complete(finalID, "succeeded", "")
	world.advance(t)

	found = main.migration(t, second.ID)
	if found.State != generated.InstanceMigrationStateStarting || found.SwitchedAt == nil {
		t.Fatalf("after switch: %+v", found)
	}
	moved := call[generated.Instance](t, main, 200, http.MethodGet, "/instances/"+source.String(), nil)
	if moved.AgentID == nil || *moved.AgentID != two.id || !moved.Desired.Running {
		t.Fatalf("instance after switch: %+v", moved)
	}
	if placement := query[int64](t, world, "SELECT placement FROM instances WHERE id = $1", source); placement != 2 {
		t.Fatalf("placement is %d", placement)
	}
	// Only the destination may run it.
	deploy := two.must(t)
	if deploy.Kind != protocol.KindDeploy || deploy.Placement != 2 || deploy.Release == nil ||
		deploy.Release.ID != active.String() {
		t.Fatalf("destination work: %+v", deploy)
	}
	if op := one.claim(t); op != nil {
		t.Fatalf("source was given work after switch: %+v", op)
	}
	two.succeed(t, deploy)
	world.advance(t)
	if found = main.migration(t, second.ID); found.State != generated.InstanceMigrationStateStarted {
		t.Fatalf("after destination started: %+v", found)
	}

	// Acceptance starts the retention period.
	accepted := call[generated.InstanceMigration](t, main, 200, http.MethodPost,
		"/instance-migrations/"+second.ID.String()+"/accept", nil)
	if accepted.State != generated.InstanceMigrationStateAccepted || accepted.AcceptedAt == nil {
		t.Fatalf("accepted: %+v", accepted)
	}
	// The source reports the fence with retention and later reports measured moved data.
	one.instances[source.String()] = protocol.Instance{
		ID: source.String(), Placement: 1, State: protocol.StateRunning, Ready: true,
	}
	report := protocol.Report{
		Sequence: one.sequence + 1, Build: "test", Platform: "linux",
		Capacity: releaseResources(), Providers: one.providers, Instances: []protocol.Instance{one.instances[source.String()]},
	}
	status, content := one.send(t, http.MethodPost, protocol.PathReports, report)
	if status != 200 {
		t.Fatalf("report: %d %s", status, content)
	}
	one.sequence++
	var verdict protocol.Verdict
	if err := json.Unmarshal(content, &verdict); err != nil {
		t.Fatal(err)
	}
	if len(verdict.Fenced) != 1 || verdict.Fenced[0].Placement != 2 || !verdict.Fenced[0].Retain {
		t.Fatalf("verdict: %+v", verdict)
	}
	files := int64(4096)
	volumeBytes := int64(2048)
	one.sequence++
	report.Sequence = one.sequence
	report.Instances = nil
	report.Moved = []protocol.Moved{{
		InstanceID: source.String(), Placement: 1, Files: true, FilesBytes: &files,
		Volumes: []protocol.Storage{{Name: "world", Bytes: &volumeBytes}},
	}}
	if status, content := one.send(t, http.MethodPost, protocol.PathReports, report); status != 200 {
		t.Fatalf("moved report: %d %s", status, content)
	}
	listed := call[generated.RetainedDataPage](t, main, 200, http.MethodGet, "/retained-data", nil)
	if listed.Moved == nil || len(*listed.Moved) != 1 {
		t.Fatalf("moved data: %+v", listed.Moved)
	}
	entry := (*listed.Moved)[0]
	if entry.InstanceID != source || entry.AgentID != one.id || entry.Placement != 1 || entry.FilesBytes == nil ||
		*entry.FilesBytes != files || len(entry.Volumes) != 1 || *entry.Volumes[0].Bytes != volumeBytes ||
		entry.AcceptedAt == nil {
		t.Fatalf("moved entry: %+v", entry)
	}
}

func releaseResources() release.Resources {
	return release.Resources{MemoryBytes: 100 * mebibyte, CPUMillis: 100000}
}

func TestRelocationCancelledBeforeSwitchRestoresSource(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID

	created := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	transferID, _ := world.transfers.last()
	world.transfers.complete(transferID, "succeeded", "")
	world.advance(t)
	stop := one.must(t)
	one.succeed(t, stop)
	world.advance(t)
	found := main.migration(t, created.ID)
	if found.State != generated.InstanceMigrationStateSettling {
		t.Fatalf("state %s", found.State)
	}

	finalID := *found.FinalTransferID
	// Cancel while settling.
	result := call[generated.InstanceMigration](t, main, 200, http.MethodPost,
		"/instance-migrations/"+created.ID.String()+"/cancel", nil)
	if result.State != generated.InstanceMigrationStateCancelled {
		t.Fatalf("cancel: %+v", result)
	}
	world.transfers.mutex.Lock()
	if world.transfers.states[finalID] != "cancelled" {
		t.Fatalf("transfer is %s", world.transfers.states[finalID])
	}
	world.transfers.mutex.Unlock()
	restart := one.must(t)
	if restart.Kind != protocol.KindStart || !restart.Running {
		t.Fatalf("source was not restored: %+v", restart)
	}
	one.succeed(t, restart)
	instance := call[generated.Instance](t, main, 200, http.MethodGet, "/instances/"+source.String(), nil)
	if instance.AgentID == nil || *instance.AgentID != one.id || !instance.Desired.Running {
		t.Fatalf("source instance: %+v", instance)
	}
	// A cancelled relocation is terminal and repeating the request returns it.
	again := call[generated.InstanceMigration](t, main, 200, http.MethodPost,
		"/instance-migrations/"+created.ID.String()+"/cancel", nil)
	if again.State != generated.InstanceMigrationStateCancelled {
		t.Fatalf("repeated cancel: %+v", again)
	}
}

func TestRelocationCancelledDuringInitialCopyDoesNotRestartSource(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID

	created := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	transferID := *created.TransferID

	result := call[generated.InstanceMigration](t, main, 200, http.MethodPost,
		"/instance-migrations/"+created.ID.String()+"/cancel", nil)
	if result.State != generated.InstanceMigrationStateCancelled {
		t.Fatalf("cancel: %+v", result)
	}
	world.transfers.mutex.Lock()
	cancelled := world.transfers.states[transferID] == "cancelled"
	world.transfers.mutex.Unlock()
	if !cancelled {
		t.Fatal("the initial transfer was not cancelled")
	}
	if op := one.claim(t); op != nil {
		t.Fatalf("cancel during the initial copy queued source work: %+v", op)
	}
}

func TestRelocationSettlingTimeoutRestoresSource(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID

	created := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	transferID, _ := world.transfers.last()
	world.transfers.complete(transferID, "succeeded", "")
	world.advance(t)
	stop := one.must(t)
	one.succeed(t, stop)
	world.advance(t)

	found := main.migration(t, created.ID)
	if found.State != generated.InstanceMigrationStateSettling || found.SettleDeadline == nil {
		t.Fatalf("settling: %+v", found)
	}
	world.clock.advance(31 * time.Minute)
	world.advance(t)
	failed := main.migration(t, created.ID)
	if failed.State != generated.InstanceMigrationStateFailed || text(failed.Code) != "settling_timeout" {
		t.Fatalf("timed out settling: %+v", failed)
	}
	world.transfers.mutex.Lock()
	finalState := world.transfers.states[*found.FinalTransferID]
	world.transfers.mutex.Unlock()
	if finalState != "cancelled" {
		t.Fatalf("final transfer is %s", finalState)
	}
	restart := one.must(t)
	if restart.Kind != protocol.KindStart || !restart.Running {
		t.Fatalf("source was not restored: %+v", restart)
	}
}

func TestCloneCopiesWithoutStoppingAndAddsOneReplica(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID

	stopped := true
	created := main.migrate(t, 201, object{
		"kind": "clone", "instanceId": source, "targetAgentId": two.id, "name": "copy", "targetRunning": &stopped,
	})
	if created.State != generated.InstanceMigrationStateCopying || created.TransferID == nil {
		t.Fatalf("clone began as %+v", created)
	}
	if created.TargetInstanceID == source {
		t.Fatal("clone reused the source instance ID")
	}
	// The source was not stopped and may still do work.
	if op := one.claim(t); op != nil {
		t.Fatalf("clone stopped or changed the source: %+v", op)
	}
	request := world.transfers.requests[*created.TransferID]
	if request.Purpose != "clone" || request.TargetInstance != created.TargetInstanceID ||
		request.TargetAgent != two.id || request.TargetPlacement != 1 {
		t.Fatalf("clone transfer: %+v", request)
	}
	// The target replica count grew by one.
	instances := main.instances(t)
	if len(instances) != 2 {
		t.Fatalf("instances: %+v", instances)
	}
	// A copy that fails discards only the clone and restores the replica count.
	world.transfers.complete(*created.TransferID, "failed", "source_changed")
	world.advance(t)
	if found := main.migration(t, created.ID); found.State != generated.InstanceMigrationStateFailed {
		t.Fatalf("failed clone: %+v", found)
	}
	if count := query[int](t, world, "SELECT replicas FROM targets"); count != 1 {
		t.Fatalf("replicas after failed clone: %d", count)
	}
	if op := two.claim(t); op != nil {
		t.Fatalf("failed clone ran at the destination: %+v", op)
	}

	// A second clone succeeds and is verified by its destination deployment. Until the copy is complete, no other work
	// for the target may reach the destination, because the files have to be placed in an empty directory.
	second := main.migrate(t, 201, object{"kind": "clone", "instanceId": source, "targetAgentId": two.id})
	call[generated.Operation](t, main, http.StatusAccepted, http.MethodPost,
		"/instances/"+source.String()+"/commands", object{"action": "restart"})
	one.succeed(t, one.must(t))
	world.reconcile(t)
	if op := two.claim(t); op != nil {
		t.Fatalf("the clone was deployed before its files arrived: %+v", op)
	}
	world.transfers.complete(*second.TransferID, "succeeded", "")
	world.advance(t)
	found := main.migration(t, second.ID)
	if found.State != generated.InstanceMigrationStateStarting || found.DeployOperationID == nil {
		t.Fatalf("clone after copy: %+v", found)
	}
	deploy := two.must(t)
	if deploy.Kind != protocol.KindDeploy || deploy.InstanceID != second.TargetInstanceID.String() {
		t.Fatalf("clone deploy: %+v", deploy)
	}
	two.succeed(t, deploy)
	world.advance(t)
	if found = main.migration(t, second.ID); found.State != generated.InstanceMigrationStateAccepted ||
		found.AcceptedAt == nil {
		t.Fatalf("clone completion: %+v", found)
	}
	// Source is unchanged and still running on its own agent.
	original := call[generated.Instance](t, main, 200, http.MethodGet, "/instances/"+source.String(), nil)
	if original.AgentID == nil || *original.AgentID != one.id || !original.Desired.Running {
		t.Fatalf("source after clone: %+v", original)
	}
}

func TestMovedDataRetentionPreviewCleanupAndPermissions(t *testing.T) {
	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID

	// Viewer cannot relocate or change the retention rule.
	world.exec(t, "UPDATE grants SET role = 'viewer'")
	main.refuse(t, "forbidden", http.MethodPost, "/instance-migrations",
		object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	main.refuse(t, "forbidden", http.MethodPut, "/retained-data/retention", object{"days": 7})
	world.exec(t, "UPDATE grants SET role = 'operator'")

	created := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})
	initialID, _ := world.transfers.last()
	world.transfers.complete(initialID, "succeeded", "")
	world.advance(t)
	stop := one.must(t)
	one.succeed(t, stop)
	world.advance(t)
	finalTransferID, _ := world.transfers.last()
	world.transfers.complete(finalTransferID, "succeeded", "")
	world.advance(t)
	deploy := two.must(t)
	two.succeed(t, deploy)
	world.advance(t)

	// Before acceptance, a rule and preview never include the data.
	world.exec(t, "UPDATE grants SET role = 'admin'")
	rule := call[generated.MovedDataRetention](t, main, 200, http.MethodPut, "/retained-data/retention", object{"days": 7})
	if rule.Days == nil || *rule.Days != 7 {
		t.Fatalf("rule: %+v", rule)
	}
	world.clock.advance(30 * 24 * time.Hour)
	preview := call[generated.MovedDataRetentionPreview](t, main, 200, http.MethodGet,
		"/retained-data/retention/preview?days=7", nil)
	if preview.Count != 0 {
		t.Fatalf("unaccepted move was previewed: %+v", preview)
	}
	if op := one.claim(t); op != nil {
		t.Fatalf("unaccepted moved data was deleted: %+v", op)
	}

	// Accepting starts the period and makes the same data due.
	call[generated.InstanceMigration](t, main, 200, http.MethodPost,
		"/instance-migrations/"+created.ID.String()+"/accept", nil)
	world.clock.advance(8 * 24 * time.Hour)
	preview = call[generated.MovedDataRetentionPreview](t, main, 200, http.MethodGet,
		"/retained-data/retention/preview?days=7", nil)
	if preview.Count != 1 || len(preview.Items) != 1 || preview.Items[0].InstanceID != source {
		t.Fatalf("preview: %+v", preview)
	}
	world.advance(t)
	erase := one.must(t)
	if erase.Kind != protocol.KindErase || erase.Erase == nil || erase.Erase.Placement != 1 {
		t.Fatalf("erasure: %+v", erase)
	}
	// The detached erasure belongs to the former agent even though the instance lives on another.
	if status, content := one.result(t, erase, protocol.Result{Status: protocol.StatusSucceeded}); status != 204 {
		t.Fatalf("erase result: %d %s", status, content)
	}
	listed := call[generated.RetainedDataPage](t, main, 200, http.MethodGet, "/retained-data", nil)
	if listed.Moved == nil || len(*listed.Moved) != 0 {
		t.Fatalf("moved data remained: %+v", listed.Moved)
	}

	// Moving the instance back is another relocation from the new agent to the former one.
	world.exec(t, "UPDATE grants SET role = 'operator'")
	back := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": one.id})
	initialBack, _ := world.transfers.last()
	world.transfers.complete(initialBack, "succeeded", "")
	world.advance(t)
	stopBack := two.must(t)
	two.succeed(t, stopBack)
	world.advance(t)
	finalBack, _ := world.transfers.last()
	world.transfers.complete(finalBack, "succeeded", "")
	world.advance(t)
	deployBack := one.must(t)
	one.succeed(t, deployBack)
	world.advance(t)
	if found := main.migration(t, back.ID); found.State != generated.InstanceMigrationStateStarted {
		t.Fatalf("move back: %+v", found)
	}

	// Manual deletion of an unaccepted move requires confirmation.
	path := "/retained-data/" + source.String() + "?agentId=" + two.id.String() + "&placement=2"
	main.refuse(t, "move_not_accepted", http.MethodDelete, path, nil)
	queued := call[generated.Operation](t, main, 202, http.MethodDelete, path+"&confirm=true", nil)
	if queued.Kind != generated.OperationKindErase {
		t.Fatalf("queued: %+v", queued)
	}
	eraseBack := two.must(t)
	if eraseBack.Kind != protocol.KindErase || eraseBack.Erase == nil || eraseBack.Erase.Placement != 2 {
		t.Fatalf("erasure at the former agent: %+v", eraseBack)
	}

	// Other workspaces cannot see the migration.
	other := world.tenant(t, "other")
	other.refuse(t, "not_found", http.MethodGet, "/instance-migrations/"+created.ID.String(), nil)
}

// The background worker may take a migration before the request that created it does, so the authority it needs is that
// of the author and not of whoever advances it.
func TestBackgroundWorkerBeginsMigrationsForTheirAuthor(t *testing.T) {
	const rewind = `
		UPDATE instance_migrations SET state = 'reserving', transfer_id = NULL, finished_at = NULL, code = NULL`

	world := newWorld(t)
	main := world.main
	one := main.enrol(t, "one", 100*mebibyte)
	two := main.enrol(t, "two", 100*mebibyte)
	main.serving(t, 1, 1, one)
	source := main.instances(t)[0].ID
	created := main.migrate(t, 201, object{"kind": "relocate", "instanceId": source, "targetAgentId": two.id})

	world.exec(t, rewind)
	world.advance(t)

	if found := main.migration(t, created.ID); found.State != generated.InstanceMigrationStateCopying {
		t.Fatalf("migration begun in the background: %+v", found)
	}

	world.exec(t, rewind)
	world.exec(t, "DELETE FROM grants")
	world.advance(t)

	if code := query[string](t, world, "SELECT coalesce(code, state) FROM instance_migrations"); code != "forbidden" {
		t.Fatalf("migration of an author without permission: %s", code)
	}
}
