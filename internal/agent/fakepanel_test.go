package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"

	"github.com/vontask/runtime/internal/release"
)

// fakeServer is one server of the fake panel together with what its Wings knows.
type fakeServer struct {
	id, user, node, egg, allocation int
	mark, uuid, name, status        string
	image, startup                  string
	environment                     map[string]string
	limits                          map[string]any
	killer                          any
	allocations                     []int
	running                         bool
	starts                          int
	started                         time.Time
}

// fakePanel behaves like a panel with its Wings, as observed on real ones. Applications are HTTP servers on real ports.
type fakePanel struct {
	t       *testing.T
	product string
	server  *httptest.Server
	volumes string

	mutex   sync.Mutex
	servers map[int]*fakeServer
	next    int
	ports   map[int]int
	log     []string
	apps    map[int]*http.Server

	down      bool
	throttled int
	// lose makes the next creations take effect without an answer, and drop ignores power actions silently.
	lose, drop int
	// stuck leaves installations unfinished, and refuse makes Wings reject creations.
	stuck, refuse bool
	admin         bool
	rewritten     string
	// bare says that the present request includes no relationships.
	bare bool
}

func newFakePanel(t *testing.T, product string) *fakePanel {
	fake := &fakePanel{
		t: t, product: product, volumes: t.TempDir(), servers: map[int]*fakeServer{}, ports: map[int]int{},
		apps: map[int]*http.Server{},
	}
	for index := range 4 {
		listener := httptest.NewServer(nil)
		port, _ := strconv.Atoi(listener.URL[strings.LastIndex(listener.URL, ":")+1:])
		listener.Close()
		fake.ports[index+1] = port
	}
	fake.server = httptest.NewServer(fake)
	t.Cleanup(func() {
		fake.server.Close()
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		for _, app := range fake.apps {
			_ = app.Close()
		}
	})

	return fake
}

func (fake *fakePanel) with(change func()) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	change()
}

// provider returns a provider with short waits, which reads containers from the fake.
func (fake *fakePanel) provider(records string) *Panel {
	fake.t.Helper()
	build := NewPterodactyl
	if fake.product == "pelican" {
		build = NewPelican
	}
	panel, err := build(PanelSettings{
		Address: fake.server.URL, ApplicationKey: "app-secret-key", ClientKey: "client-secret-key", Node: 1, User: 2, Egg: 3,
		Volumes: fake.volumes, Records: records, Create: true, Probe: "127.0.0.1", Install: 400 * time.Millisecond,
	})
	if err != nil {
		fake.t.Fatal(err)
	}
	fake.t.Cleanup(func() { _ = panel.Close() })
	panel.tempo = tempo{
		poll: 5 * time.Millisecond, repeat: 40 * time.Millisecond, launch: 2 * time.Second, leave: time.Second,
		echo: 100 * time.Millisecond, fresh: 20 * time.Millisecond,
	}
	panel.inspect = fake.inspect
	panel.measure = func(context.Context) (release.Resources, error) {
		return release.Resources{MemoryBytes: 1 << 30, CPUMillis: 2000}, nil
	}

	return panel
}

func (fake *fakePanel) inspect(_ context.Context, name string) (container.InspectResponse, error) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	for _, server := range fake.servers {
		if server.uuid == name && server.starts > 0 {
			service := map[string]string{"pterodactyl": "Pterodactyl", "pelican": "Pelican"}[fake.product]

			return container.InspectResponse{
				ID:     fmt.Sprintf("c%d-%d", server.id, server.starts),
				Config: &container.Config{Labels: map[string]string{"Service": service, "ContainerType": "server_process"}},
				State:  &container.State{Running: server.running, StartedAt: server.started.Format(time.RFC3339Nano)},
			}, nil
		}
	}

	return container.InspectResponse{}, errdefs.ErrNotFound
}

// boot and halt are what Wings does. The caller holds the lock.
func (fake *fakePanel) boot(server *fakeServer) {
	if server.running {
		return
	}
	server.running = true
	server.starts++
	server.started = time.Now()
	if strings.HasPrefix(server.startup, "serve") {
		app := &http.Server{
			Addr:              fmt.Sprintf("127.0.0.1:%d", fake.ports[server.allocation]),
			Handler:           http.FileServer(http.Dir(filepath.Join(fake.volumes, server.uuid))),
			ReadHeaderTimeout: time.Second,
		}
		fake.apps[server.id] = app
		go func() { _ = app.ListenAndServe() }()
	}
}

func (fake *fakePanel) halt(server *fakeServer) {
	server.running = false
	if app := fake.apps[server.id]; app != nil {
		_ = app.Close()
		delete(fake.apps, server.id)
	}
}

func (fake *fakePanel) deny(writer http.ResponseWriter, status int, code, field, rule string) {
	writer.WriteHeader(status)
	reason := map[string]any{"code": code, "status": strconv.Itoa(status), "detail": "quoted app-secret-value"}
	if field != "" {
		reason["meta"] = map[string]string{"source_field": field, "rule": rule}
	}
	_ = json.NewEncoder(writer).Encode(map[string]any{"errors": []any{reason}})
}

func wrap(object string, attributes any) map[string]any {
	return map[string]any{"object": object, "attributes": attributes}
}

func pageOf(items []any) map[string]any {
	return map[string]any{"object": "list", "data": items, "meta": map[string]any{"pagination": map[string]int{
		"total": len(items), "count": len(items), "per_page": 100, "current_page": 1, "total_pages": 1,
	}}}
}

func (fake *fakePanel) describe(server *fakeServer) map[string]any {
	allocations := []any{}
	for _, id := range server.allocations {
		allocations = append(allocations, wrap("allocation", map[string]any{"id": id, "ip": "0.0.0.0", "port": fake.ports[id], "assigned": true}))
	}
	environment := map[string]any{"STARTUP": server.startup, "P_SERVER_UUID": server.uuid}
	for name, value := range server.environment {
		environment[name] = value
	}
	nullable := func(text string) any {
		if text == "" {
			return nil
		}

		return text
	}

	relationships := any(map[string]any{"allocations": map[string]any{"object": "list", "data": allocations}})
	if fake.bare {
		relationships = []any{}
	}

	return wrap("server", map[string]any{
		"id": server.id, "external_id": nullable(server.mark), "uuid": server.uuid, "name": server.name, "description": "",
		"status": nullable(server.status), "limits": server.limits, "feature_limits": map[string]int{},
		"user": server.user, "node": server.node, "allocation": server.allocation, "egg": server.egg,
		"container":     map[string]any{"startup_command": server.startup, "image": server.image, "environment": environment},
		"relationships": relationships,
	})
}

func (fake *fakePanel) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.bare = !request.URL.Query().Has("include")
	content, _ := io.ReadAll(request.Body)
	path, client := strings.CutPrefix(request.URL.Path, "/api/client")
	path = strings.TrimPrefix(path, "/api/application")
	fake.log = append(fake.log, request.Method+" "+path)
	key := map[bool]string{true: "client-secret-key", false: "app-secret-key"}[client]
	switch {
	case fake.down:
		writer.WriteHeader(http.StatusBadGateway)

		return
	case request.Header.Get("Authorization") != "Bearer "+key:
		fake.deny(writer, http.StatusUnauthorized, "AuthenticationException", "", "")

		return
	case fake.throttled > 0:
		fake.throttled--
		writer.Header().Set("Retry-After", "1")
		fake.deny(writer, http.StatusTooManyRequests, "ThrottleRequestsException", "", "")

		return
	}
	var body map[string]any
	_ = json.Unmarshal(content, &body)
	parts := strings.Split(strings.Trim(path, "/"), "/")
	reply := func(value any) { _ = json.NewEncoder(writer).Encode(value) }
	switch {
	case client && parts[0] == "account":
		reply(wrap("user", map[string]any{"id": 2, "admin": fake.admin}))
	case client:
		fake.power(writer, parts, body)
	case parts[0] == "nodes" && len(parts) == 2:
		node := map[string]any{"id": 1, "maintenance_mode": false, "location_id": 1}
		if fake.product == "pelican" {
			node = map[string]any{"id": 1, "maintenance_mode": false, "daemon_connect": 8080, "tags": []string{}}
		}
		reply(wrap("node", node))
	case parts[0] == "nodes":
		items := []any{}
		for _, id := range slices.Sorted(maps.Keys(fake.ports)) {
			items = append(items, wrap("allocation", map[string]any{"id": id, "ip": "0.0.0.0", "port": fake.ports[id], "assigned": fake.assigned(id)}))
		}
		reply(pageOf(items))
	case parts[0] == "eggs":
		files := any([]any{})
		if fake.rewritten != "" {
			files = map[string]any{fake.rewritten: map[string]any{}}
		}
		reply(wrap("egg", map[string]any{
			"id": 3, "startup": "true", "docker_image": "x", "config": map[string]any{"files": files},
			"relationships": map[string]any{"variables": map[string]any{"data": []any{
				wrap("egg_variable", map[string]any{"env_variable": "GREETING", "default_value": ""}),
			}}},
		}))
	default:
		fake.application(writer, request, parts, body)
	}
}

func (fake *fakePanel) assigned(id int) bool {
	for _, server := range fake.servers {
		if slices.Contains(server.allocations, id) {
			return true
		}
	}

	return false
}

func (fake *fakePanel) power(writer http.ResponseWriter, parts []string, body map[string]any) {
	for _, server := range fake.servers {
		if server.uuid != parts[1] || server.user != 2 {
			continue
		}
		if server.status != "" {
			fake.deny(writer, http.StatusConflict, "ServerStateConflictException", "", "")

			return
		}
		writer.WriteHeader(http.StatusNoContent)
		if fake.drop > 0 {
			fake.drop--

			return
		}
		switch body["signal"] {
		case "start":
			fake.boot(server)
		case "stop", "kill":
			fake.halt(server)
		}

		return
	}
	fake.deny(writer, http.StatusNotFound, "NotFoundHttpException", "", "")
}

func (fake *fakePanel) application(writer http.ResponseWriter, request *http.Request, parts []string, body map[string]any) {
	reply := func(value any) { _ = json.NewEncoder(writer).Encode(value) }
	if len(parts) == 1 && request.Method == http.MethodGet {
		items := []any{}
		for _, id := range slices.Sorted(maps.Keys(fake.servers)) {
			if strings.Contains(fake.servers[id].mark, request.URL.Query().Get("filter[external_id]")) {
				items = append(items, fake.describe(fake.servers[id]))
			}
		}
		reply(pageOf(items))

		return
	}
	if len(parts) == 1 {
		fake.create(writer, body)

		return
	}
	var server *fakeServer
	for _, candidate := range fake.servers {
		if parts[1] == strconv.Itoa(candidate.id) || (parts[1] == "external" && candidate.mark == parts[2]) {
			server = candidate
		}
	}
	if server == nil {
		fake.deny(writer, http.StatusNotFound, "NotFoundHttpException", "", "")

		return
	}
	switch request.Method + " " + parts[len(parts)-1] {
	case "POST suspend":
		server.status = "suspended"
		fake.halt(server)
		writer.WriteHeader(http.StatusNoContent)
	case "POST unsuspend":
		server.status = ""
		writer.WriteHeader(http.StatusNoContent)
	case "PATCH startup":
		server.startup = body["startup"].(string)
		server.image = body["image"].(string)
		server.environment = fake.environment(body)
		reply(fake.describe(server))
	case "PATCH build":
		server.allocation = int(body["allocation"].(float64))
		server.limits = body["limits"].(map[string]any)
		server.killer = fake.killer(body)
		added, valid := body["add_allocations"].([]any)
		if !valid {
			fake.deny(writer, http.StatusUnprocessableEntity, "ValidationException", "add_allocations", "array")

			return
		}
		for _, id := range added {
			server.allocations = append(server.allocations, int(id.(float64)))
		}
		reply(fake.describe(server))
	case "PATCH details":
		server.mark = body["external_id"].(string)
		reply(fake.describe(server))
	default:
		if request.Method == http.MethodDelete {
			fake.halt(server)
			_ = os.RemoveAll(filepath.Join(fake.volumes, server.uuid))
			delete(fake.servers, server.id)
			writer.WriteHeader(http.StatusNoContent)

			return
		}
		reply(fake.describe(server))
	}
}

func (fake *fakePanel) killer(body map[string]any) any {
	if fake.product == "pelican" {
		return body["oom_killer"]
	}

	return body["oom_disabled"]
}

func (fake *fakePanel) environment(body map[string]any) map[string]string {
	known := map[string]string{"GREETING": ""}
	if sent, ok := body["environment"].(map[string]any); ok && sent["GREETING"] != nil {
		known["GREETING"] = sent["GREETING"].(string)
	}

	return known
}

func (fake *fakePanel) create(writer http.ResponseWriter, body map[string]any) {
	mark := body["external_id"].(string)
	chosen := body["allocation"].(map[string]any)
	first := int(chosen["default"].(float64))
	allocations := []int{first}
	for _, id := range chosen["additional"].([]any) {
		allocations = append(allocations, int(id.(float64)))
	}
	for _, server := range fake.servers {
		if server.mark == mark {
			fake.deny(writer, http.StatusUnprocessableEntity, "ValidationException", "external_id", "unique")

			return
		}
	}
	if slices.ContainsFunc(allocations, fake.assigned) {
		fake.deny(writer, http.StatusUnprocessableEntity, "ValidationException", "allocation.default", "exists")

		return
	}
	if fake.refuse {
		fake.deny(writer, http.StatusInternalServerError, "DaemonConnectionException", "", "")

		return
	}
	fake.next++
	server := &fakeServer{
		id: fake.next, user: int(body["user"].(float64)), node: 1, egg: int(body["egg"].(float64)), allocation: first,
		mark: mark, uuid: fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", fake.next), name: body["name"].(string),
		image: body["docker_image"].(string), startup: body["startup"].(string), environment: fake.environment(body),
		limits: body["limits"].(map[string]any), killer: fake.killer(body), allocations: allocations, status: "installing",
	}
	fake.servers[server.id] = server
	if err := os.Mkdir(filepath.Join(fake.volumes, server.uuid), 0o700); err != nil {
		fake.t.Error(err)
	}
	if !fake.stuck {
		time.AfterFunc(10*time.Millisecond, func() {
			fake.with(func() {
				if server.status == "installing" {
					server.status = ""
				}
			})
		})
	}
	if fake.lose > 0 {
		fake.lose--
		writer.WriteHeader(http.StatusGatewayTimeout)

		return
	}
	writer.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(writer).Encode(fake.describe(server))
}
