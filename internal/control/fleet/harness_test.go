package fleet_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

const secretValue = "hunter2-very-secret"

type object = map[string]any

// world is a fleet with its own database and a clock that only the test moves.
type world struct {
	pool    *pgxpool.Pool
	handler *fleet.Handler
	url     string
	clock   *clock
	gate    *gate
	logs    *buffer
	main    *tenant

	transfers *fakeTransfers

	// follows is where published configuration is applied by itself, which is nowhere unless a test says so.
	follows *follows
	owed    map[uuid.UUID]fleet.Obligation // by application
}

type tenant struct {
	world            *world
	id, root, user   uuid.UUID
	application, env uuid.UUID
	slug             string
}

type clock struct {
	mutex sync.Mutex
	now   time.Time
}

// read fails with its context, as the database's clock does.
func (clock *clock) read(ctx context.Context, _ database.Source) (time.Time, error) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	return clock.now, ctx.Err()
}

func (clock *clock) advance(by time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(by)
}

type buffer struct {
	mutex   sync.Mutex
	content bytes.Buffer
}

func (buffer *buffer) Write(content []byte) (int, error) {
	buffer.mutex.Lock()
	defer buffer.mutex.Unlock()
	return buffer.content.Write(content)
}

// gate answers with whatever the test last set.
type gate struct {
	mutex  sync.Mutex
	ruling fleet.Ruling
	err    error
	seen   []fleet.Candidate
}

func (gate *gate) set(decision fleet.Decision, err error) {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()
	gate.ruling, gate.err = fleet.Ruling{Decision: decision, Message: "Ask first."}, err
}

func (gate *gate) Judge(_ context.Context, _ pgx.Tx, candidate fleet.Candidate) (fleet.Ruling, error) {
	gate.mutex.Lock()
	defer gate.mutex.Unlock()
	gate.seen = append(gate.seen, candidate)
	return gate.ruling, gate.err
}

type vault struct{}

func (vault) Open(
	_ context.Context, _ database.Source, _ uuid.UUID, references []release.Secret,
) (map[release.Secret]string, error) {
	values := map[release.Secret]string{}
	for _, reference := range references {
		values[reference] = secretValue
	}
	return values, nil
}

// surface leaves every endpoint nil that neither the fleet nor published configuration needs.
type surface struct {
	others
	*fleet.Handler
	drafting
	releasing
}

type drafting struct{ *configuration.Handler }

type releasing struct{ *releases.Handler }

type others struct{ absent }

// absent lies deeper than every handler, so that it answers only for what none of them has.
type absent struct{ generated.ServerInterface }

func load(ctx context.Context, source database.Source, workspace, id uuid.UUID) (release.Manifest, string, error) {
	stored, err := releases.LoadManifest(ctx, source, workspace, id)
	return stored.Manifest, stored.Digest, err
}

func newHandler(world *world, pool *pgxpool.Pool, judge fleet.Gate) *fleet.Handler {
	return fleet.NewHandler(pool, fleet.Options{
		Loader: load, Reader: configuration.ReadBlob, Vault: vault{}, Clock: world.clock.read, Gate: judge,
		Registries: shelf{}, Subscriptions: world.follows, Transfers: world.transfers,
		Obligations: world.oblige,
		Refuse:      audit.NewJournal(pool, slog.Default()).Refuse,
	})
}

// oblige answers for the applications that the test names.
func (world *world) oblige(
	_ context.Context, _ database.Source, _ uuid.UUID, positions []fleet.Position,
) (map[uuid.UUID]fleet.Obligation, error) {
	found := map[uuid.UUID]fleet.Obligation{}
	for _, position := range positions {
		if owed, exists := world.owed[position.Application]; exists {
			found[position.Instance] = owed
		}
	}
	return found, nil
}

func newWorld(t *testing.T) *world { return buildWorld(t, false) }

func newGoverned(t *testing.T) *world { return buildWorld(t, true) }

func buildWorld(t *testing.T, governed bool) *world {
	t.Helper()

	return buildWorldOn(t, databasetest.Open(t), governed)
}

func buildWorldOn(t *testing.T, pool *pgxpool.Pool, governed bool) *world {
	t.Helper()
	world := &world{
		pool: pool, clock: &clock{now: time.Now().UTC().Truncate(time.Millisecond)}, logs: &buffer{},
		follows: &follows{},
	}
	world.transfers = newFakeTransfers(world.pool)
	former := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(world.logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(former) })
	var judge fleet.Gate
	if governed {
		world.gate = &gate{ruling: fleet.Ruling{Decision: fleet.DecisionAllow}}
		judge = world.gate
	}
	world.handler = newHandler(world, world.pool, judge)
	attach := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var principal access.Principal
			row := world.pool.QueryRow(r.Context(), "SELECT id, name FROM users WHERE id = $1", r.Header.Get("Test-User"))
			if err := row.Scan(&principal.ID, &principal.Name); err != nil {
				t.Errorf("unknown test user: %v", err)
			}
			principal.Kind = access.KindUser
			next.ServeHTTP(w, r.WithContext(access.Attach(r.Context(), principal)))
		})
	}
	router := http.NewServeMux()
	generated.HandlerWithOptions(surface{
		Handler:   world.handler,
		drafting:  drafting{configuration.NewHandler(world.pool, nil, nil, nil)},
		releasing: releasing{releases.NewHandler(world.pool)},
	}, generated.StdHTTPServerOptions{
		BaseURL: "/api/v1", BaseRouter: router, Middlewares: []generated.MiddlewareFunc{attach},
	})
	router.Handle("/agent/", world.handler.Gateway())
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	world.url = server.URL
	world.main = world.tenant(t, "main")
	return world
}

func (world *world) exec(t *testing.T, statement string, arguments ...any) {
	t.Helper()
	if _, err := world.pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func query[Item any](t *testing.T, world *world, statement string, arguments ...any) Item {
	t.Helper()
	var item Item
	if err := world.pool.QueryRow(t.Context(), statement, arguments...).Scan(&item); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	return item
}

func (world *world) tenant(t *testing.T, slug string) *tenant {
	t.Helper()
	made := &tenant{world: world, id: uuid.New(), root: uuid.New(), user: uuid.New(), slug: slug}
	world.exec(t, "INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, $3, '')",
		made.user, slug+"@example.com", "User "+slug)
	err := database.Transact(t.Context(), world.pool, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		batch.Queue("SET CONSTRAINTS ALL DEFERRED")
		batch.Queue("INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, $2, $2, $3)", made.id, slug, made.root)
		batch.Queue("INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage) VALUES ($1, $2, 'root', '', 'r', ARRAY[$1::uuid])",
			made.root, made.id)
		return tx.SendBatch(t.Context(), batch).Close()
	})
	if err != nil {
		t.Fatal(err)
	}
	world.exec(t, "INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)", made.id, made.user)
	world.exec(t, "INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES (gen_random_uuid(), $1, $2, 'admin', $3)",
		made.id, made.user, made.root)
	world.exec(t, `INSERT INTO revisions (id, workspace_id, number, message, origin, change_count, author_kind, author_name)
		VALUES (gen_random_uuid(), $1, 1, '', 'system', 0, 'system', 'x')`, made.id)
	world.exec(t, "UPDATE workspaces SET revision = 1 WHERE id = $1", made.id)
	made.application = made.scope(t, "app")
	made.env = uuid.New()
	world.exec(t, "INSERT INTO environments (id, workspace_id, slug, name) VALUES ($1, $2, 'live', 'Live')", made.env, made.id)
	return made
}

func (tenant *tenant) scope(t *testing.T, slug string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	tenant.world.exec(t, `INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		VALUES ($1, $2, $3, 'application', $4, $4, ARRAY[$3::uuid, $1::uuid])`, id, tenant.id, tenant.root, slug)
	return id
}

// release stores a release whose content differs for every name.
func (tenant *tenant) release(t *testing.T, application uuid.UUID, name string, memory int64) uuid.UUID {
	t.Helper()
	return tenant.shape(t, application, name, func(workload *release.Workload) { workload.Resources.MemoryBytes = memory })
}

// shape stores a release whose workload the caller completes.
func (tenant *tenant) shape(
	t *testing.T, application uuid.UUID, name string, change func(workload *release.Workload),
) uuid.UUID {
	t.Helper()
	content := []byte("content of " + name)
	digest := release.HashContent(content)
	manifest := release.Manifest{
		Format:    release.Format,
		Files:     []release.File{{Path: "server.properties", Digest: digest, Size: int64(len(content))}},
		Variables: []release.Variable{{Name: "PASSWORD", Secret: &release.Secret{ID: uuid.NewString(), Version: 1}}},
		Workload:  release.Workload{Image: "app:" + name},
	}
	change(&manifest.Workload)
	encoded, sum, err := release.EncodeManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.Must(uuid.NewV7())
	tenant.world.exec(t, "INSERT INTO blobs (workspace_id, digest, content) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING",
		tenant.id, digest, content)
	tenant.world.exec(t, `INSERT INTO releases (id, workspace_id, application_id, environment_id, revision, digest, manifest,
		file_count, author_kind, author_name) VALUES ($1, $2, $3, $4, 1, $5, $6, 1, 'system', 'x')`,
		id, tenant.id, application, tenant.env, sum, encoded)
	tenant.world.exec(t, "INSERT INTO release_files (workspace_id, release_id, path, digest) VALUES ($1, $2, 'server.properties', $3)",
		tenant.id, id, digest)
	return id
}

func (tenant *tenant) send(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	return transmit(t, method, tenant.world.url+"/api/v1/workspaces/"+tenant.id.String()+path, body, http.Header{
		"Test-User": {tenant.user.String()},
	})
}

func transmit(t *testing.T, method, address string, body any, header http.Header) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		content, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(content)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, address, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header = header
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Error(err)
		return 0, nil
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Error(err)
	}
	return response.StatusCode, content
}

func call[Result any](t *testing.T, tenant *tenant, status int, method, path string, body any) Result {
	t.Helper()
	got, content := tenant.send(t, method, path, body)
	if got != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, got, status, content)
	}
	var result Result
	if len(content) > 0 {
		if err := json.Unmarshal(content, &result); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func codeOf(t *testing.T, content []byte) string {
	t.Helper()
	var body generated.ErrorBody
	if err := json.Unmarshal(content, &body); err != nil {
		t.Fatalf("no structured error in %q", content)
	}
	return body.Error.Code
}

func (tenant *tenant) refuse(t *testing.T, code, method, path string, body any) {
	t.Helper()
	_, content := tenant.send(t, method, path, body)
	if got := codeOf(t, content); got != code {
		t.Fatalf("%s %s: code %s, want %s", method, path, got, code)
	}
}

func (tenant *tenant) target(t *testing.T, application uuid.UUID, body object) generated.Target {
	t.Helper()
	if body["provider"] == nil {
		body["provider"] = "docker"
	}
	path := "/applications/" + application.String() + "/targets/" + tenant.env.String()
	return call[generated.Target](t, tenant, 200, http.MethodPut, path, body)
}

func (tenant *tenant) scale(t *testing.T, replicas, allowance int) generated.Target {
	t.Helper()
	return tenant.target(t, tenant.application, object{"replicas": replicas, "maxUnavailable": allowance})
}

func (tenant *tenant) deploy(t *testing.T, id uuid.UUID) generated.Deployment {
	t.Helper()
	return call[generated.Deployment](t, tenant, 201, http.MethodPost, "/deployments", object{"releaseId": id})
}

func (tenant *tenant) deployment(t *testing.T, id uuid.UUID) generated.Deployment {
	t.Helper()
	return call[generated.Deployment](t, tenant, 200, http.MethodGet, "/deployments/"+id.String(), nil)
}

func (tenant *tenant) expect(t *testing.T, id uuid.UUID, state generated.DeploymentState) generated.Deployment {
	t.Helper()
	found := tenant.deployment(t, id)
	if found.State != state {
		t.Fatalf("deployment is %s (%v), want %s", found.State, text(found.Message), state)
	}
	return found
}

func (tenant *tenant) instances(t *testing.T) []generated.Instance {
	t.Helper()
	return call[generated.InstancePage](t, tenant, 200, http.MethodGet, "/instances?limit=200", nil).Items
}

func text(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (world *world) reconcile(t *testing.T) {
	t.Helper()
	if err := world.handler.ReconcileTargets(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (world *world) expire(t *testing.T) {
	t.Helper()
	if err := world.handler.ExpireLeases(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// machine plays an agent.
type machine struct {
	tenant     *tenant
	id         uuid.UUID
	credential string
	sequence   int64
	memory     int64
	labels     map[string]string
	providers  []protocol.Provider
	instances  map[string]protocol.Instance
	// capabilities are what the agent supports besides its providers.
	capabilities []protocol.Capability
}

func docker() []protocol.Provider {
	return []protocol.Provider{{Name: "docker", Available: true, Capabilities: []protocol.Capability{
		protocol.CapabilityFiles, protocol.CapabilityLifecycle, protocol.CapabilityReadiness, protocol.CapabilityResources,
		protocol.CapabilityPorts,
	}}}
}

func (tenant *tenant) enrol(t *testing.T, name string, memory int64) *machine {
	t.Helper()
	created := call[generated.EnrolmentCreated](t, tenant, 201, http.MethodPost, "/enrolments", object{"name": name})
	value, digest := credential.Generate(credential.PrefixAgent)
	status, content := transmit(t, http.MethodPost, tenant.world.url+protocol.PathEnrol,
		protocol.Enrolment{Token: created.Token, Name: name, Credential: hex.EncodeToString(digest)}, http.Header{})
	if status != 201 {
		t.Fatalf("enrol: %d %s", status, content)
	}
	var identity protocol.Identity
	if err := json.Unmarshal(content, &identity); err != nil {
		t.Fatal(err)
	}
	made := &machine{
		tenant: tenant, id: uuid.MustParse(identity.AgentID), credential: value, memory: memory,
		providers: docker(), instances: map[string]protocol.Instance{},
	}
	made.report(t)
	return made
}

func (machine *machine) send(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	header := http.Header{}
	header.Set("Authorization", "Bearer "+machine.credential)
	header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))
	return transmit(t, method, machine.tenant.world.url+path, body, header)
}

func (machine *machine) report(t *testing.T) {
	t.Helper()
	machine.sequence++
	report := protocol.Report{
		Sequence: machine.sequence, Build: "test", Platform: "linux", Labels: machine.labels,
		Capacity: release.Resources{MemoryBytes: machine.memory, CPUMillis: 100000}, Providers: machine.providers,
		Capabilities: append([]protocol.Capability{protocol.CapabilityTransfers}, machine.capabilities...),
	}
	for _, instance := range machine.instances {
		report.Instances = append(report.Instances, instance)
	}
	if status, content := machine.send(t, http.MethodPost, protocol.PathReports, report); status != 200 {
		t.Fatalf("report: %d %s", status, content)
	}
}

func (machine *machine) claim(t *testing.T) *protocol.Operation {
	t.Helper()
	status, content := machine.send(t, http.MethodPost, protocol.PathClaims, protocol.Claim{})
	if status == 204 {
		return nil
	}
	if status != 200 {
		t.Fatalf("claim: %d %s", status, content)
	}
	operation := &protocol.Operation{}
	if err := json.Unmarshal(content, operation); err != nil {
		t.Fatal(err)
	}
	return operation
}

func (machine *machine) must(t *testing.T) *protocol.Operation {
	t.Helper()
	operation := machine.claim(t)
	if operation == nil {
		t.Fatal("there is no work to claim")
	}
	return operation
}

func (machine *machine) result(t *testing.T, operation *protocol.Operation, result protocol.Result) (int, []byte) {
	t.Helper()
	result.Attempt, result.Placement = operation.Attempt, operation.Placement
	return machine.send(t, http.MethodPost, protocol.PathOperations+"/"+operation.ID+"/results", result)
}

func (machine *machine) succeed(t *testing.T, operation *protocol.Operation) {
	t.Helper()
	result := protocol.Result{Status: protocol.StatusSucceeded}
	if operation.Kind == protocol.KindRemove {
		delete(machine.instances, operation.InstanceID)
	} else {
		state := protocol.StateStopped
		if operation.Running {
			state = protocol.StateRunning
		}
		seen := machine.instances[operation.InstanceID]
		seen.ID, seen.State, seen.Ready = operation.InstanceID, state, operation.Running
		seen.Placement = operation.Placement
		if operation.Release != nil {
			seen.ReleaseID = operation.Release.ID
		}
		machine.instances[operation.InstanceID] = seen
		result.Instance = &seen
	}
	if status, content := machine.result(t, operation, result); status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
}

func (machine *machine) fail(t *testing.T, operation *protocol.Operation, code, message string) {
	t.Helper()
	status, content := machine.result(t, operation, protocol.Result{
		Status: protocol.StatusFailed, Code: code, Message: message, RolledBack: true,
	})
	if status != 204 {
		t.Fatalf("result: %d %s", status, content)
	}
}

// drain finishes everything the machines can claim and returns how many operations that was.
func drain(t *testing.T, machines ...*machine) int {
	t.Helper()
	count := 0
	for busy := true; busy; {
		busy = false
		for _, machine := range machines {
			for operation := machine.claim(t); operation != nil; operation = machine.claim(t) {
				machine.succeed(t, operation)
				count++
				busy = true
			}
		}
	}
	return count
}
