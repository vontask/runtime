package updater_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/extension"
)

const (
	updateSetupToken   = "setup-token-for-tests"
	updateSetupEmail   = "root@example.com"
	updateSetupName    = "Root"
	updateSetupPass    = "correct horse battery"
	updateThemeID      = "test/update-theme"
	updatePluginID     = "test/update-plugin"
	updateThemeMarker  = "--update-theme-accent"
	updateSecretToken  = "update-test-secret-token"
	updateStorageKey   = "updates/kept"
	updateStorageValue = "kept-across-updates"
	updateSettingValue = "mel"
)

type extensionUpdateClient struct {
	t      *testing.T
	base   string
	http   *http.Client
	cookie *http.Cookie
}

type extensionUpdateFixture struct {
	workspace       string
	activation      string
	themeDigest     string
	pluginDigest    string
	themeVersionID  string
	pluginVersionID string
}

func newExtensionUpdateClient(t *testing.T, base string) *extensionUpdateClient {
	t.Helper()

	return &extensionUpdateClient{t: t, base: base, http: &http.Client{Timeout: 30 * time.Second}}
}

func (client *extensionUpdateClient) send(
	method, path string, body any, contentType string,
) (int, []byte, http.Header) {
	client.t.Helper()

	var reader io.Reader

	if body != nil {
		switch typed := body.(type) {
		case []byte:
			reader = bytes.NewReader(typed)
		default:
			encoded, err := json.Marshal(body)

			if err != nil {
				client.t.Fatal(err)
			}

			reader = bytes.NewReader(encoded)

			if contentType == "" {
				contentType = "application/json"
			}
		}
	}

	request, err := http.NewRequestWithContext(client.t.Context(), method, client.base+path, reader)

	if err != nil {
		client.t.Fatal(err)
	}

	request.Header.Set("Origin", client.base)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}

	if client.cookie != nil {
		request.AddCookie(client.cookie)
	}

	response, err := client.http.Do(request)

	if err != nil {
		client.t.Fatalf("%s %s: %v", method, path, err)
	}

	defer response.Body.Close()

	if cookies := response.Cookies(); len(cookies) > 0 {
		for _, cookie := range cookies {
			if cookie.Name == "runtime_session" {
				client.cookie = cookie
			}
		}
	}

	content, err := io.ReadAll(response.Body)

	if err != nil {
		client.t.Fatalf("%s %s: %v", method, path, err)
	}

	return response.StatusCode, content, response.Header
}

func (client *extensionUpdateClient) expect(
	method, path string, body any, status int,
) []byte {
	client.t.Helper()

	got, content, _ := client.send(method, path, body, "")

	if got != status {
		client.t.Fatalf("%s %s: status %d, want %d: %s", method, path, got, status, content)
	}

	return content
}

func (client *extensionUpdateClient) object(method, path string, body any, status int) map[string]any {
	client.t.Helper()

	content := client.expect(method, path, body, status)

	result := map[string]any{}

	if err := json.Unmarshal(content, &result); err != nil {
		client.t.Fatalf("%s %s: decode response: %v: %s", method, path, err, content)
	}

	return result
}

func (client *extensionUpdateClient) upload(path string, content []byte) map[string]any {
	client.t.Helper()

	status, body, _ := client.send(http.MethodPost, path, content, "application/octet-stream")

	if status != http.StatusOK && status != http.StatusCreated {
		client.t.Fatalf("POST %s: status %d: %s", path, status, body)
	}

	result := map[string]any{}

	if err := json.Unmarshal(body, &result); err != nil {
		client.t.Fatalf("POST %s: decode response: %v: %s", path, err, body)
	}

	return result
}

func extensionUpdateText(t *testing.T, document map[string]any, key string) string {
	t.Helper()

	value, ok := document[key].(string)

	if !ok {
		t.Fatalf("field %q is %T, want string: %v", key, document[key], document)
	}

	return value
}

func extensionUpdateNumber(t *testing.T, document map[string]any, key string) int64 {
	t.Helper()

	value, ok := document[key].(float64)

	if !ok {
		t.Fatalf("field %q is %T, want number: %v", key, document[key], document)
	}

	return int64(value)
}

func buildExtensionUpdateGuest(t *testing.T) []byte {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", ".."))

	if err != nil {
		t.Fatal(err)
	}

	module := t.TempDir()
	goMod := fmt.Sprintf(
		"module guest\n\ngo 1.27.3\n\nrequire github.com/vontask/runtime v0.0.0\n\n"+
			"replace github.com/vontask/runtime => %q\n",
		filepath.ToSlash(root),
	)

	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}

	source, err := os.ReadFile(filepath.Join(
		root, "internal", "control", "extensions", "dispatch", "testdata", "guest", "main.go",
	))

	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(module, "main.go"), source, 0o600); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(module, "backend.wasm")
	limited, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	command := exec.CommandContext(limited, "go", "build", "-buildmode=c-shared", "-o", output, ".")
	command.Dir = module
	command.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")

	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build update guest: %v\n%s", err, combined)
	}

	wasm, err := os.ReadFile(output)

	if err != nil {
		t.Fatal(err)
	}

	return wasm
}

func startUpdateCompanion(
	t *testing.T, binary string, environment []string,
) (string, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	address := listener.Addr().String()

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	entries := make([]string, 0, len(environment)+2)

	for _, entry := range environment {
		if strings.HasPrefix(entry, "RUNTIME_LISTEN=") || strings.HasPrefix(entry, "RUNTIME_PUBLIC_URL=") {
			continue
		}

		entries = append(entries, entry)
	}

	entries = append(entries, "RUNTIME_LISTEN="+address, "RUNTIME_PUBLIC_URL=http://"+address)

	limited, cancel := context.WithCancel(t.Context())
	command := exec.CommandContext(limited, binary)
	command.Env = entries
	output := &transcript{}
	command.Stdout = output
	command.Stderr = output

	if err := command.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}

	stopped := false
	stop := func() {
		if stopped {
			return
		}

		stopped = true
		cancel()

		done := make(chan struct{}, 1)

		go func() {
			_ = command.Wait()
			done <- struct{}{}
		}()

		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = command.Process.Kill()
			<-done
		}
	}

	t.Cleanup(func() {
		stop()

		if t.Failed() {
			t.Log(output.String())
		}
	})

	base := "http://" + address

	until(t, "the companion server to be ready", func() bool {
		response, err := http.Get(base + "/readyz")

		if err != nil {
			return false
		}

		_ = response.Body.Close()

		return response.StatusCode == http.StatusNoContent
	})

	return base, stop
}

func extensionUpdateArchive(
	t *testing.T, manifest *extension.Manifest, files map[string][]byte,
) []byte {
	t.Helper()

	encoded, err := json.Marshal(manifest)

	if err != nil {
		t.Fatal(err)
	}

	entries := []extension.File{{Path: extension.ManifestPath, Data: encoded}}

	for name, content := range files {
		entries = append(entries, extension.File{Path: name, Data: content})
	}

	archive, err := extension.BuildArchive(entries)

	if err != nil {
		t.Fatalf("build package: %v", err)
	}

	return archive
}

func extensionUpdateExec(t *testing.T, location, query string, arguments ...any) {
	t.Helper()

	connection, err := pgx.Connect(t.Context(), location)

	if err != nil {
		t.Fatal(err)
	}

	defer connection.Close(context.Background())

	if _, err := connection.Exec(t.Context(), query, arguments...); err != nil {
		t.Fatalf("execute %q: %v", query, err)
	}
}

func extensionUpdateCount(t *testing.T, location, query string, arguments ...any) int {
	t.Helper()

	connection, err := pgx.Connect(t.Context(), location)

	if err != nil {
		t.Fatal(err)
	}

	defer connection.Close(context.Background())

	var count int

	if err := connection.QueryRow(t.Context(), query, arguments...).Scan(&count); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}

	return count
}

func extensionUpdateInstall(t *testing.T, client *extensionUpdateClient, content []byte) map[string]any {
	t.Helper()

	inspection := client.upload("/api/v1/extensions/packages/inspect?confirmUnsigned=true", content)
	digest := extensionUpdateText(t, inspection, "digest")

	return client.upload(
		"/api/v1/extensions/packages?digest="+digest+"&confirmUnsigned=true",
		content,
	)
}

func setupUpdateExtensions(
	t *testing.T, base, location string,
) (extensionUpdateFixture, *extensionUpdateClient) {
	t.Helper()

	client := newExtensionUpdateClient(t, base)
	client.expect(http.MethodPost, "/api/v1/setup", map[string]any{
		"token": updateSetupToken, "email": updateSetupEmail, "name": updateSetupName, "password": updateSetupPass,
	}, http.StatusCreated)
	workspace := client.object(http.MethodPost, "/api/v1/workspaces", map[string]any{
		"slug": "extensions", "name": "Extensions",
	}, http.StatusCreated)
	workspaceID := extensionUpdateText(t, workspace, "id")

	themeManifest := &extension.Manifest{
		API: extension.APIVersion, ID: updateThemeID, Name: "Update theme", Version: "1.0.0",
		Kind: extension.KindTheme, Runtime: ">=1.0.0 <2.0.0", Publisher: extension.Publisher{Name: "Test"},
		Description: "Theme for update tests.",
		Theme: &extension.Theme{
			Tokens: extension.ThemeTokens{
				Light: map[string]string{updateThemeMarker: "#123456"},
				Dark:  map[string]string{updateThemeMarker: "#abcdef"},
			},
			CSS: "theme.css",
		},
	}
	themeArchive := extensionUpdateArchive(t, themeManifest, map[string][]byte{
		"theme.css": []byte("body { color: var(" + updateThemeMarker + "); }\n"),
	})
	themeVersion := extensionUpdateInstall(t, client, themeArchive)

	pluginManifest := &extension.Manifest{
		API: extension.APIVersion, ID: updatePluginID, Name: "Update plugin", Version: "1.0.0",
		Kind: extension.KindPlugin, Runtime: ">=1.0.0 <2.0.0", Publisher: extension.Publisher{Name: "Test"},
		Description: "Plugin for update tests.",
		Backend:     "backend.wasm",
		Requests: &extension.Requests{
			Permissions: []string{"instance.read", "operation.read"},
			Events:      []string{"deployment.updated"},
			Schedules: []extension.Schedule{
				{Name: "refresh", Cron: "0 0 1 1 *", TimeZone: "UTC"},
			},
			Storage: &extension.StorageLimit{Bytes: 4096},
		},
		Settings: map[string]extension.Setting{
			"apiToken": {Type: extension.SettingString, Label: "API token", Secret: true, Required: true},
			"region":   {Type: extension.SettingString, Label: "Region", Default: "syd"},
		},
	}
	pluginArchive := extensionUpdateArchive(t, pluginManifest, map[string][]byte{
		"backend.wasm": buildExtensionUpdateGuest(t),
	})
	pluginVersion := extensionUpdateInstall(t, client, pluginArchive)

	fixture := extensionUpdateFixture{
		workspace:       workspaceID,
		themeDigest:     extensionUpdateText(t, themeVersion, "digest"),
		pluginDigest:    extensionUpdateText(t, pluginVersion, "digest"),
		themeVersionID:  extensionUpdateText(t, themeVersion, "versionId"),
		pluginVersionID: extensionUpdateText(t, pluginVersion, "versionId"),
	}

	state := client.object(http.MethodGet, "/api/v1/extensions/state", nil, http.StatusOK)
	client.expect(http.MethodPost, "/api/v1/extensions/themes/"+fixture.themeVersionID+"/activate", map[string]any{
		"revision": extensionUpdateNumber(t, state, "revision"),
	}, http.StatusOK)

	activation := client.object(
		http.MethodPost,
		"/api/v1/workspaces/"+workspaceID+"/extensions/activations",
		map[string]any{"packageId": updatePluginID},
		http.StatusCreated,
	)
	fixture.activation = extensionUpdateText(t, activation, "id")
	approveUpdateActivation(t, client, fixture)

	activation = client.object(http.MethodGet,
		"/api/v1/workspaces/"+workspaceID+"/extensions/activations/"+fixture.activation, nil, http.StatusOK)
	client.expect(http.MethodPut,
		"/api/v1/workspaces/"+workspaceID+"/extensions/activations/"+fixture.activation+"/settings",
		map[string]any{
			"revision": extensionUpdateNumber(t, activation, "revision"),
			"values": map[string]any{
				"apiToken": updateSecretToken,
				"region":   updateSettingValue,
			},
		}, http.StatusOK)

	status, reply := callUpdateBackend(t, client, fixture, "POST /storage", map[string]any{
		"op": "put", "key": updateStorageKey, "value": updateStorageValue,
	})

	if status != http.StatusOK || reply["stored"] != true {
		t.Fatalf("store plugin data: status %d, reply %v", status, reply)
	}

	until(t, "the approved schedule row", func() bool {
		return extensionUpdateCount(t, location,
			"SELECT count(*) FROM extension_schedules WHERE activation_id = $1", fixture.activation) == 1
	})

	triggerUpdateSchedule(t, location, fixture, 1)
	triggerUpdateEvent(t, location, fixture, 1)
	verifyUpdateExtensions(t, client, location, fixture, 1, 1)

	return fixture, client
}

func approveUpdateActivation(t *testing.T, client *extensionUpdateClient, fixture extensionUpdateFixture) {
	t.Helper()

	activationPath := "/api/v1/workspaces/" + fixture.workspace + "/extensions/activations/" + fixture.activation

	for range 64 {
		activation := client.object(http.MethodGet, activationPath, nil, http.StatusOK)

		if extensionUpdateText(t, activation, "state") == "active" &&
			extensionUpdateNumber(t, activation, "pendingApprovals") == 0 {
			return
		}

		approvals := client.object(http.MethodGet, activationPath+"/approvals", nil, http.StatusOK)
		items, _ := approvals["items"].([]any)
		approved := false

		for _, entry := range items {
			approval, _ := entry.(map[string]any)

			if extensionUpdateText(t, approval, "state") != "pending" {
				continue
			}

			client.expect(http.MethodPost,
				activationPath+"/approvals/"+extensionUpdateText(t, approval, "id"),
				map[string]any{
					"revision": extensionUpdateNumber(t, activation, "revision"),
					"decision": "approve",
				}, http.StatusNoContent)
			approved = true

			break
		}

		if !approved {
			t.Fatalf("activation is %v without pending approvals: %v", activation["state"], approvals)
		}
	}

	t.Fatal("activation did not finish approving")
}

func callUpdateBackend(
	t *testing.T,
	client *extensionUpdateClient,
	fixture extensionUpdateFixture,
	method string,
	params any,
) (int, map[string]any) {
	t.Helper()

	body := map[string]any{"method": method}
	if params != nil {
		body["params"] = params
	}

	status, content, _ := client.send(
		http.MethodPost,
		"/api/v1/workspaces/"+fixture.workspace+"/extensions/activations/"+fixture.activation+"/requests",
		body,
		"",
	)

	if status != http.StatusOK {
		t.Fatalf("backend %s: status %d: %s", method, status, content)
	}

	var reply struct {
		Result struct {
			Status int    `json:"status"`
			Body   string `json:"body"`
		} `json:"result"`
	}

	if err := json.Unmarshal(content, &reply); err != nil {
		t.Fatalf("backend %s: decode reply: %v: %s", method, err, content)
	}

	if reply.Result.Body == "" {
		return reply.Result.Status, map[string]any{}
	}

	raw, err := base64.StdEncoding.DecodeString(reply.Result.Body)

	if err != nil {
		t.Fatalf("backend %s: decode body: %v", method, err)
	}

	decoded := map[string]any{}

	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("backend %s: decode JSON: %v: %s", method, err, raw)
	}

	return reply.Result.Status, decoded
}

func triggerUpdateSchedule(
	t *testing.T, location string, fixture extensionUpdateFixture, expected int,
) {
	t.Helper()

	extensionUpdateExec(t, location, `
		UPDATE extension_schedules
		SET enabled = true, next_run_at = now() - make_interval(secs => $2)
		WHERE activation_id = $1`, fixture.activation, 5+expected)

	until(t, "the scheduled occurrence to finish", func() bool {
		return extensionUpdateCount(t, location, `
			SELECT count(*) FROM extension_schedule_occurrences o
			JOIN extension_schedules s ON s.id = o.schedule_id
			WHERE s.activation_id = $1 AND o.state = 'succeeded'`, fixture.activation) >= expected
	})
}

func triggerUpdateEvent(
	t *testing.T, location string, fixture extensionUpdateFixture, expected int,
) {
	t.Helper()

	extensionUpdateExec(t, location, `
		INSERT INTO events (workspace_id, type, resource_id, scope_id, at)
		VALUES ($1, 'deployment.updated', NULL,
			(SELECT root_scope_id FROM workspaces WHERE id = $1), now())`, fixture.workspace)

	until(t, "the event delivery to finish", func() bool {
		delivered := extensionUpdateCount(t, location, `
			SELECT count(*) FROM extension_event_deliveries
			WHERE activation_id = $1 AND state = 'delivered'`, fixture.activation)
		logged := extensionUpdateCount(t, location, `
			SELECT count(*) FROM extension_logs
			WHERE activation_id = $1 AND message LIKE 'event:deployment.updated:%'`, fixture.activation)

		return delivered >= expected && logged >= expected
	})
}

func verifyUpdateExtensions(
	t *testing.T,
	client *extensionUpdateClient,
	location string,
	fixture extensionUpdateFixture,
	expectedOccurrences int,
	expectedEvents int,
) {
	t.Helper()

	packages := string(client.expect(http.MethodGet, "/api/v1/extensions/packages", nil, http.StatusOK))

	for _, packageID := range []string{updateThemeID, updatePluginID} {
		if !strings.Contains(packages, `"`+packageID+`"`) {
			t.Fatalf("installed package %s is missing from %s", packageID, packages)
		}
	}

	theme := client.object(http.MethodGet, "/api/v1/extensions/theme/active", nil, http.StatusOK)

	if extensionUpdateText(t, theme, "packageId") != updateThemeID ||
		extensionUpdateText(t, theme, "digest") != fixture.themeDigest {
		t.Fatalf("active theme after update = %v", theme)
	}

	themeFile := string(client.expect(
		http.MethodGet, "/extensions/"+fixture.themeDigest+"/theme.css", nil, http.StatusOK,
	))

	if !strings.Contains(themeFile, updateThemeMarker) {
		t.Fatalf("theme stylesheet = %q", themeFile)
	}

	activationPath := "/api/v1/workspaces/" + fixture.workspace + "/extensions/activations/" + fixture.activation
	activation := client.object(http.MethodGet, activationPath, nil, http.StatusOK)

	if extensionUpdateText(t, activation, "state") != "active" ||
		extensionUpdateText(t, activation, "version") != "1.0.0" {
		t.Fatalf("activation after update = %v", activation)
	}

	settings, _ := activation["settings"].(map[string]any)

	if settings["region"] != updateSettingValue {
		t.Fatalf("activation settings after update = %v", settings)
	}

	approved, _ := activation["approvedPermissions"].([]any)
	foundPermission := false

	for _, value := range approved {
		if value == "instance.read" {
			foundPermission = true
		}
	}

	if !foundPermission {
		t.Fatalf("approved permissions after update = %v", approved)
	}

	approvals := client.object(http.MethodGet, activationPath+"/approvals", nil, http.StatusOK)
	items, _ := approvals["items"].([]any)
	foundApproved := map[string]bool{}

	for _, entry := range items {
		approval, _ := entry.(map[string]any)

		if extensionUpdateText(t, approval, "state") == "approved" {
			foundApproved[extensionUpdateText(t, approval, "kind")+"="+extensionUpdateText(t, approval, "value")] = true
		}
	}

	for _, key := range []string{"permission=instance.read", "event=deployment.updated"} {
		if !foundApproved[key] {
			t.Fatalf("approved row %s is missing after update: %v", key, items)
		}
	}

	status, hello := callUpdateBackend(t, client, fixture, "GET /hello", nil)

	if status != http.StatusOK || hello["package"] != updatePluginID || hello["version"] != "1.0.0" {
		t.Fatalf("backend hello after update: status %d, body %v", status, hello)
	}

	gotSettings, _ := hello["settings"].(map[string]any)

	if gotSettings["region"] != updateSettingValue {
		t.Fatalf("backend settings after update = %v", gotSettings)
	}

	status, stored := callUpdateBackend(t, client, fixture, "POST /storage", map[string]any{
		"op": "get", "key": updateStorageKey,
	})

	if status != http.StatusOK || stored["found"] != true || stored["value"] != updateStorageValue {
		t.Fatalf("plugin storage after update: status %d, reply %v", status, stored)
	}

	status, secret := callUpdateBackend(t, client, fixture, "POST /secret", nil)

	if status != http.StatusOK || secret["found"] != true || secret["secret"] != updateSecretToken {
		t.Fatalf("secret setting after update: status %d, found %v", status, secret["found"])
	}

	occurrences := extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_schedule_occurrences o
		JOIN extension_schedules s ON s.id = o.schedule_id
		WHERE s.activation_id = $1 AND o.state = 'succeeded'`, fixture.activation)
	distinct := extensionUpdateCount(t, location, `
		SELECT count(DISTINCT scheduled_for) FROM extension_schedule_occurrences o
		JOIN extension_schedules s ON s.id = o.schedule_id
		WHERE s.activation_id = $1`, fixture.activation)
	scheduledLogs := extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_logs
		WHERE activation_id = $1 AND message LIKE 'schedule:refresh:%'`, fixture.activation)

	if occurrences != expectedOccurrences || distinct != expectedOccurrences ||
		scheduledLogs != expectedOccurrences {
		t.Fatalf("schedule occurrences = %d (%d distinct), logs = %d, want %d",
			occurrences, distinct, scheduledLogs, expectedOccurrences)
	}

	delivered := extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_event_deliveries
		WHERE activation_id = $1 AND state = 'delivered'`, fixture.activation)
	eventLogs := extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_logs
		WHERE activation_id = $1 AND message LIKE 'event:deployment.updated:%'`, fixture.activation)

	if delivered != expectedEvents || eventLogs != expectedEvents {
		t.Fatalf("event deliveries = %d, logs = %d, want %d", delivered, eventLogs, expectedEvents)
	}
}

func verifyUpdateExtensionsDegraded(
	t *testing.T, client *extensionUpdateClient, location string, fixture extensionUpdateFixture,
) {
	t.Helper()

	packages := string(client.expect(http.MethodGet, "/api/v1/extensions/packages", nil, http.StatusOK))

	if !strings.Contains(packages, `"`+updatePluginID+`"`) {
		t.Fatalf("plugin package is missing after incompatible update: %s", packages)
	}

	theme := client.object(http.MethodGet, "/api/v1/extensions/theme/active", nil, http.StatusOK)

	if extensionUpdateText(t, theme, "packageId") != updateThemeID {
		t.Fatalf("active theme after incompatible update = %v", theme)
	}

	activationPath := "/api/v1/workspaces/" + fixture.workspace + "/extensions/activations/" + fixture.activation
	var activation map[string]any

	until(t, "the incompatible activation to degrade", func() bool {
		current := client.object(http.MethodGet, activationPath, nil, http.StatusOK)

		if extensionUpdateText(t, current, "state") != "degraded" {
			return false
		}

		activation = current

		return true
	})

	reason, _ := activation["degradedReason"].(string)

	if !strings.HasPrefix(reason, "api_incompatible") {
		t.Fatalf("degraded reason after incompatible API update = %q", reason)
	}

	status, content, _ := client.send(
		http.MethodPost,
		activationPath+"/requests",
		map[string]any{"method": "GET /hello"},
		"",
	)

	if status != http.StatusServiceUnavailable || !strings.Contains(string(content), `"extension_degraded"`) {
		t.Fatalf("plugin request on incompatible server: status %d: %s", status, content)
	}

	if count := extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_storage
		WHERE activation_id = $1 AND key = $2`, fixture.activation, updateStorageKey); count != 1 {
		t.Fatalf("plugin storage after incompatible update = %d, want 1", count)
	}
}
