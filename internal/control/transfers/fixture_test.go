package transfers_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete

	partSize = 16 << 20
)

type object = map[string]any

func check(t testing.TB, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func digest(content []byte) string {
	sum := sha256.Sum256(content)

	return hex.EncodeToString(sum[:])
}

func generate(seed byte, size int) []byte {
	content := make([]byte, size)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(content)

	return content
}

// line is a network connection to a server. It can be slow, break, and lead to another server.
type line struct {
	URL string

	target atomic.Pointer[string]

	// delay applies in each direction, and window bounds the bytes that a connection has on their way, as TCP does.
	delay  time.Duration
	window int

	mutex sync.Mutex
	open  map[net.Conn]struct{}
}

func connect(t *testing.T, target string, delay time.Duration, window int) *line {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)

	line := &line{URL: "http://" + listener.Addr().String(), delay: delay, window: window, open: map[net.Conn]struct{}{}}
	line.lead(target)

	var serving sync.WaitGroup

	serving.Go(func() {
		for {
			near, err := listener.Accept()

			if err != nil {
				return
			}

			serving.Go(func() { line.serve(near) })
		}
	})

	t.Cleanup(func() {
		_ = listener.Close()
		line.sever()
		serving.Wait()
	})

	return line
}

func (line *line) lead(target string) { line.target.Store(&target) }

func (line *line) sever() {
	line.mutex.Lock()
	defer line.mutex.Unlock()

	for connection := range line.open {
		_ = connection.Close()
	}
}

func (line *line) serve(near net.Conn) {
	far, err := net.Dial("tcp", (*line.target.Load())[len("http://"):])

	if err != nil {
		_ = near.Close()

		return
	}

	line.mutex.Lock()
	line.open[near], line.open[far] = struct{}{}, struct{}{}
	line.mutex.Unlock()

	var pumps sync.WaitGroup

	pumps.Go(func() { line.pump(near, far) })
	pumps.Go(func() { line.pump(far, near) })
	pumps.Wait()

	line.mutex.Lock()
	delete(line.open, near)
	delete(line.open, far)
	line.mutex.Unlock()
}

func (line *line) pump(from, to net.Conn) {
	defer from.Close()
	defer to.Close()

	if line.delay == 0 {
		_, _ = io.Copy(to, from)

		return
	}

	type packet struct {
		content []byte
		due     time.Time
	}

	const size = 32 << 10

	flying := make(chan struct{}, line.window/size)
	queue := make(chan packet, cap(flying))

	go func() {
		defer close(queue)

		for {
			flying <- struct{}{}
			content := make([]byte, size)
			count, err := from.Read(content)

			if err != nil {
				return
			}

			queue <- packet{content: content[:count], due: time.Now().Add(line.delay)}
		}
	}()

	broken := false

	for packet := range queue {
		time.Sleep(time.Until(packet.due))

		if _, err := to.Write(packet.content); err != nil && !broken {
			broken = true
			_ = from.Close()
		}

		// The acknowledgement travels back before more can be sent.
		time.AfterFunc(line.delay, func() { <-flying })
	}
}

// node is an agent with one deployed instance.
type node struct {
	*testing.T
	name      string
	line      *line
	directory string
	id        uuid.UUID
	instance  uuid.UUID
	placement int64
	scope     uuid.UUID
	pace      int64
	process   *agent.Agent
	stop      func()
}

type fixture struct {
	*testing.T
	control     *controltest.Control
	root        *controltest.Caller
	core        *transfers.Handler
	content     *assets.Handler
	storage     string
	workspace   generated.Workspace
	prefix      string
	environment uuid.UUID
	author      access.Principal
}

func newFixture(t *testing.T, options ...func(*settings.Settings)) *fixture {
	t.Helper()

	storage := t.TempDir()
	options = append([]func(*settings.Settings){func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Directory: storage, Limit: 1 << 40}
	}}, options...)
	control := controltest.Start(t, options...)
	f := &fixture{T: t, control: control, root: control.Setup(t), storage: storage}
	f.workspace, f.prefix = controltest.Tenant(t, f.root, "main")
	f.environment = controltest.Expect[generated.Environment](
		t, f.root, 201, post, f.prefix+"/environments", object{"slug": "live", "name": "Live"},
	).ID
	f.author = f.principal("root@example.com")
	f.core = transfers.NewHandler(control.Pool, transfers.Options{
		Limits: transfers.Defaults(), Logger: slog.New(slog.DiscardHandler),
		Masters: func() ([][]byte, error) { return [][]byte{make([]byte, 32)}, nil },
	})

	store, err := asset.NewLocal(storage)
	check(t, err)
	f.content = assets.NewHandler(control.Pool, shelf{store}, 1<<40, governance.Gate{}, f.core, nil, slog.New(slog.DiscardHandler))

	return f
}

// join starts another server that people reach under the same address and that shares the storage.
func (f *fixture) join(options ...func(*settings.Settings)) *controltest.Control {
	f.Helper()

	options = append([]func(*settings.Settings){func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Directory: f.storage, Limit: 1 << 40}
		configured.Origin, _ = url.Parse(f.control.URL)
	}}, options...)

	return controltest.Join(f, f.control, options...)
}

func (f *fixture) principal(email string) access.Principal {
	f.Helper()

	found := access.Principal{Kind: access.KindUser}

	check(f, f.control.Pool.QueryRow(f.Context(), "SELECT id, name FROM users WHERE email = $1", email).Scan(&found.ID, &found.Name))

	return found
}

func (f *fixture) execute(statement string, arguments ...any) {
	f.Helper()

	_, err := f.control.Pool.Exec(f.Context(), statement, arguments...)
	check(f, err)
}

func (f *fixture) count(statement string, arguments ...any) int {
	f.Helper()

	var count int

	check(f, f.control.Pool.QueryRow(f.Context(), statement, arguments...).Scan(&count))

	return count
}

func (f *fixture) expect(caller *controltest.Caller, status int, method, path string, body any) {
	f.Helper()

	controltest.Expect[any](f, caller, status, method, f.prefix+path, body)
}

func (f *fixture) scope(slug string) uuid.UUID {
	f.Helper()

	return controltest.Expect[generated.Scope](f, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": f.workspace.RootScopeID, "kind": "application", "slug": slug, "name": slug}).ID
}

// member returns somebody with a role at a scope, and the grant that gives it.
func (f *fixture) member(name, role string, scope uuid.UUID) (*controltest.Caller, uuid.UUID) {
	f.Helper()

	email := name + "@example.com"
	created := controltest.Expect[generated.Member](f, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})
	grant := controltest.Expect[generated.Grant](f, f.root, 201, post, f.prefix+"/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope})

	return f.control.Enter(f, email), grant.ID
}

// guest is somebody whose only access is an operator's grant on a group that includes instances.
type guest struct {
	*controltest.Caller

	group uuid.UUID
}

func (f *fixture) covering(name string, nodes ...*node) guest {
	f.Helper()

	email := name + "@example.com"
	instances := make([]uuid.UUID, len(nodes))

	for index, node := range nodes {
		instances[index] = node.instance
	}

	created := controltest.Expect[generated.Member](f, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})
	group := controltest.Expect[generated.Scope](f, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": f.workspace.RootScopeID, "kind": "group", "slug": name, "name": name})

	f.expect(f.root, 200, patch, "/scopes/"+group.ID.String()+"/contents",
		object{"version": 1, "includeInstanceIds": instances})
	f.expect(f.root, 201, post, "/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": "operator", "scopeId": group.ID})

	return guest{Caller: f.control.Enter(f, email), group: group.ID}
}

// place starts an agent behind a line of its own and deploys an instance to it.
func (f *fixture) place(name string, target string, delay time.Duration, window int) *node {
	f.Helper()

	node := &node{
		T: f.T, name: name, line: connect(f.T, target, delay, window), directory: f.TempDir(), scope: f.scope(name),
	}
	token := controltest.Expect[generated.EnrolmentCreated](f, f.root, 201, post, f.prefix+"/enrolments", object{}).Token
	node.start(token)

	draft := controltest.Expect[generated.Draft](f, f.root, 201, post, f.prefix+"/drafts", object{"title": "Draft"})
	path := "/drafts/" + draft.ID.String()

	f.expect(f.root, 200, put, path+"/changes",
		object{"scopeId": node.scope, "kind": "workload", "path": "workload", "workload": object{}})
	f.expect(f.root, 201, post, path+"/publish", object{})
	f.expect(f.root, 200, put, "/applications/"+node.scope.String()+"/targets/"+f.environment.String(),
		object{"replicas": 1, "provider": "files", "labels": object{"node": name}})

	release := controltest.Expect[generated.Release](f, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": node.scope, "environmentId": f.environment})
	deployment := controltest.Expect[generated.Deployment](
		f, f.root, 201, post, f.prefix+"/deployments", object{"releaseId": release.ID},
	)

	f.await("deployment", time.Minute, func() bool {
		return f.count("SELECT count(*) FROM deployments WHERE id = $1 AND state = 'succeeded'", deployment.ID) == 1
	})

	check(f, f.control.Pool.QueryRow(
		f.Context(), "SELECT id, agent_id, placement FROM instances WHERE application_id = $1", node.scope,
	).Scan(&node.instance, &node.id, &node.placement))

	return node
}

func (node *node) start(token string) {
	node.Helper()

	process, err := agent.New(agent.Settings{
		Address: node.line.URL, Token: token, Directory: node.directory, Name: node.name,
		Labels: map[string]string{"node": node.name}, Providers: []agent.Provider{agent.Files{}},
		Substitute: resolve.Substitute, Grace: time.Second, Pace: node.pace,
		Logger: slog.New(slog.NewTextHandler(node.Output(), &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	check(node, err)

	node.process = process
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- process.Run(ctx) }()

	node.stop = sync.OnceFunc(func() {
		cancel()

		if err := <-done; err != nil {
			node.Errorf("agent %s: %v", node.name, err)
		}
	})

	node.Cleanup(node.stop)
}

func (node *node) path(name string) string {
	return filepath.Join(node.directory, "instances", node.instance.String(), "files", filepath.FromSlash(name))
}

// remains returns every file that a transfer keeps on the machine until it ends.
func (node *node) remains() []string {
	node.Helper()

	var found []string

	for _, pattern := range []string{
		filepath.Join(node.directory, "transfers", "*"), filepath.Join(filepath.Dir(node.path("x")), "*transfer-*"),
	} {
		names, err := filepath.Glob(pattern)
		check(node, err)

		found = append(found, names...)
	}

	return found
}

func (node *node) end(permission access.Permission, environment uuid.UUID, name string) transfers.End {
	return transfers.End{
		Kind: transfers.KindAgent, Scope: node.scope, Environment: &environment, Permission: permission,
		Agent: node.id, Instance: node.instance, Placement: node.placement, Details: transfers.Details{Path: name},
	}
}

// copy begins a transfer of a file between two instances.
func (f *fixture) copy(source, target *node, from, to string) uuid.UUID {
	f.Helper()

	return f.begin(f.author, transfers.Draft{
		Workspace: f.workspace.ID, Purpose: "copy", Class: 3,
		Source: source.end(access.FileRead, f.environment, from), Target: target.end(access.FileWrite, f.environment, to),
	})
}

func (f *fixture) begin(author access.Principal, draft transfers.Draft) uuid.UUID {
	f.Helper()

	var id uuid.UUID

	ctx := access.Attach(f.Context(), author)

	check(f, pgx.BeginFunc(ctx, f.control.Pool, func(tx pgx.Tx) error {
		begun, err := f.core.Begin(ctx, tx, draft)

		if err == nil {
			id = begun.ID
		}

		return err
	}))

	return id
}

func (f *fixture) show(id uuid.UUID) generated.Transfer {
	f.Helper()

	return controltest.Expect[generated.Transfer](f, f.root, 200, get, f.prefix+"/transfers/"+id.String(), nil)
}

func (f *fixture) await(what string, patience time.Duration, done func() bool) {
	f.Helper()

	for limit := time.Now().Add(patience); !done(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(limit) {
			f.Fatalf("%s did not happen within %s", what, patience)
		}
	}
}

// reach waits until a transfer has a state, and fails at once when it ends in another.
func (f *fixture) reach(id uuid.UUID, state string, patience time.Duration) generated.Transfer {
	f.Helper()

	var found generated.Transfer

	f.await("transfer "+state, patience, func() bool {
		found = f.show(id)

		if found.FinishedAt != nil && string(found.State) != state {
			code := ""

			if found.Code != nil {
				code = *found.Code
			}

			f.Fatalf("the transfer ended as %s with %q instead of %s", found.State, code, state)
		}

		return string(found.State) == state
	})

	return found
}

// upload begins an upload of an asset, which is a transfer from a client to storage.
func (f *fixture) upload(caller *controltest.Caller, scope uuid.UUID, name string, sum string, size int64) uuid.UUID {
	f.Helper()

	return controltest.Expect[generated.Upload](f, caller, 201, post, f.prefix+"/uploads",
		object{"scopeId": scope, "name": name, "digest": sum, "size": size}).ID
}

// write sends one part through the public endpoint.
func (f *fixture) write(
	server string, caller *controltest.Caller, id uuid.UUID, offset int64, sum string, size int64, content io.Reader,
) (int, string) {
	address := server + "/api/v1" + f.prefix + "/transfers/" + id.String() + "/content?offset=" + number(offset)
	request, err := http.NewRequestWithContext(f.Context(), put, address, content)

	if err != nil {
		return 0, err.Error()
	}

	caller.Authorise(request)
	request.ContentLength = size
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set(protocol.HeaderDigest, protocol.FormatDigest(sum))

	return answer(http.DefaultClient.Do(request))
}

func number(value int64) string {
	encoded, _ := json.Marshal(value)

	return string(encoded)
}

func answer(response *http.Response, err error) (int, string) {
	if err != nil {
		return 0, err.Error()
	}

	defer response.Body.Close()

	content, _ := io.ReadAll(response.Body)

	var failure generated.ErrorBody

	_ = json.Unmarshal(content, &failure)

	return response.StatusCode, failure.Error.Code
}

// impostor speaks for an agent that has stopped, so that a test decides about every request.
type impostor struct {
	*fixture
	server     string
	credential string
}

func (f *fixture) impersonate(node *node) *impostor {
	f.Helper()

	node.stop()

	content, err := os.ReadFile(filepath.Join(node.directory, "identity.json"))
	check(f, err)

	var stored struct {
		Credential string `json:"credential"`
	}

	check(f, json.Unmarshal(content, &stored))

	return &impostor{fixture: f, server: f.control.URL, credential: stored.Credential}
}

func (i *impostor) send(method, path string, body io.Reader, header map[string]string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(i.Context(), method, i.server+protocol.PathTransfers+path, body)

	if err != nil {
		return nil, err
	}

	request.Header.Set("Authorization", "Bearer "+i.credential)
	request.Header.Set(protocol.HeaderVersion, number(protocol.Version))

	for name, value := range header {
		request.Header.Set(name, value)
	}

	return http.DefaultClient.Do(request)
}

// tell sends a message, and returns the status and the code of a refusal.
func (i *impostor) tell(path string, message any, target any) (int, string) {
	i.Helper()

	encoded, err := json.Marshal(message)
	check(i, err)
	response, err := i.send(post, path, bytes.NewReader(encoded), nil)
	check(i, err)

	if response.StatusCode != http.StatusOK {
		return answer(response, nil)
	}

	defer response.Body.Close()

	if target != nil {
		check(i, json.NewDecoder(response.Body).Decode(target))
	}

	return response.StatusCode, ""
}

func (i *impostor) claim() *protocol.Transfer {
	i.Helper()

	var offer protocol.TransferOffer

	if status, code := i.tell("/claims", protocol.TransferQuery{WaitSeconds: 10}, &offer); status != 200 {
		i.Fatalf("the claim returned %d %s", status, code)
	}

	if offer.Transfer == nil {
		i.Fatal("nothing was offered")
	}

	return offer.Transfer
}

func (i *impostor) renew(claimed *protocol.Transfer, renewal protocol.TransferRenewal) (protocol.TransferDirective, string) {
	i.Helper()

	var directive protocol.TransferDirective

	renewal.Attempt = claimed.Attempt

	if renewal.Phase == "" {
		renewal.Phase = protocol.TransferMoving
	}

	_, code := i.tell("/"+claimed.ID+"/renewals", renewal, &directive)

	return directive, code
}

func (i *impostor) part(claimed *protocol.Transfer, offset int64) string {
	return "/" + claimed.ID + "/parts/" + number(offset) + "?attempt=" + number(claimed.Attempt)
}

func (i *impostor) deliver(claimed *protocol.Transfer, offset int64, content []byte, sum string) (int, string) {
	return answer(i.send(put, i.part(claimed, offset), bytes.NewReader(content), map[string]string{
		protocol.HeaderDigest: protocol.FormatDigest(sum),
	}))
}

func (i *impostor) fetch(claimed *protocol.Transfer, offset int64) ([]byte, error) {
	response, err := i.send(get, i.part(claimed, offset), nil, nil)

	if err != nil {
		return nil, err
	}

	defer response.Body.Close()

	return io.ReadAll(response.Body)
}

// shelf is the store of the server that the test runs, without the checks that the server makes.
type shelf struct {
	asset.Store
}

func (shelf shelf) Assigned() bool {
	return true
}

func (shelf shelf) Assign(ctx context.Context) (storage.Place, error) {
	return shelf.Find(ctx, settings.ProfileAssets)
}

func (shelf shelf) Find(_ context.Context, profile string) (storage.Place, error) {
	return storage.Place{Store: shelf.Store, Profile: profile}, nil
}
