package workflows_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/workflows"
)

// fakeWork is work that ends when the test completes it or its context ends.
type fakeWork struct {
	ref uuid.UUID

	once sync.Once

	done chan struct{}

	mutex sync.Mutex

	err error
}

func newFakeWork() *fakeWork {
	return &fakeWork{ref: uuid.New(), done: make(chan struct{})}
}

func (work *fakeWork) Reference() uuid.UUID { return work.ref }

func (work *fakeWork) Wait(ctx context.Context) error {
	select {
	case <-work.done:
		work.mutex.Lock()
		defer work.mutex.Unlock()

		return work.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (work *fakeWork) complete(err error) {
	work.once.Do(func() {
		work.mutex.Lock()
		work.err = err
		work.mutex.Unlock()

		close(work.done)
	})
}

// fakeActions records every action and keeps one work per idempotency key.
type fakeActions struct {
	mutex sync.Mutex

	powerCalls map[string]int

	backupCalls map[string]int

	deployCalls map[string]int

	commands []workflows.CommandRequest

	works map[string]*fakeWork

	powerHook func(ctx context.Context, request workflows.PowerRequest, work *fakeWork) (workflows.Work, error)

	commandHook func(ctx context.Context, request workflows.CommandRequest) error

	backupHook func(ctx context.Context, request workflows.BackupRequest, work *fakeWork) (workflows.Work, error)

	deployHook func(ctx context.Context, request workflows.DeployRequest, work *fakeWork) (workflows.Work, error)
}

func newFakeActions() *fakeActions {
	return &fakeActions{
		powerCalls: map[string]int{}, backupCalls: map[string]int{}, deployCalls: map[string]int{},
		works: map[string]*fakeWork{},
	}
}

// work returns the work for a key, creating immediate success unless a hook controls completion.
func (actions *fakeActions) workFor(kind string, key string, controlled bool) *fakeWork {
	actions.mutex.Lock()
	defer actions.mutex.Unlock()

	full := kind + ":" + key

	if existing, ok := actions.works[full]; ok {
		return existing
	}

	created := newFakeWork()
	actions.works[full] = created

	if !controlled {
		created.complete(nil)
	}

	return created
}

func (actions *fakeActions) Power(ctx context.Context, request workflows.PowerRequest) (workflows.Work, error) {
	actions.mutex.Lock()
	actions.powerCalls[request.Key]++
	hook := actions.powerHook
	actions.mutex.Unlock()

	work := actions.workFor("power", request.Key, hook != nil)

	if hook != nil {
		return hook(ctx, request, work)
	}

	return work, nil
}

func (actions *fakeActions) Command(ctx context.Context, request workflows.CommandRequest) error {
	actions.mutex.Lock()
	actions.commands = append(actions.commands, request)
	hook := actions.commandHook
	actions.mutex.Unlock()

	if hook != nil {
		return hook(ctx, request)
	}

	return nil
}

func (actions *fakeActions) Backup(ctx context.Context, request workflows.BackupRequest) (workflows.Work, error) {
	actions.mutex.Lock()
	actions.backupCalls[request.Key]++
	hook := actions.backupHook
	actions.mutex.Unlock()

	work := actions.workFor("backup", request.Key, hook != nil)

	if hook != nil {
		return hook(ctx, request, work)
	}

	return work, nil
}

func (actions *fakeActions) Deploy(ctx context.Context, request workflows.DeployRequest) (workflows.Work, error) {
	actions.mutex.Lock()
	actions.deployCalls[request.Key]++
	hook := actions.deployHook
	actions.mutex.Unlock()

	work := actions.workFor("deploy", request.Key, hook != nil)

	if hook != nil {
		return hook(ctx, request, work)
	}

	return work, nil
}

func (actions *fakeActions) work(kind string, key string) *fakeWork {
	actions.mutex.Lock()
	defer actions.mutex.Unlock()

	return actions.works[kind+":"+key]
}

func (actions *fakeActions) keys(kind string) []string {
	prefix := kind + ":"

	actions.mutex.Lock()
	defer actions.mutex.Unlock()

	var keys []string

	for key := range actions.works {
		if len(key) > len(prefix) && key[:len(prefix)] == prefix {
			keys = append(keys, key[len(prefix):])
		}
	}

	return keys
}

// tenant is a workspace with a group containing one application with two instances, and a second application with one
// instance outside the group.
type tenant struct {
	workspace uuid.UUID

	root uuid.UUID

	group uuid.UUID

	appOne uuid.UUID

	appTwo uuid.UUID

	environment uuid.UUID

	user uuid.UUID

	userName string

	instances []uuid.UUID
}

func seedTenant(t *testing.T, pool *pgxpool.Pool) *tenant {
	t.Helper()

	suffix := uuid.NewString()[:8]
	made := &tenant{
		workspace: uuid.New(), root: uuid.New(), group: uuid.New(), appOne: uuid.New(), appTwo: uuid.New(),
		environment: uuid.New(), user: uuid.New(), userName: "User " + suffix,
	}

	_, err := pool.Exec(
		t.Context(),
		"INSERT INTO users (id, email, name, password_hash) VALUES ($1, $2, $3, '')",
		made.user, suffix+"@example.com", made.userName,
	)

	if err != nil {
		t.Fatal(err)
	}

	err = database.Transact(t.Context(), pool, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		batch.Queue("SET CONSTRAINTS ALL DEFERRED")
		batch.Queue(
			"INSERT INTO workspaces (id, slug, name, root_scope_id) VALUES ($1, $2, $2, $3)",
			made.workspace, "ws-"+suffix, made.root,
		)
		batch.Queue(
			`INSERT INTO scopes (id, workspace_id, kind, slug, name, lineage)
			 VALUES ($1, $2, 'root', '', 'Root', ARRAY[$1::uuid])`,
			made.root, made.workspace,
		)
		return tx.SendBatch(t.Context(), batch).Close()
	})

	if err != nil {
		t.Fatal(err)
	}

	exec := func(statement string, arguments ...any) {
		t.Helper()

		if _, err := pool.Exec(t.Context(), statement, arguments...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	exec("INSERT INTO members (workspace_id, user_id) VALUES ($1, $2)", made.workspace, made.user)
	exec(
		"INSERT INTO grants (id, workspace_id, user_id, role, scope_id) VALUES (gen_random_uuid(), $1, $2, 'admin', $3)",
		made.workspace, made.user, made.root,
	)
	exec(
		`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		 VALUES ($1, $2, $3, 'group', 'team', 'Team', ARRAY[$3::uuid, $1::uuid])`,
		made.group, made.workspace, made.root,
	)
	exec(
		`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		 VALUES ($1, $2, $4, 'application', 'lobby', 'Lobby', ARRAY[$3::uuid, $4::uuid, $1::uuid])`,
		made.appOne, made.workspace, made.root, made.group,
	)
	exec(
		`INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		 VALUES ($1, $2, $3, 'application', 'arena', 'Arena', ARRAY[$3::uuid, $1::uuid])`,
		made.appTwo, made.workspace, made.root,
	)
	exec(
		"INSERT INTO environments (id, workspace_id, slug, name) VALUES ($1, $2, 'live', 'Live')",
		made.environment, made.workspace,
	)

	for index, application := range []uuid.UUID{made.appOne, made.appOne, made.appTwo} {
		exec(
			`INSERT INTO targets (id, workspace_id, application_id, environment_id, replicas, provider)
			 VALUES (gen_random_uuid(), $1, $2, $3, 2, 'docker') ON CONFLICT DO NOTHING`,
			made.workspace, application, made.environment,
		)
		instance := uuid.New()

		exec(
			`INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
			 VALUES ($1, $2, $3, $4, $5, $6, 'docker')`,
			instance, made.workspace, application, made.environment, index, "instance-"+string(rune('a'+index)),
		)
		made.instances = append(made.instances, instance)
	}

	return made
}

// startHandler runs a workflow handler until stop is called.
func startHandler(
	t *testing.T,
	pool *pgxpool.Pool,
	actions workflows.Actions,
	change func(*workflows.Options),
) (*workflows.Handler, func()) {
	t.Helper()

	options := workflows.Options{
		Actions: actions, PollInterval: 10 * time.Millisecond, ClaimDuration: 2 * time.Second,
		ScheduleGrace: 5 * time.Second, RetryDelay: time.Millisecond, Capacity: 8,
	}

	if change != nil {
		change(&options)
	}

	handler := workflows.NewHandler(pool, options)
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})

	go func() {
		defer close(finished)

		handler.Run(ctx)
	}()

	stopped := sync.OnceFunc(func() {
		cancel()
		<-finished
	})

	t.Cleanup(stopped)

	return handler, stopped
}

type others struct{ generated.ServerInterface }

// surface serves the generated contract with a test principal attached from a header.
type surface struct {
	others

	*workflows.Handler
}

type testServer struct {
	url string

	pool *pgxpool.Pool
}

func serveHTTP(t *testing.T, pool *pgxpool.Pool, handler *workflows.Handler) *testServer {
	t.Helper()

	attach := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := r.Header.Get("X-Test-User")

			if raw != "" {
				id, err := uuid.Parse(raw)

				if err != nil {
					t.Errorf("bad test user: %v", err)
				} else {
					var name string

					if err := pool.QueryRow(r.Context(), "SELECT name FROM users WHERE id = $1", id).Scan(&name); err != nil {
						t.Errorf("unknown test user: %v", err)
					} else {
						r = r.WithContext(access.Attach(r.Context(), access.Principal{
							Kind: access.KindUser, ID: id, Name: name,
						}))
					}
				}
			}

			next.ServeHTTP(w, r)
		})
	}

	mux := http.NewServeMux()
	generated.HandlerWithOptions(surface{Handler: handler}, generated.StdHTTPServerOptions{
		BaseURL: "/api/v1", BaseRouter: mux, Middlewares: []generated.MiddlewareFunc{attach},
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return &testServer{url: server.URL, pool: pool}
}

type reply struct {
	status int

	body []byte
}

func (server *testServer) call(t *testing.T, method string, path string, user uuid.UUID, body any) reply {
	t.Helper()

	var content []byte

	if body != nil {
		encoded, err := json.Marshal(body)

		if err != nil {
			t.Fatal(err)
		}

		content = encoded
	}

	request, err := http.NewRequestWithContext(
		t.Context(), method, server.url+"/api/v1"+path, bytes.NewReader(content),
	)

	if err != nil {
		t.Fatal(err)
	}

	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	if user != uuid.Nil {
		request.Header.Set("X-Test-User", user.String())
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	var buffer bytes.Buffer

	if _, err := buffer.ReadFrom(response.Body); err != nil {
		t.Fatal(err)
	}

	return reply{status: response.StatusCode, body: buffer.Bytes()}
}

func waitFor(t *testing.T, timeout time.Duration, condition func() bool, subject string) {
	t.Helper()

	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if condition() {
			return
		}

		time.Sleep(10 * time.Millisecond)
	}

	t.Fatalf("timed out waiting for %s", subject)
}

func runState(t *testing.T, pool *pgxpool.Pool, run uuid.UUID) string {
	t.Helper()

	var state string

	if err := pool.QueryRow(t.Context(), "SELECT state FROM workflow_runs WHERE id = $1", run).Scan(&state); err != nil {
		t.Fatal(err)
	}

	return state
}

func runID(t *testing.T, response reply) uuid.UUID {
	t.Helper()

	var parsed struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(response.body, &parsed); err != nil {
		t.Fatalf("decode run: %v: %s", err, response.body)
	}

	id, err := uuid.Parse(parsed.ID)

	if err != nil {
		t.Fatal(err)
	}

	return id
}

func waitRun(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, states ...string) string {
	t.Helper()

	var final string

	waitFor(t, 8*time.Second, func() bool {
		final = runState(t, pool, id)

		for _, state := range states {
			if final == state {
				return true
			}
		}

		return false
	}, "run state "+final)

	return final
}
