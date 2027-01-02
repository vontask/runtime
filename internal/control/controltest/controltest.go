// Package controltest runs the whole control plane for tests and calls it as different principals.
package controltest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/server"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/transfers"
)

const (
	SetupToken = "setup-token-for-tests"

	Password = "correct horse battery"
)

// Control is a running server with its own database.
type Control struct {
	Pool *pgxpool.Pool

	URL string

	// Logs holds what the server logged. A request is logged after its response is sent.
	Logs *Journal

	// Server is what answers at URL.
	Server *server.Server

	// assets and storage are shared with servers that join, because all servers must store files in the same place.
	assets settings.Assets

	storage settings.Storage

	seeds *Seeds

	stop func()
}

// Stop ends the server as the end of its process would, and returns when its background work has finished. Others on the
// same database go on.
func (control *Control) Stop() {
	control.stop()
}

// Journal is a buffer that the server may write while a test reads it.
type Journal struct {
	mutex sync.Mutex

	content bytes.Buffer
}

func (journal *Journal) Write(content []byte) (int, error) {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.Write(content)
}

func (journal *Journal) String() string {
	journal.mutex.Lock()

	defer journal.mutex.Unlock()

	return journal.content.String()
}

// Caller sends requests with one credential.
type Caller struct {
	URL string

	Token string

	Cookie *http.Cookie

	Origin string

	// Header is added to every request.
	Header http.Header

	seeds *Seeds
}

// Response is a received reply.
type Response struct {
	Status int

	Header http.Header

	Body []byte
}

// Start serves a control plane until the test ends. Options change its settings first.
func Start(t testing.TB, options ...func(*settings.Settings)) *Control {
	t.Helper()

	return serve(t, databasetest.Open(t), &Seeds{}, options...)
}

// Join serves a second control plane on the same database, as another replica would.
func Join(t testing.TB, control *Control, options ...func(*settings.Settings)) *Control {
	t.Helper()

	share := func(configured *settings.Settings) {
		configured.Assets = control.assets
		configured.Storage = control.storage
	}

	return serve(t, control.Pool, control.seeds, append([]func(*settings.Settings){share}, options...)...)
}

// Serve serves a control plane on a database that a test has prepared, such as a restored one.
func Serve(t testing.TB, pool *pgxpool.Pool, options ...func(*settings.Settings)) *Control {
	t.Helper()

	return serve(t, pool, &Seeds{}, options...)
}

func serve(t testing.TB, pool *pgxpool.Pool, seeds *Seeds, options ...func(*settings.Settings)) *Control {
	t.Helper()

	listener := httptest.NewUnstartedServer(nil)
	address := "http://" + listener.Listener.Addr().String()
	origin, _ := url.Parse(address)
	logs := &Journal{}

	configured := settings.Settings{
		Origin: origin,
		Setup:  SetupToken,
		Masters: func() ([][]byte, error) {
			return [][]byte{make([]byte, 32)}, nil
		},
		Assets:    settings.Assets{Directory: t.TempDir(), Limit: 1 << 30},
		Transfers: transfers.Defaults(),
	}

	for _, option := range options {
		option(&configured)
	}

	control, err := server.New(t.Context(), pool, configured, slog.New(slog.NewJSONHandler(logs, nil)))

	if err != nil {
		t.Fatal(err)
	}

	background, cancel := context.WithCancel(context.Background())
	wait := control.Start(background)

	listener.Config.Handler = control.Handler()

	listener.Start()

	stop := sync.OnceFunc(func() {
		control.Close()
		listener.Close()
		cancel()
		wait()
	})

	t.Cleanup(func() {
		stop()
		seeds.search(t, pool, logs)
	})

	return &Control{
		Pool: pool, URL: address, Logs: logs, Server: control, assets: configured.Assets, storage: configured.Storage,
		seeds: seeds, stop: stop,
	}
}

// Anonymous returns a caller without a credential.
func (control *Control) Anonymous() *Caller {
	return &Caller{URL: control.URL, Origin: control.URL, seeds: control.seeds}
}

// Bearer returns a caller that uses an API token.
func (control *Control) Bearer(token string) *Caller {
	control.seeds.Add(token)

	return &Caller{URL: control.URL, Token: token, seeds: control.seeds}
}

// Adopt returns the same session or token for this server, after another one on the same database issued it.
func (control *Control) Adopt(caller *Caller) *Caller {
	adopted := *caller

	adopted.URL = control.URL

	if caller.Origin != "" {
		adopted.Origin = control.URL
	}

	return &adopted
}

// Setup creates the first administrator, root@example.com, and returns their session.
func (control *Control) Setup(t testing.TB) *Caller {
	t.Helper()

	return control.open(t, "/setup", generated.SetupComplete{
		Token:    SetupToken,
		Email:    "root@example.com",
		Name:     "Root",
		Password: Password,
	})
}

// Enter returns a new session for a user whose password is Password.
func (control *Control) Enter(t testing.TB, email string) *Caller {
	t.Helper()

	return control.open(t, "/sessions", generated.SessionCreate{Email: email, Password: Password})
}

func (control *Control) open(t testing.TB, path string, body any) *Caller {
	t.Helper()

	response := control.Anonymous().Send(t, http.MethodPost, path, body)

	if response.Status != http.StatusCreated {
		t.Fatalf("POST %s: status %d: %s", path, response.Status, response.Body)
	}

	cookie, err := http.ParseSetCookie(response.Header.Get("Set-Cookie"))

	if err != nil {
		t.Fatal(err)
	}

	control.seeds.Add(cookie.Value)

	return &Caller{URL: control.URL, Cookie: cookie, Origin: control.URL, seeds: control.seeds}
}

// Send performs one request. The path excludes /api/v1. A nil body sends none.
func (caller *Caller) Send(t testing.TB, method string, path string, body any) Response {
	t.Helper()

	var content io.Reader

	if body != nil {
		encoded, err := json.Marshal(body)

		if err != nil {
			t.Fatal(err)
		}

		content = bytes.NewReader(encoded)

		caller.seeds.learn(path, encoded)
	}

	request, err := http.NewRequestWithContext(t.Context(), method, caller.URL+"/api/v1"+path, content)

	if err != nil {
		t.Fatal(err)
	}

	caller.Authorise(request)

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	received, err := io.ReadAll(response.Body)

	if err != nil {
		t.Fatal(err)
	}

	caller.seeds.inspect(t, method, path, received)

	return Response{Status: response.StatusCode, Header: response.Header, Body: received}
}

// Authorise adds the caller's credential to a request built elsewhere.
func (caller *Caller) Authorise(request *http.Request) {
	request.Header.Set("Content-Type", "application/json")

	maps.Copy(request.Header, caller.Header)

	if caller.Origin != "" {
		request.Header.Set("Origin", caller.Origin)
	}

	if caller.Token != "" {
		request.Header.Set("Authorization", "Bearer "+caller.Token)
	}

	if caller.Cookie != nil {
		request.AddCookie(&http.Cookie{Name: caller.Cookie.Name, Value: caller.Cookie.Value})
	}
}

// Expect sends a request, fails the test unless it returns the status, and decodes the body.
func Expect[Result any](t testing.TB, caller *Caller, status int, method string, path string, body any) Result {
	t.Helper()

	response := caller.Send(t, method, path, body)

	if response.Status != status {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, response.Status, status, response.Body)
	}

	var result Result

	if len(response.Body) > 0 {
		if err := json.Unmarshal(response.Body, &result); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}

	return result
}

// Refuse sends a request and fails the test unless it returns the error code.
func Refuse(t testing.TB, caller *Caller, code string, method string, path string, body any) generated.ErrorDetail {
	t.Helper()

	response := caller.Send(t, method, path, body)

	var failure generated.ErrorBody

	if err := json.Unmarshal(response.Body, &failure); err != nil {
		t.Fatalf("%s %s: status %d without a structured error: %s", method, path, response.Status, response.Body)
	}

	if failure.Error.Code != code {
		t.Fatalf("%s %s: code %q, want %q: %s", method, path, failure.Error.Code, code, response.Body)
	}

	if failure.Error.RequestID == "" {
		t.Fatalf("%s %s: error has no request ID", method, path)
	}

	return failure.Error
}

// Tenant creates a workspace as the caller and returns it with its path prefix.
func Tenant(t testing.TB, caller *Caller, slug string) (generated.Workspace, string) {
	t.Helper()

	body := generated.WorkspaceCreate{Slug: slug, Name: slug}
	workspace := Expect[generated.Workspace](t, caller, http.StatusCreated, http.MethodPost, "/workspaces", body)

	return workspace, "/workspaces/" + workspace.ID.String()
}
