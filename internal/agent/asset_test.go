package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/protocol"
)

type assetServers struct {
	control *httptest.Server
	storage *httptest.Server
	client  *Client
	direct  bool
	leaked  []string

	mutex sync.Mutex
	serve http.HandlerFunc
}

// answer changes what the servers do while earlier requests may still be ending.
func (servers *assetServers) answer(serve http.HandlerFunc) {
	servers.mutex.Lock()
	defer servers.mutex.Unlock()
	servers.serve = serve
}

func (servers *assetServers) respond(w http.ResponseWriter, r *http.Request) {
	servers.mutex.Lock()
	serve := servers.serve
	servers.mutex.Unlock()
	serve(w, r)
}

func newAssetServers(t *testing.T, content []byte) *assetServers {
	t.Helper()
	servers := &assetServers{direct: true}
	servers.serve = func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(content))
	}
	servers.storage = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get(protocol.HeaderVersion) != "" {
			servers.leaked = append(servers.leaked, r.URL.Path)
		}
		servers.respond(w, r)
	}))
	servers.control = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}
		if strings.HasSuffix(r.URL.Path, "/content") {
			servers.respond(w, r)

			return
		}
		location := protocol.Location{}
		if servers.direct {
			location.Address = servers.storage.URL + "/object?signature=private"
		}
		_ = json.NewEncoder(w).Encode(location)
	}))
	t.Cleanup(servers.control.Close)
	t.Cleanup(servers.storage.Close)
	client, err := NewClient(servers.control.URL, "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	servers.client = client

	return servers
}

func TestAssetIsReadFromAnOffset(t *testing.T) {
	content := []byte("0123456789")
	servers := newAssetServers(t, content)
	whole := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(content) }
	ranged := servers.serve
	for name, setup := range map[string]func(){
		"storage":            func() { servers.direct, servers.serve = true, ranged },
		"control plane":      func() { servers.direct, servers.serve = false, ranged },
		"without range":      func() { servers.direct, servers.serve = true, whole },
		"without range here": func() { servers.direct, servers.serve = false, whole },
	} {
		setup()
		body, err := servers.client.Retrieve(context.Background(), "abc", 4)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		received, err := io.ReadAll(body)
		if err != nil || string(received) != "456789" {
			t.Errorf("%s: received %q, %v", name, received, err)
		}
		_ = body.Close()
	}
	if len(servers.leaked) != 0 {
		t.Error("the agent sent its credential to storage")
	}
}

func TestAssetErrorsDoNotContainTheAddress(t *testing.T) {
	servers := newAssetServers(t, nil)
	servers.answer(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	_, refused := servers.client.Retrieve(context.Background(), "abc", 0)
	servers.answer(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	_, broken := servers.client.Retrieve(context.Background(), "abc", 0)
	servers.answer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://elsewhere.invalid", http.StatusFound)
	})
	_, redirected := servers.client.Retrieve(context.Background(), "abc", 0)
	for _, err := range []error{refused, broken, redirected} {
		if err == nil || strings.Contains(err.Error(), "signature") || !isTransient(err) {
			t.Errorf("err = %v", err)
		}
	}
}

func TestStalledAssetDownloadEnds(t *testing.T) {
	servers := newAssetServers(t, nil)
	release := make(chan struct{})
	defer close(release)
	servers.serve = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("some"))
		_ = http.NewResponseController(w).Flush()
		<-release
	}
	body, err := servers.client.Retrieve(context.Background(), "abc", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	body.(*stream).limit = 50 * time.Millisecond
	if received, err := io.ReadAll(body); !errors.Is(err, errQuiet) || string(received) != "some" {
		t.Fatalf("received %q, %v", received, err)
	}
}
