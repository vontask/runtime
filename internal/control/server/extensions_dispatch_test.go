package server_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
)

func dispatchGuest(t *testing.T) []byte {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", ".."))

	if err != nil {
		t.Fatal(err)
	}

	module, err := os.MkdirTemp("", "dispatch-guest-")

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(module) })

	goMod := fmt.Sprintf("module guest\n\ngo 1.27.3\n\nrequire github.com/vontask/runtime v0.0.0\n\nreplace github.com/vontask/runtime => %q\n", filepath.ToSlash(root))

	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}

	source, err := os.ReadFile(filepath.Join(root, "internal", "control", "extensions", "dispatch", "testdata", "guest", "main.go"))

	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(module, "main.go"), source, 0o600); err != nil {
		t.Fatal(err)
	}

	output := filepath.Join(module, "backend.wasm")
	ctx, cancel := contextWithTimeout(t, 2*time.Minute)
	defer cancel()

	command := exec.CommandContext(ctx, "go", "build", "-buildmode=c-shared", "-o", output, ".")
	command.Dir = module
	command.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")

	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build dispatch guest: %v\n%s", err, combined)
	}

	wasm, err := os.ReadFile(output)

	if err != nil {
		t.Fatal(err)
	}

	return wasm
}

func contextWithTimeout(t *testing.T, timeout time.Duration) (context.Context, context.CancelFunc) {
	t.Helper()

	return context.WithTimeout(t.Context(), timeout)
}

func callPluginBackend(
	t *testing.T,
	caller *controltest.Caller,
	prefix string,
	activation uuid.UUID,
	body object,
) map[string]any {
	t.Helper()

	reply := controltest.Expect[generated.ExtensionRequestReply](
		t, caller, http.StatusOK, post,
		prefix+"/extensions/activations/"+activation.String()+"/requests", body,
	)

	result, ok := reply.Result.(map[string]any)

	if !ok {
		t.Fatalf("plugin reply is %T, want an object", reply.Result)
	}

	encoded, ok := result["body"].(string)

	if !ok || result["status"] == nil || result["headers"] == nil {
		return result
	}

	decodedBody, err := base64.StdEncoding.DecodeString(encoded)

	if err != nil {
		t.Fatalf("decode plugin response body: %v", err)
	}

	var decoded map[string]any

	if err := json.Unmarshal(decodedBody, &decoded); err != nil {
		t.Fatalf("decode plugin response %q: %v", decodedBody, err)
	}

	return decoded
}

func backendJSON(t *testing.T, body any) string {
	t.Helper()

	encoded, err := json.Marshal(body)

	if err != nil {
		t.Fatal(err)
	}

	return string(encoded)
}

func TestExtensionDispatchRightsHostCallsAndAudit(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	wasm := dispatchGuest(t)

	manifest := &extension.Manifest{
		API: extension.APIVersion, ID: "acme/dispatch", Name: "Dispatch plugin", Version: "1.0.0",
		Kind: extension.KindPlugin, Runtime: ">=1.0.0 <2.0.0",
		Publisher: extension.Publisher{Name: "Acme Pty Ltd"}, Description: "Dispatch tests.",
		Backend:  "backend.wasm",
		Settings: map[string]extension.Setting{"apiToken": {Type: extension.SettingString, Secret: true}},
		Requests: &extension.Requests{
			Permissions: []string{"config.read", "instance.read"}, OutboundHosts: []string{"127.0.0.1"},
		},
	}

	archive := buildExtensionArchive(t, manifest, map[string][]byte{
		"backend.wasm":         wasm,
		"dashboard/index.html": []byte("<!doctype html>"),
	})
	extensionInstallOK(t, root, archive, true)

	// Point 1 and 2: activation plus approval runs the background lifecycle as the plugin alone.
	activation := create[generated.ExtensionActivation](t, root, prefix+"/extensions/activations", object{
		"packageId": "acme/dispatch", "version": "1.0.0",
	})
	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.State != generated.ExtensionActivationStateActive {
		t.Fatalf("activation state = %s", activation.State)
	}

	var lifecycleLog string

	if err := control.Pool.QueryRow(t.Context(), `
		SELECT message FROM extension_logs
		WHERE workspace_id = $1 AND activation_id = $2 AND message LIKE 'lifecycle:activate:%'
		ORDER BY at DESC, id DESC LIMIT 1`, workspace.ID, activation.ID).Scan(&lifecycleLog); err != nil {
		t.Fatalf("read lifecycle log: %v", err)
	}

	if lifecycleLog != "lifecycle:activate:200:403" {
		t.Fatalf("background lifecycle call = %q, want approved read 200 and unapproved management 403", lifecycleLog)
	}

	// Point 1: a triggered call keeps no more than the caller's own rights.
	limited, limitedID := addMember(t, control, root, prefix, "limited")
	role := create[generated.RoleDefinition](t, root, prefix+"/roles", object{
		"name": "Dispatch limited", "permissions": []string{"config.read"},
	})
	grantBody := grant(limitedID, "user", "custom", workspace.RootScopeID, nil)
	grantBody["roleId"] = role.ID
	succeed(t, root, http.StatusCreated, post, prefix+"/grants", grantBody)

	callGuestAPI := func(caller *controltest.Caller, method, path, body string) map[string]any {
		t.Helper()

		input := object{"method": method, "path": path}
		if body != "" {
			input["body"] = body
		}

		return callPluginBackend(t, caller, prefix, activation.ID, object{
			"method": "POST",
			"params": object{"path": "/api", "body": input},
		})
	}

	instancesPath := "/api/v1/workspaces/" + workspace.ID.String() + "/instances"

	allowed := callGuestAPI(root, "GET", instancesPath, "")
	if status, _ := allowed["status"].(float64); status != http.StatusOK {
		t.Fatalf("root dispatched read = %v", allowed)
	}

	denied := callGuestAPI(limited, "GET", instancesPath, "")
	if status, _ := denied["status"].(float64); status != http.StatusForbidden {
		t.Fatalf("limited caller dispatched read = %v, want 403", denied)
	}

	// Point 3: operations refused for automation are refused to a plugin.
	refused := callGuestAPI(root, "POST", "/api/v1/workspaces/"+workspace.ID.String()+"/tokens", `{"name":"plugin"}`)
	if code, _ := refused["errorCode"].(string); code != "not_callable" {
		t.Fatalf("automation-refused operation = %v", refused)
	}

	// Point 4: http.fetch refuses an unapproved host and an approved internal address.
	unapproved := callPluginBackend(t, root, prefix, activation.ID, object{
		"method": "POST /fetch", "params": object{"method": "GET", "url": "https://unapproved.example/"},
	})
	if code, _ := unapproved["errorCode"].(string); code != "permission_denied" {
		t.Fatalf("unapproved fetch = %v", unapproved)
	}

	internal := callPluginBackend(t, root, prefix, activation.ID, object{
		"method": "POST /fetch", "params": object{"method": "GET", "url": "https://127.0.0.1/"},
	})
	if code, _ := internal["errorCode"].(string); code != "permission_denied" {
		t.Fatalf("internal fetch = %v", internal)
	}

	// Point 5: secrets.get returns only this activation's own secret settings.
	child := addScope(t, root, prefix, workspace.RootScopeID, "group", "child")
	other := create[generated.ExtensionActivation](t, root, prefix+"/extensions/activations", object{
		"packageId": "acme/dispatch", "version": "1.0.0", "scopeId": child.ID,
	})
	other = approvePendingApprovals(t, root, prefix, other.ID)

	setSecret := func(activationID uuid.UUID, value string) {
		t.Helper()

		path := prefix + "/extensions/activations/" + activationID.String()
		current := read[generated.ExtensionActivation](t, root, path)
		succeed(t, root, http.StatusOK, put, path+"/settings", object{
			"revision": current.Revision, "values": object{"apiToken": value},
		})
	}

	readSecret := func(activationID uuid.UUID) map[string]any {
		t.Helper()

		return callPluginBackend(t, root, prefix, activationID, object{"method": "POST /secret"})
	}

	rootSecret := readSecret(activation.ID)
	if found, _ := rootSecret["found"].(bool); found {
		t.Fatalf("secret exists before it was set: %v", rootSecret)
	}

	setSecret(activation.ID, "root-activation-secret")
	setSecret(other.ID, "child-activation-secret")

	own := readSecret(activation.ID)
	if value, _ := own["secret"].(string); value != "root-activation-secret" || own["found"] != true {
		t.Fatalf("root activation secret = %v", own)
	}

	ownOther := readSecret(other.ID)
	if value, _ := ownOther["secret"].(string); value != "child-activation-secret" || ownOther["found"] != true {
		t.Fatalf("child activation secret = %v", ownOther)
	}

	var leaked int
	if err := control.Pool.QueryRow(t.Context(), `
		SELECT count(*) FROM extension_logs
		WHERE workspace_id = $1 AND activation_id = $2 AND message LIKE '%root-activation-secret%'`,
		workspace.ID, activation.ID).Scan(&leaked); err != nil {
		t.Fatal(err)
	}

	if leaked != 0 {
		t.Fatalf("secret value appeared in %d log rows", leaked)
	}

	// Point 6: the audit record names both the plugin and the person behind the call.
	hello := callPluginBackend(t, root, prefix, activation.ID, object{"method": "GET /hello"})
	if hello["message"] != "hello" {
		t.Fatalf("backend hello = %v", hello)
	}

	var rootID, rootName string
	if err := control.Pool.QueryRow(t.Context(),
		"SELECT id::text, name FROM users WHERE email = 'root@example.com'").Scan(&rootID, &rootName); err != nil {
		t.Fatal(err)
	}

	var actorKind, actorID, actorName, ownerID, ownerName, details string
	if err := control.Pool.QueryRow(t.Context(), `
		SELECT actor_kind, actor_id::text, actor_name, coalesce(owner_id::text, ''), coalesce(owner_name, ''),
			details::text
		FROM audits
		WHERE workspace_id = $1 AND action = 'extension.requested' AND actor_id = $2
		ORDER BY at DESC, id DESC LIMIT 1`, workspace.ID, activation.ID).Scan(
		&actorKind, &actorID, &actorName, &ownerID, &ownerName, &details,
	); err != nil {
		t.Fatalf("read extension audit: %v", err)
	}

	if actorKind != "plugin" || actorID != activation.ID.String() || actorName != "acme/dispatch" ||
		ownerID != rootID || ownerName != rootName {
		t.Fatalf("audit actor = %s %s %s, owner = %s %s", actorKind, actorID, actorName, ownerID, ownerName)
	}

	if !strings.Contains(details, activation.ID.String()) || !strings.Contains(details, "acme/dispatch") {
		t.Fatalf("audit details = %s", details)
	}
}
