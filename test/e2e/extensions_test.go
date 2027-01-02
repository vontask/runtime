//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/extension"
)

var (
	examplesOnce   sync.Once
	examplesOutput []byte
	examplesError  error
)

// buildExamples packs the real example packages with the repository script and returns their directory.
func buildExamples(t *testing.T, root string) string {
	t.Helper()

	examplesOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		command := exec.CommandContext(ctx, "node", filepath.Join("examples", "extensions", "scripts", "build.mjs"))
		command.Dir = root
		command.Env = clean()
		examplesOutput, examplesError = command.CombinedOutput()
	})

	if examplesError != nil {
		t.Fatalf("build examples: %v\n%s", examplesError, examplesOutput)
	}

	return filepath.Join(root, "examples", "extensions", "dist")
}

// extensionSession calls the API as the signed-in administrator stored by the command-line client.
type extensionSession struct {
	t     *testing.T
	stack *stack
	base  string
	token string
}

func (stack *stack) extensionSession() *extensionSession {
	stack.t.Helper()

	content, err := os.ReadFile(filepath.Join(stack.directory, stack.client))

	if err != nil {
		stack.t.Fatalf("read client configuration: %v", err)
	}

	var stored struct {
		Current  string `json:"current"`
		Contexts map[string]struct {
			Credential struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			} `json:"credential"`
		} `json:"contexts"`
	}

	if err := json.Unmarshal(content, &stored); err != nil {
		stack.t.Fatal(err)
	}

	token := stored.Contexts[stored.Current].Credential.Value

	if token == "" {
		stack.t.Fatal("the client has no session credential")
	}

	return &extensionSession{t: stack.t, stack: stack, base: stack.address, token: token}
}

func (session *extensionSession) at(base string) *extensionSession {
	copied := *session
	copied.base = base

	return &copied
}

func (session *extensionSession) do(method, path string, body any, contentType string, headers http.Header) (int, http.Header, []byte) {
	session.t.Helper()

	var reader io.Reader

	if content, ok := body.([]byte); ok {
		reader = bytes.NewReader(content)
	} else if body != nil {
		encoded, err := json.Marshal(body)

		if err != nil {
			session.t.Fatal(err)
		}

		reader = bytes.NewReader(encoded)

		if contentType == "" {
			contentType = "application/json"
		}
	}

	request, err := http.NewRequestWithContext(session.stack.ctx, method, session.base+path, reader)

	if err != nil {
		session.t.Fatal(err)
	}

	request.AddCookie(&http.Cookie{Name: "runtime_session", Value: session.token})
	request.Header.Set("Origin", session.base)

	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}

	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}

	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)

	if err != nil {
		session.t.Fatalf("%s %s: %v", method, path, err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		session.t.Fatal(err)
	}

	return response.StatusCode, response.Header, content
}

func (session *extensionSession) api(method, path string, body any) (int, document, []byte) {
	session.t.Helper()

	status, _, content := session.do(method, "/api/v1"+path, body, "", nil)
	decoded := document{}

	if len(content) > 0 && json.Unmarshal(content, &decoded) != nil {
		decoded = document{}
	}

	return status, decoded, content
}

func (session *extensionSession) must(method, path string, body any, status int) document {
	session.t.Helper()

	got, result, content := session.api(method, path, body)

	if got != status {
		session.t.Fatalf("%s %s: status %d, want %d: %s", method, path, got, status, content)
	}

	return result
}

func (session *extensionSession) upload(path string, content []byte) (int, document, []byte) {
	session.t.Helper()

	status, _, body := session.do(http.MethodPost, "/api/v1"+path, content, "application/octet-stream", nil)
	decoded := document{}

	if len(body) > 0 && json.Unmarshal(body, &decoded) != nil {
		decoded = document{}
	}

	return status, decoded, body
}

func (session *extensionSession) install(t *testing.T, content []byte) document {
	t.Helper()

	status, inspection, body := session.upload("/extensions/packages/inspect?confirmUnsigned=true", content)

	if status != http.StatusOK {
		t.Fatalf("inspect package: %d %s", status, body)
	}

	digest := inspection.text("digest")
	status, version, body := session.upload(
		"/extensions/packages?digest="+digest+"&confirmUnsigned=true", content,
	)

	if status != http.StatusCreated {
		t.Fatalf("install package: %d %s", status, body)
	}

	return version
}

func (session *extensionSession) installFile(t *testing.T, path string) document {
	t.Helper()

	content, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	return session.install(t, content)
}

func (session *extensionSession) approvePending(t *testing.T, workspace, activation string) document {
	t.Helper()

	stack := session.stack

	stack.wait("the activation to become active", func() (bool, error) {
		status, current, _ := session.api(http.MethodGet, "/workspaces/"+workspace+"/extensions/activations/"+activation, nil)

		if status != http.StatusOK {
			return false, nil
		}

		if current.text("state") == "active" && current.number("pendingApprovals") == 0 {
			return true, nil
		}

		approvals := session.must(http.MethodGet,
			"/workspaces/"+workspace+"/extensions/activations/"+activation+"/approvals", nil, http.StatusOK)

		for _, approval := range approvals.list("items") {
			if approval.text("state") != "pending" {
				continue
			}

			status, current, _ = session.api(http.MethodGet,
				"/workspaces/"+workspace+"/extensions/activations/"+activation, nil)

			if status != http.StatusOK {
				return false, nil
			}

			decided, _, content := session.api(http.MethodPost,
				"/workspaces/"+workspace+"/extensions/activations/"+activation+"/approvals/"+approval.text("id"),
				map[string]any{"revision": current.number("revision"), "decision": "approve"})

			if decided != http.StatusNoContent {
				t.Fatalf("approve %s: %d %s", approval.text("value"), decided, content)
			}
		}

		return false, nil
	})

	return session.must(http.MethodGet, "/workspaces/"+workspace+"/extensions/activations/"+activation, nil, http.StatusOK)
}

func (session *extensionSession) activate(t *testing.T, workspace, packageID string) (string, document) {
	t.Helper()

	activation := session.must(http.MethodPost, "/workspaces/"+workspace+"/extensions/activations",
		map[string]any{"packageId": packageID}, http.StatusCreated)

	if activation.text("state") != "pending_approval" {
		return activation.text("id"), activation
	}

	return activation.text("id"), session.approvePending(t, workspace, activation.text("id"))
}

func (session *extensionSession) callBackend(
	t *testing.T,
	workspace, activation, method string,
	params any,
) (int, document, []byte) {
	t.Helper()

	body := map[string]any{"method": method}

	if params != nil {
		body["params"] = params
	}

	return session.api(http.MethodPost,
		"/workspaces/"+workspace+"/extensions/activations/"+activation+"/requests", body)
}

// backendBody decodes the HTTP response that a plugin backend returned inside the request reply.
func backendBody(t *testing.T, reply document) (int, document) {
	t.Helper()

	result := reply.object("result")
	status := result.number("status")
	encoded := result.text("body")

	if encoded == "" {
		return status, document{}
	}

	raw, err := base64.StdEncoding.DecodeString(encoded)

	if err != nil {
		t.Fatalf("decode backend body %q: %v", encoded, err)
	}

	var decoded document

	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode backend JSON %q: %v", raw, err)
	}

	return status, decoded
}

func (stack *stack) psql(statement string) string {
	stack.t.Helper()

	ctx, cancel := context.WithTimeout(stack.ctx, 30*time.Second)
	defer cancel()

	code, output, err := stack.database.Exec(
		ctx, []string{"psql", "--username", "runtime", "--dbname", stack.databaseName, "--tuples-only", "--no-align", "-c", statement},
	)

	var content []byte

	if output != nil {
		content, _ = io.ReadAll(output)
	}

	if err != nil {
		stack.t.Fatalf("psql: %v (exit %d)\n%s", err, code, content)
	}

	return strings.TrimSpace(decodeDockerOutput(content))
}

// decodeDockerOutput removes the stream frame headers that the Docker API places around container output.
func decodeDockerOutput(raw []byte) string {
	var decoded strings.Builder

	for len(raw) >= 8 {
		if (raw[0] != 1 && raw[0] != 2) || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 {
			return string(raw)
		}

		size := int(binary.BigEndian.Uint32(raw[4:8]))

		if 8+size > len(raw) {
			return string(raw)
		}

		decoded.Write(raw[8 : 8+size])
		raw = raw[8+size:]
	}

	decoded.Write(raw)

	return decoded.String()
}

func (session *extensionSession) public(path string, headers http.Header) (int, http.Header, []byte) {
	session.t.Helper()

	request, err := http.NewRequestWithContext(session.stack.ctx, http.MethodGet, session.base+path, nil)

	if err != nil {
		session.t.Fatal(err)
	}

	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}

	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)

	if err != nil {
		session.t.Fatalf("GET %s: %v", path, err)
	}

	defer response.Body.Close()

	content, err := io.ReadAll(response.Body)

	if err != nil {
		session.t.Fatal(err)
	}

	return response.StatusCode, response.Header, content
}

func bumpedArchive(t *testing.T, path, version string) []byte {
	t.Helper()

	content, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	archive, err := extension.OpenArchive(content)

	if err != nil {
		t.Fatal(err)
	}

	files := make([]extension.File, 0, len(archive.Files))

	for _, file := range archive.Files {
		data := file.Data

		if file.Path == extension.ManifestPath {
			var manifest map[string]any

			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}

			manifest["version"] = version
			data, err = json.Marshal(manifest)

			if err != nil {
				t.Fatal(err)
			}
		}

		files = append(files, extension.File{Path: file.Path, Data: data})
	}

	built, err := extension.BuildArchive(files)

	if err != nil {
		t.Fatal(err)
	}

	return built
}

// TestExtensions exercises branding-independent extension recovery, real example packages on the wazero host,
// events and schedules across two servers, lifecycle updates and theme files.
func TestExtensions(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)

	// With nothing installed the server behaves as before.
	if status, _, _ := (&extensionSession{t: t, stack: stack, base: stack.address}).public("/extensions/"+strings.Repeat("a", 64)+"/index.html", nil); status != http.StatusNotFound {
		t.Fatalf("package file with nothing installed: %d", status)
	}

	stack.administer()

	workspace := stack.must("", "workspace", "get").text("id")
	session := stack.extensionSession()

	// With nothing installed there is no active theme and extensions are enabled.
	if status, _, body := session.public("/api/v1/extensions/theme/active", nil); status != http.StatusNoContent || len(body) != 0 {
		t.Fatalf("active theme with nothing installed: %d %s", status, body)
	}

	dist := buildExamples(t, stack.root)
	aurora := session.installFile(t, filepath.Join(dist, "aurora.vrpkg"))
	notes := session.installFile(t, filepath.Join(dist, "maintenance-notes.vrpkg"))
	operations := session.installFile(t, filepath.Join(dist, "operations.vrpkg"))

	if operations.text("packageId") != "examples/operations" {
		t.Fatalf("installed operations package: %v", operations)
	}

	// Activate the example theme and serve its files with the strict policy.
	state := session.must(http.MethodGet, "/extensions/state", nil, http.StatusOK)
	session.must(http.MethodPost, "/extensions/themes/"+aurora.text("versionId")+"/activate",
		map[string]any{"revision": state.number("revision")}, http.StatusOK)

	activeStatus, _, activeBody := session.public("/api/v1/extensions/theme/active", nil)

	if activeStatus != http.StatusOK {
		t.Fatalf("active theme: %d %s", activeStatus, activeBody)
	}

	var active struct {
		PackageID string `json:"packageId"`
		Digest    string `json:"digest"`
		CSS       string `json:"css"`
	}

	if err := json.Unmarshal(activeBody, &active); err != nil {
		t.Fatal(err)
	}

	if active.PackageID != "examples/aurora" || active.Digest != aurora.text("digest") || !strings.Contains(active.CSS, "var(") {
		t.Fatalf("active theme body: %+v", active)
	}

	themePath := "/extensions/" + aurora.text("digest") + "/theme.css"
	themeStatus, themeHeader, themeBody := session.public(themePath, nil)

	if themeStatus != http.StatusOK || !bytes.Contains(themeBody, []byte("--")) {
		t.Fatalf("theme css: %d %q", themeStatus, themeBody)
	}

	policy := themeHeader.Get("Content-Security-Policy")
	for _, fragment := range []string{
		"default-src 'none'", "script-src " + stack.address + "/extensions/" + aurora.text("digest") + "/",
		"style-src " + stack.address + "/extensions/" + aurora.text("digest") + "/ 'unsafe-inline'",
		"connect-src 'none'", "form-action 'none'", "base-uri 'none'", "frame-ancestors " + stack.address,
		"sandbox allow-scripts",
	} {
		if !strings.Contains(policy, fragment) {
			t.Errorf("theme content security policy lacks %q: %s", fragment, policy)
		}
	}

	for name, wanted := range map[string]string{
		"Access-Control-Allow-Origin": "*",
		"X-Content-Type-Options":      "nosniff",
	} {
		if got := themeHeader.Get(name); got != wanted {
			t.Errorf("%s = %q, want %q", name, got, wanted)
		}
	}

	if themeHeader.Get("X-Frame-Options") != "" || !strings.Contains(themeHeader.Get("Cache-Control"), "immutable") {
		t.Errorf("theme headers: %v", themeHeader)
	}

	etag := themeHeader.Get("ETag")

	if notModified, _, empty := session.public(themePath, http.Header{"If-None-Match": {etag}}); notModified != http.StatusNotModified || len(empty) != 0 {
		t.Fatalf("theme revalidation: %d %q", notModified, empty)
	}

	// Activate the example plugins and approve their requests.
	notesID, notesActivation := session.activate(t, workspace, "examples/maintenance-notes")
	operationsID, operationsActivation := session.activate(t, workspace, "examples/operations")
	_ = notesActivation
	_ = operationsActivation

	// Real WebAssembly backend on wazero: storage and a permitted API request.
	status, reply, body := session.callBackend(t, workspace, notesID, "GET /health", nil)

	if status != http.StatusOK {
		t.Fatalf("health: %d %s", status, body)
	}

	healthStatus, health := backendBody(t, reply)

	if healthStatus != http.StatusOK || health.text("status") != "ok" {
		t.Fatalf("health result: %d %v", healthStatus, health)
	}

	status, reply, body = session.callBackend(t, workspace, notesID, "POST /notes", map[string]any{
		"scopeKind": "workspace", "scopeId": workspace, "title": "First note", "body": "Kept across updates",
	})

	if status != http.StatusOK {
		t.Fatalf("create note: %d %s", status, body)
	}

	if noteStatus, note := backendBody(t, reply); noteStatus != http.StatusCreated || note.text("id") == "" {
		t.Fatalf("create note result: %d %v", noteStatus, note)
	}

	status, reply, body = session.callBackend(t, workspace, notesID, "GET /notes", nil)

	if status != http.StatusOK {
		t.Fatalf("list notes: %d %s", status, body)
	}

	if listStatus, listed := backendBody(t, reply); listStatus != http.StatusOK || listed.number("count") != 1 {
		t.Fatalf("list notes result: %d %v", listStatus, listed)
	}

	status, reply, body = session.callBackend(t, workspace, notesID, "GET /instances", nil)

	if status != http.StatusOK {
		t.Fatalf("instances: %d %s", status, body)
	}

	if instanceStatus, instances := backendBody(t, reply); instanceStatus != http.StatusOK || instances.number("count") != 0 {
		t.Fatalf("instances result: %d %v", instanceStatus, instances)
	}

	// A request that exceeds the approval is refused, both inside the backend and on the dispatch path.
	status, _, body = session.api(http.MethodPost,
		"/workspaces/"+workspace+"/extensions/activations/"+notesID+"/requests",
		map[string]any{
			"operationId": "createEnvironment",
			"parameters":  map[string]any{"workspaceId": workspace},
			"body":        map[string]any{"slug": "refused", "name": "Refused"},
		})

	if status != http.StatusForbidden {
		t.Fatalf("dispatch exceeding the approval: %d %s", status, body)
	}

	// Recovery: the server command disables extensions without a running server, then enables them again.
	databaseURL := ""

	for _, variable := range stack.serving {
		if strings.HasPrefix(variable, "RUNTIME_DATABASE_URL=") {
			databaseURL = strings.TrimPrefix(variable, "RUNTIME_DATABASE_URL=")
		}
	}

	serverCommand := func(arguments ...string) string {
		command := exec.CommandContext(stack.ctx, stack.program("runtime-server"), arguments...)
		command.Env = append(clean(), "RUNTIME_DATABASE_URL="+databaseURL)
		output, err := command.CombinedOutput()

		if err != nil {
			t.Fatalf("runtime-server %v: %v\n%s", arguments, err, output)
		}

		return string(output)
	}

	if output := serverCommand("extensions", "disable"); !strings.Contains(output, "enabled: false") {
		t.Fatalf("disable output: %s", output)
	}

	checkRecovery := func(wantEnabled bool) {
		t.Helper()

		themeStatus, _, _ := session.public("/api/v1/extensions/theme/active", nil)
		fileStatus, _, _ := session.public("/extensions/"+aurora.text("digest")+"/theme.css", nil)
		pluginStatus, _, pluginBody := session.callBackend(t, workspace, notesID, "GET /health", nil)

		if wantEnabled {
			if themeStatus != http.StatusOK || fileStatus != http.StatusOK || pluginStatus != http.StatusOK {
				t.Fatalf("restored theme=%d file=%d plugin=%d %s", themeStatus, fileStatus, pluginStatus, pluginBody)
			}

			return
		}

		if themeStatus != http.StatusNoContent || fileStatus != http.StatusNotFound ||
			pluginStatus != http.StatusServiceUnavailable || !strings.Contains(string(pluginBody), "extension_disabled") {
			t.Fatalf("disabled theme=%d file=%d plugin=%d %s", themeStatus, fileStatus, pluginStatus, pluginBody)
		}

		// The server itself remains usable.
		if ready, _, _ := session.public("/readyz", nil); ready != http.StatusNoContent {
			t.Fatalf("readyz while disabled: %d", ready)
		}

		if list := stack.get("/workspaces"); len(list.list("items")) != 1 {
			t.Fatalf("workspaces while disabled: %v", list)
		}
	}

	stack.wait("the server to observe the command", func() (bool, error) {
		current := session.must(http.MethodGet, "/extensions/state", nil, http.StatusOK)

		return !current["effectiveEnabled"].(bool), nil
	})
	checkRecovery(false)

	if output := serverCommand("extensions", "enable"); !strings.Contains(output, "enabled: true") {
		t.Fatalf("enable output: %s", output)
	}

	stack.wait("the command to restore extensions", func() (bool, error) {
		current := session.must(http.MethodGet, "/extensions/state", nil, http.StatusOK)

		return current["effectiveEnabled"].(bool), nil
	})
	checkRecovery(true)

	// Recovery: RUNTIME_EXTENSIONS=off makes this process behave as disabled without changing the database.
	kill(stack.server)
	stack.serving = append(stack.serving, "RUNTIME_EXTENSIONS=off")
	stack.serve()

	stack.wait("the environment-disabled server", func() (bool, error) {
		current := session.must(http.MethodGet, "/extensions/state", nil, http.StatusOK)

		return current["effectiveEnabled"] == false && current["environmentDisabled"] == true, nil
	})
	checkRecovery(false)

	kill(stack.server)
	stack.serving = stack.serving[:len(stack.serving)-1]
	stack.serve()

	stack.wait("the restored server", func() (bool, error) {
		current := session.must(http.MethodGet, "/extensions/state", nil, http.StatusOK)

		return current["effectiveEnabled"] == true, nil
	})
	checkRecovery(true)

	// A second server on the same database serves the installed package and runs its backend.
	secondAddress := "http://" + vacant(t)
	secondEnv := make([]string, 0, len(stack.serving))

	for _, variable := range stack.serving {
		switch {
		case strings.HasPrefix(variable, "RUNTIME_LISTEN="):
			secondEnv = append(secondEnv, "RUNTIME_LISTEN="+strings.TrimPrefix(secondAddress, "http://"))
		case strings.HasPrefix(variable, "RUNTIME_PUBLIC_URL="):
			secondEnv = append(secondEnv, "RUNTIME_PUBLIC_URL="+secondAddress)
		default:
			secondEnv = append(secondEnv, variable)
		}
	}

	stack.journals["server2"] = &journal{}
	second := stack.spawn("server2", "runtime-server", nil, secondEnv)

	stack.wait("the second server", func() (bool, error) {
		response, err := http.Get(secondAddress + "/readyz")

		if err != nil {
			return false, stack.ctx.Err()
		}

		return response.StatusCode == http.StatusNoContent && response.Body.Close() == nil, nil
	})

	secondSession := session.at(secondAddress)

	if status, _, _ := secondSession.public("/extensions/"+aurora.text("digest")+"/theme.css", nil); status != http.StatusOK {
		t.Fatalf("second server theme file: %d", status)
	}

	status, _, body = secondSession.callBackend(t, workspace, operationsID, "GET /status", nil)

	if status != http.StatusOK {
		t.Fatalf("second server backend: %d %s", status, body)
	}

	// An event reaches the plugin through the database courier.
	stack.psql("INSERT INTO events (workspace_id, type, resource_id, scope_id, at) VALUES ('" + workspace +
		"', 'operation.updated', NULL, (SELECT root_scope_id FROM workspaces WHERE id = '" + workspace + "'), now())")

	stack.wait("the event to reach the plugin", func() (bool, error) {
		status, reply, _ := session.callBackend(t, workspace, operationsID, "GET /status", nil)

		if status != http.StatusOK {
			return false, nil
		}

		gotStatus, view := backendBody(t, reply)

		if gotStatus != http.StatusOK {
			return false, nil
		}

		for _, event := range view.list("events") {
			if event.text("type") == "operation.updated" {
				return true, nil
			}
		}

		return false, nil
	})

	// A schedule fires once across two servers.
	stack.wait("the approved schedule", func() (bool, error) {
		return stack.psql("SELECT count(*) FROM extension_schedules WHERE activation_id = '"+operationsID+"'") == "1", nil
	})

	// An occurrence more than a minute late is skipped, so the due time must not depend on the clock's second.
	stack.psql("UPDATE extension_schedules SET cron = '0 0 1 1 *', next_run_at = now() - interval '5 seconds', enabled = true WHERE activation_id = '" + operationsID + "'")

	stack.wait("the schedule to run the backend", func() (bool, error) {
		raw := stack.psql("SELECT convert_from(value, 'UTF8') FROM extension_storage WHERE package_id = 'examples/operations' AND key = 'ops/counters'")

		if raw == "" {
			return false, nil
		}

		var counters document

		if json.Unmarshal([]byte(raw), &counters) != nil {
			return false, stack.ctx.Err()
		}

		return counters.number("checks") >= 1, nil
	})

	// Stop further retries before checking that the due occurrence ran once.
	stack.psql("UPDATE extension_schedules SET enabled = false WHERE activation_id = '" + operationsID + "'")

	if occurrences := stack.psql("SELECT count(*) FROM extension_schedule_occurrences o JOIN extension_schedules s ON s.id = o.schedule_id WHERE s.activation_id = '" + operationsID + "'"); occurrences != "1" {
		t.Fatalf("schedule occurrences = %s, want 1", occurrences)
	}

	raw := stack.psql("SELECT convert_from(value, 'UTF8') FROM extension_storage WHERE package_id = 'examples/operations' AND key = 'ops/counters'")

	var counters document
	if err := json.Unmarshal([]byte(raw), &counters); err != nil {
		t.Fatal(err)
	}

	if counters.number("checks") != 1 {
		t.Fatalf("schedule ran %d times, want 1", counters.number("checks"))
	}

	kill(second)
	stack.psql("UPDATE extension_schedules SET enabled = true WHERE activation_id = '" + operationsID + "'")

	// Update, rollback, deactivate and remove keep or delete plugin storage as documented.
	upgraded := session.install(t, bumpedArchive(t, filepath.Join(dist, "maintenance-notes.vrpkg"), "1.1.0"))

	current := session.must(http.MethodGet, "/workspaces/"+workspace+"/extensions/activations/"+notesID, nil, http.StatusOK)
	updated := session.must(http.MethodPost, "/workspaces/"+workspace+"/extensions/activations/"+notesID+"/update",
		map[string]any{"revision": current.number("revision"), "version": "1.1.0"}, http.StatusOK)

	if updated.text("version") != "1.1.0" || updated.text("state") != "active" || updated.text("previousVersion") != "1.0.0" {
		t.Fatalf("updated activation: %v", updated)
	}

	status, reply, body = session.callBackend(t, workspace, notesID, "GET /notes", nil)

	if status != http.StatusOK {
		t.Fatalf("notes after update: %d %s", status, body)
	}

	if listStatus, listed := backendBody(t, reply); listStatus != http.StatusOK || listed.number("count") != 1 {
		t.Fatalf("storage did not survive update: %d %v", listStatus, listed)
	}

	rolled := session.must(http.MethodPost, "/workspaces/"+workspace+"/extensions/activations/"+notesID+"/rollback",
		map[string]any{"revision": updated.number("revision")}, http.StatusOK)

	if rolled.text("version") != "1.0.0" || rolled.text("state") != "active" {
		t.Fatalf("rolled activation: %v", rolled)
	}

	status, reply, body = session.callBackend(t, workspace, notesID, "GET /notes", nil)

	if status != http.StatusOK {
		t.Fatalf("notes after rollback: %d %s", status, body)
	}

	if listStatus, listed := backendBody(t, reply); listStatus != http.StatusOK || listed.number("count") != 1 {
		t.Fatalf("storage did not survive rollback: %d %v", listStatus, listed)
	}

	// A restored database brings back packages, activations and plugin storage changed after the copy.
	const copyName = "update_20270102000000"

	kill(stack.server)

	recovery, err := database.NewRecovery(databaseURL)

	if err != nil {
		t.Fatal(err)
	}

	if err := recovery.Copy(stack.ctx, copyName); err != nil {
		t.Fatalf("copy database: %v", err)
	}

	stack.serve()
	session.must(http.MethodDelete,
		"/workspaces/"+workspace+"/extensions/activations/"+notesID+"?revision="+numberText(rolled.number("revision"))+"&deleteStorage=true",
		nil, http.StatusNoContent)
	session.must(http.MethodDelete, "/extensions/packages/examples%2Fmaintenance-notes/versions/"+upgraded.text("version")+"?deleteStorage=true", nil, http.StatusNoContent)
	session.must(http.MethodDelete, "/extensions/packages/examples%2Fmaintenance-notes/versions/"+notes.text("version")+"?deleteStorage=true", nil, http.StatusNoContent)

	if stored := stack.psql("SELECT count(*) FROM extension_storage WHERE package_id = 'examples/maintenance-notes'"); stored != "0" {
		t.Fatalf("storage before restore = %s, want 0", stored)
	}

	kill(stack.server)

	if err := recovery.Restore(stack.ctx, copyName); err != nil {
		t.Fatalf("restore database: %v", err)
	}

	stack.serve()

	if status, _, _ := session.public("/extensions/"+notes.text("digest")+"/dashboard/panel.html", nil); status != http.StatusOK {
		t.Fatalf("package file after restore: %d", status)
	}

	status, reply, body = session.callBackend(t, workspace, notesID, "GET /notes", nil)

	if status != http.StatusOK {
		t.Fatalf("notes after restore: %d %s", status, body)
	}

	if listStatus, listed := backendBody(t, reply); listStatus != http.StatusOK || listed.number("count") != 1 {
		t.Fatalf("storage did not survive restore: %d %v", listStatus, listed)
	}

	restored := session.must(http.MethodGet, "/workspaces/"+workspace+"/extensions/activations/"+notesID, nil, http.StatusOK)

	if restored.text("state") != "active" || restored.text("version") != "1.0.0" {
		t.Fatalf("activation after restore: %v", restored)
	}

	disabled := session.must(http.MethodPatch, "/workspaces/"+workspace+"/extensions/activations/"+notesID,
		map[string]any{"revision": restored.number("revision"), "state": "disabled"}, http.StatusOK)

	if disabled.text("state") != "disabled" {
		t.Fatalf("deactivated activation: %v", disabled)
	}

	if status, _, body := session.callBackend(t, workspace, notesID, "GET /health", nil); status == http.StatusOK {
		t.Fatalf("deactivated backend still answered: %s", body)
	}

	if stored := stack.psql("SELECT count(*) FROM extension_storage WHERE package_id = 'examples/maintenance-notes'"); stored == "0" {
		t.Fatal("storage was deleted on deactivation")
	}

	reactivated := session.must(http.MethodPatch, "/workspaces/"+workspace+"/extensions/activations/"+notesID,
		map[string]any{"revision": disabled.number("revision"), "state": "active"}, http.StatusOK)

	if reactivated.text("state") != "active" {
		t.Fatalf("reactivated activation: %v", reactivated)
	}

	status, _, body = session.callBackend(t, workspace, notesID, "GET /notes", nil)

	if status != http.StatusOK {
		t.Fatalf("notes after reactivation: %d %s", status, body)
	}

	session.must(http.MethodDelete,
		"/workspaces/"+workspace+"/extensions/activations/"+notesID+"?revision="+numberText(reactivated.number("revision"))+"&deleteStorage=true",
		nil, http.StatusNoContent)

	if stored := stack.psql("SELECT count(*) FROM extension_storage WHERE package_id = 'examples/maintenance-notes'"); stored != "0" {
		t.Fatalf("storage after removal = %s, want 0", stored)
	}

	if status, _, _ := session.api(http.MethodGet, "/workspaces/"+workspace+"/extensions/activations/"+notesID, nil); status != http.StatusNotFound {
		t.Fatalf("removed activation still answers: %d", status)
	}

	session.must(http.MethodDelete, "/extensions/packages/examples%2Fmaintenance-notes/versions/"+upgraded.text("version")+"?deleteStorage=true", nil, http.StatusNoContent)
	session.must(http.MethodDelete, "/extensions/packages/examples%2Fmaintenance-notes/versions/"+notes.text("version")+"?deleteStorage=true", nil, http.StatusNoContent)

	if status, _, _ := session.public("/extensions/"+notes.text("digest")+"/dashboard/panel.html", nil); status != http.StatusNotFound {
		t.Fatalf("removed package file: %d", status)
	}
}

func numberText(value int) string {
	return strconv.Itoa(value)
}
