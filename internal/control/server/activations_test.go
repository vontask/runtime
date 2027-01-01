package server_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/extensions"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/extension"
)

func activationArchive(t *testing.T, manifest *extension.Manifest) []byte {
	t.Helper()

	return buildExtensionArchive(t, manifest, map[string][]byte{
		"dashboard/index.html": []byte("<!doctype html><script src=\"app.js\"></script>"),
		"dashboard/app.js":     []byte("console.log('activation')"),
	})
}

func installActivationPlugin(t *testing.T, root *controltest.Caller, manifest *extension.Manifest) generated.ExtensionPackageVersion {
	t.Helper()

	return extensionInstallOK(t, root, activationArchive(t, manifest), true)
}

func createActivation(t *testing.T, caller *controltest.Caller, prefix, packageID, version string) generated.ExtensionActivation {
	t.Helper()

	return create[generated.ExtensionActivation](t, caller, prefix+"/extensions/activations", object{
		"packageId": packageID, "version": version,
	})
}

func activationApprovals(t *testing.T, caller *controltest.Caller, prefix string, activationID uuid.UUID) []generated.ExtensionApproval {
	t.Helper()

	return read[generated.ExtensionApprovalList](t, caller,
		prefix+"/extensions/activations/"+activationID.String()+"/approvals").Items
}

func findApproval(t *testing.T, approvals []generated.ExtensionApproval, kind generated.ExtensionApprovalKind, value string) generated.ExtensionApproval {
	t.Helper()

	for _, approval := range approvals {
		if approval.Kind == kind && approval.Value == value {
			return approval
		}
	}

	t.Fatalf("no %s approval for %q in %+v", kind, value, approvals)

	return generated.ExtensionApproval{}
}

func decideActivationApproval(
	t *testing.T,
	caller *controltest.Caller,
	prefix string,
	activationID uuid.UUID,
	approvalID uuid.UUID,
	revision int64,
	decision generated.ExtensionApprovalDecisionValue,
) {
	t.Helper()

	succeed(t, caller, http.StatusNoContent, http.MethodPost,
		fmt.Sprintf("%s/extensions/activations/%s/approvals/%s", prefix, activationID, approvalID),
		object{"revision": revision, "decision": string(decision)})
}

func approvePendingApprovals(t *testing.T, caller *controltest.Caller, prefix string, activationID uuid.UUID) generated.ExtensionActivation {
	t.Helper()

	path := prefix + "/extensions/activations/" + activationID.String()

	for range 64 {
		activation := read[generated.ExtensionActivation](t, caller, path)

		if activation.State != generated.ExtensionActivationStatePendingApproval &&
			activation.State != generated.ExtensionActivationStateUpdatePending {
			return activation
		}

		approvals := activationApprovals(t, caller, prefix, activationID)
		approved := false

		for _, approval := range approvals {
			if approval.State != generated.ExtensionApprovalStatePending {
				continue
			}

			decideActivationApproval(t, caller, prefix, activationID, approval.ID,
				activation.Revision, generated.Approve)

			approved = true

			break
		}

		if !approved {
			t.Fatalf("activation %s is %s without pending approvals: %+v", activationID, activation.State, approvals)
		}
	}

	t.Fatalf("activation %s did not settle", activationID)

	return generated.ExtensionActivation{}
}

// TestActivationApprovalNeedsOwnPermissionAndScope covers point 1: activation and approval need workspace management,
// and approving a permission needs the approver to hold that permission at the activation scope.
func TestActivationApprovalNeedsOwnPermissionAndScope(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	manifest := pluginManifest("acme/guard", "1.0.0")
	manifest.Requests.Permissions = []string{"instance.read", "config.write"}
	installActivationPlugin(t, root, manifest)

	viewer, viewerID := addMember(t, control, root, prefix, "viewer")
	succeed(t, root, http.StatusCreated, post, prefix+"/grants",
		grant(viewerID, "user", "viewer", workspace.RootScopeID, nil))

	manager, managerID := addMember(t, control, root, prefix, "manager")
	managerRole := create[generated.RoleDefinition](t, root, prefix+"/roles", object{
		"name": "Activation manager", "permissions": []string{"scope.manage", "config.read", "instance.read"},
	})
	managerGrant := grant(managerID, "user", "custom", workspace.RootScopeID, nil)
	managerGrant["roleId"] = managerRole.ID
	succeed(t, root, http.StatusCreated, post, prefix+"/grants", managerGrant)

	child := addScope(t, root, prefix, workspace.RootScopeID, "group", "child")
	scoped, scopedID := addMember(t, control, root, prefix, "scoped")
	succeed(t, root, http.StatusCreated, post, prefix+"/grants",
		grant(scopedID, "user", "admin", child.ID, nil))

	// Somebody without workspace management can neither activate nor approve.
	refuse(t, viewer, "forbidden", post, prefix+"/extensions/activations", object{
		"packageId": "acme/guard", "version": "1.0.0",
	})

	activation := createActivation(t, root, prefix, "acme/guard", "1.0.0")

	if activation.State != generated.ExtensionActivationStatePendingApproval {
		t.Fatalf("new activation state = %s", activation.State)
	}

	approvals := activationApprovals(t, root, prefix, activation.ID)
	permission := findApproval(t, approvals, generated.ExtensionApprovalKindPermission, "instance.read")
	extraPermission := findApproval(t, approvals, generated.ExtensionApprovalKindPermission, "config.write")

	refuse(t, viewer, "forbidden", post,
		fmt.Sprintf("%s/extensions/activations/%s/approvals/%s", prefix, activation.ID, permission.ID),
		object{"revision": activation.Revision, "decision": "approve"})

	// A manager may not approve a permission they do not hold themselves.
	refuse(t, manager, "forbidden", post,
		fmt.Sprintf("%s/extensions/activations/%s/approvals/%s", prefix, activation.ID, extraPermission.ID),
		object{"revision": activation.Revision, "decision": "approve"})

	// A manager whose management grant is on a child scope may not approve at the workspace root.
	refuse(t, scoped, "forbidden", post,
		fmt.Sprintf("%s/extensions/activations/%s/approvals/%s", prefix, activation.ID, permission.ID),
		object{"revision": activation.Revision, "decision": "approve"})

	// The same manager can approve the permission they do hold.
	decideActivationApproval(t, manager, prefix, activation.ID, permission.ID, activation.Revision, generated.Approve)

	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.State != generated.ExtensionActivationStatePendingApproval {
		t.Fatalf("activation became %s before every permission was approved", activation.State)
	}

	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.State != generated.ExtensionActivationStateActive {
		t.Fatalf("activation after all approvals = %s", activation.State)
	}
}

// TestActivationUpdateRequestsExtraRightsBeforeSwitch covers point 2: an update asking for more permissions, hosts,
// events or schedules waits on the old version, rejection keeps the old version, and approval switches versions.
func TestActivationUpdateRequestsExtraRightsBeforeSwitch(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	first := pluginManifest("acme/updates", "1.0.0")
	first.Requests.Permissions = []string{"instance.read"}
	first.Requests.OutboundHosts = []string{"old.example.com"}
	first.Requests.Events = []string{"old.event"}
	installActivationPlugin(t, root, first)

	second := pluginManifest("acme/updates", "1.1.0")
	second.Requests.Permissions = []string{"instance.read", "instance.control"}
	second.Requests.OutboundHosts = []string{"old.example.com", "new.example.com"}
	second.Requests.Events = []string{"old.event", "new.event"}
	second.Requests.Schedules = []extension.Schedule{{Name: "refresh", Cron: "*/5 * * * *", TimeZone: "UTC"}}
	installActivationPlugin(t, root, second)

	activation := createActivation(t, root, prefix, "acme/updates", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.State != generated.ExtensionActivationStateActive || activation.Version != "1.0.0" {
		t.Fatalf("initial activation: %+v", activation)
	}

	updatePath := prefix + "/extensions/activations/" + activation.ID.String() + "/update"
	succeed(t, root, http.StatusOK, post, updatePath, object{
		"revision": activation.Revision, "version": "1.1.0",
	})

	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.State != generated.ExtensionActivationStateUpdatePending || activation.Version != "1.0.0" ||
		activation.PendingVersion == nil || *activation.PendingVersion != "1.1.0" {
		t.Fatalf("pending update did not keep the old version: %+v", activation)
	}

	approvals := activationApprovals(t, root, prefix, activation.ID)
	addedPermission := findApproval(t, approvals, generated.ExtensionApprovalKindPermission, "instance.control")
	addedHost := findApproval(t, approvals, generated.ExtensionApprovalKindOutboundHost, "new.example.com")
	findApproval(t, approvals, generated.ExtensionApprovalKindEvent, "new.event")

	foundSchedule := false

	for _, approval := range approvals {
		if approval.Kind == generated.ExtensionApprovalKindSchedule &&
			strings.Contains(approval.Value, `"name":"refresh"`) {
			foundSchedule = true
		}
	}

	if !foundSchedule {
		t.Fatalf("schedule approval missing: %+v", approvals)
	}

	if addedPermission.State != generated.ExtensionApprovalStatePending ||
		addedHost.State != generated.ExtensionApprovalStatePending {
		t.Fatalf("new requests were not pending: %+v", approvals)
	}

	// The effective activation at the workspace scope is still the old version while approvals wait.
	effective := read[generated.ExtensionActivationPage](t, root,
		prefix+"/extensions/activations?scopeId="+workspace.RootScopeID.String())

	if len(effective.Items) != 1 || effective.Items[0].Version != "1.0.0" ||
		effective.Items[0].State != generated.ExtensionActivationStateUpdatePending {
		t.Fatalf("effective activation during update: %+v", effective.Items)
	}

	// Approving one addition alone does not switch versions.
	decideActivationApproval(t, root, prefix, activation.ID, addedPermission.ID, activation.Revision, generated.Approve)
	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.State != generated.ExtensionActivationStateUpdatePending || activation.Version != "1.0.0" {
		t.Fatalf("partial approval switched the activation: %+v", activation)
	}

	// Refusing another addition cancels the update and leaves the old version running.
	decideActivationApproval(t, root, prefix, activation.ID, addedHost.ID, activation.Revision, generated.Reject)
	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.State != generated.ExtensionActivationStateActive || activation.Version != "1.0.0" ||
		activation.PendingVersion != nil {
		t.Fatalf("rejected update did not keep the old version: %+v", activation)
	}

	effective = read[generated.ExtensionActivationPage](t, root,
		prefix+"/extensions/activations?scopeId="+workspace.RootScopeID.String())

	if len(effective.Items) != 1 || effective.Items[0].Version != "1.0.0" ||
		effective.Items[0].State != generated.ExtensionActivationStateActive {
		t.Fatalf("old version after rejection: %+v", effective.Items)
	}

	// Asking again and approving every addition switches to the new version.
	succeed(t, root, http.StatusOK, post, updatePath, object{
		"revision": activation.Revision, "version": "1.1.0",
	})
	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.State != generated.ExtensionActivationStateUpdatePending {
		t.Fatalf("second update request: %+v", activation)
	}

	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.State != generated.ExtensionActivationStateActive || activation.Version != "1.1.0" ||
		activation.PendingVersion != nil || activation.PreviousVersion == nil || *activation.PreviousVersion != "1.0.0" {
		t.Fatalf("approved update did not switch versions: %+v", activation)
	}
}

// TestActivationRollbackKeepsWithdrawnRights covers point 3: returning to an earlier version does not approve a
// permission that a person explicitly withdrew.
func TestActivationRollbackKeepsWithdrawnRights(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	first := pluginManifest("acme/rollback", "1.0.0")
	first.Requests.Permissions = []string{"instance.read"}
	installActivationPlugin(t, root, first)

	second := pluginManifest("acme/rollback", "1.1.0")
	second.Requests.Permissions = []string{"instance.read"}
	installActivationPlugin(t, root, second)

	activation := createActivation(t, root, prefix, "acme/rollback", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	updatePath := prefix + "/extensions/activations/" + activation.ID.String() + "/update"
	succeed(t, root, http.StatusOK, post, updatePath, object{
		"revision": activation.Revision, "version": "1.1.0",
	})

	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.State != generated.ExtensionActivationStateActive || activation.Version != "1.1.0" {
		t.Fatalf("update to 1.1.0: %+v", activation)
	}

	approvals := activationApprovals(t, root, prefix, activation.ID)
	permission := findApproval(t, approvals, generated.ExtensionApprovalKindPermission, "instance.read")

	if permission.State != generated.ExtensionApprovalStateApproved {
		t.Fatalf("permission before withdrawal: %+v", permission)
	}

	decideActivationApproval(t, root, prefix, activation.ID, permission.ID, activation.Revision, generated.Withdraw)
	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	rollbackPath := prefix + "/extensions/activations/" + activation.ID.String() + "/rollback"
	succeed(t, root, http.StatusOK, post, rollbackPath, object{"revision": activation.Revision})

	activation = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+activation.ID.String())

	if activation.Version != "1.0.0" {
		t.Fatalf("rollback version = %s", activation.Version)
	}

	approvals = activationApprovals(t, root, prefix, activation.ID)
	permission = findApproval(t, approvals, generated.ExtensionApprovalKindPermission, "instance.read")

	if permission.State != generated.ExtensionApprovalStateWithdrawn {
		t.Fatalf("rollback restored a withdrawn permission: %+v", permission)
	}

	handler := extensions.NewHandler(control.Pool, extensions.Options{Version: "1.5.0"})
	running, err := handler.RunningActivation(t.Context(), workspace.ID, activation.ID)

	if err != nil {
		t.Fatal(err)
	}

	for _, held := range running.ApprovedPermissions {
		if held == "instance.read" {
			t.Fatalf("running activation regained withdrawn permission: %+v", running.ApprovedPermissions)
		}
	}
}

// TestActivationSecretSettingIsNotDisclosed covers point 4: a secret setting is omitted from every response, audit
// and log, while the stored value is sealed and not plaintext.
func TestActivationSecretSettingIsNotDisclosed(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	const secretValue = "activation-secret-value-9f27c3"

	manifest := pluginManifest("acme/secret", "1.0.0")
	manifest.Requests = nil
	manifest.Settings = map[string]extension.Setting{
		"apiToken": {Type: extension.SettingString, Secret: true, Required: true},
		"region":   {Type: extension.SettingString, Default: "syd"},
	}
	installActivationPlugin(t, root, manifest)

	activation := createActivation(t, root, prefix, "acme/secret", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)
	activationPath := prefix + "/extensions/activations/" + activation.ID.String()

	settingsPath := activationPath + "/settings"
	response := root.Send(t, http.MethodPut, settingsPath, object{
		"revision": activation.Revision,
		"values":   object{"apiToken": secretValue, "region": "mel"},
	})

	if response.Status != http.StatusOK {
		t.Fatalf("put settings: %d %s", response.Status, response.Body)
	}

	if bytes.Contains(response.Body, []byte(secretValue)) {
		t.Fatalf("settings response disclosed the secret: %s", response.Body)
	}

	var saved generated.ExtensionActivationSettings

	if err := json.Unmarshal(response.Body, &saved); err != nil {
		t.Fatal(err)
	}

	if !saved.SecretSet["apiToken"] || saved.Values["region"] != "mel" {
		t.Fatalf("settings response: %+v", saved)
	}

	if _, present := saved.Values["apiToken"]; present {
		t.Fatalf("secret value returned in values: %+v", saved.Values)
	}

	for _, path := range []string{settingsPath, activationPath} {
		response = root.Send(t, http.MethodGet, path, nil)

		if response.Status != http.StatusOK {
			t.Fatalf("get %s: %d %s", path, response.Status, response.Body)
		}

		if bytes.Contains(response.Body, []byte(secretValue)) {
			t.Fatalf("GET %s disclosed the secret: %s", path, response.Body)
		}
	}

	// The stored row has ciphertext and no plaintext value or content.
	var valueNull, secret bool
	var ciphertext, nonce, wrapped, binding []byte
	var keyID string

	err := control.Pool.QueryRow(t.Context(), `SELECT value IS NULL, secret, ciphertext, nonce, wrapped_key,
		key_nonce, coalesce(key_id, '') FROM extension_activation_settings
		WHERE workspace_id = $1 AND activation_id = $2 AND key = 'apiToken'`,
		workspace.ID, activation.ID).Scan(&valueNull, &secret, &ciphertext, &nonce, &wrapped, &binding, &keyID)

	if err != nil {
		t.Fatal(err)
	}

	if !valueNull || !secret || len(ciphertext) == 0 || len(nonce) == 0 || len(wrapped) == 0 ||
		len(binding) == 0 || keyID == "" {
		t.Fatalf("secret row is not sealed: valueNull=%v secret=%v ciphertext=%d nonce=%d wrapped=%d binding=%d key=%q",
			valueNull, secret, len(ciphertext), len(nonce), len(wrapped), len(binding), keyID)
	}

	if bytes.Contains(ciphertext, []byte(secretValue)) || bytes.Contains(wrapped, []byte(secretValue)) {
		t.Fatal("stored ciphertext contains the secret plaintext")
	}

	// Audit records never name the value.
	if count := extensionCount(t, control,
		`SELECT count(*) FROM audits a WHERE a::text LIKE '%' || $1 || '%'`, secretValue); count != 0 {
		t.Fatalf("%d audit records contain the secret", count)
	}

	if count := extensionCount(t, control,
		`SELECT count(*) FROM audits WHERE action = 'extension.settings.updated' AND workspace_id = $1
			AND outcome = 'succeeded'`, workspace.ID); count == 0 {
		t.Fatal("setting update was not audited")
	}

	// Plugin log output returned by the API does not contain the secret either.
	handler := extensions.NewHandler(control.Pool, extensions.Options{Version: "1.5.0"})

	if err := handler.WriteActivationLog(t.Context(), workspace.ID, activation.ID, uuid.Nil, "info",
		"settings applied"); err != nil {
		t.Fatal(err)
	}

	response = root.Send(t, http.MethodGet, activationPath+"/logs", nil)

	if response.Status != http.StatusOK || !bytes.Contains(response.Body, []byte("settings applied")) {
		t.Fatalf("activation logs: %d %s", response.Status, response.Body)
	}

	if bytes.Contains(response.Body, []byte(secretValue)) {
		t.Fatalf("plugin logs disclosed the secret: %s", response.Body)
	}

	if count := extensionCount(t, control,
		`SELECT count(*) FROM extension_logs WHERE message LIKE '%' || $1 || '%'`, secretValue); count != 0 {
		t.Fatalf("%d plugin log rows contain the secret", count)
	}
}

// TestActivationIsolationBetweenWorkspaces covers point 5: another workspace can neither see nor change an activation.
func TestActivationIsolationBetweenWorkspaces(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	_, firstPrefix := controltest.Tenant(t, root, "first")
	second, secondPrefix := controltest.Tenant(t, root, "second")

	manifest := pluginManifest("acme/isolated", "1.0.0")
	manifest.Requests = nil
	installActivationPlugin(t, root, manifest)

	activation := createActivation(t, root, firstPrefix, "acme/isolated", "1.0.0")
	activation = approvePendingApprovals(t, root, firstPrefix, activation.ID)
	activationPath := firstPrefix + "/extensions/activations/" + activation.ID.String()
	approvals := activationApprovals(t, root, firstPrefix, activation.ID)

	outsider, outsiderID := addMember(t, control, root, secondPrefix, "outsider")
	succeed(t, root, http.StatusCreated, post, secondPrefix+"/grants",
		grant(outsiderID, "user", "admin", second.RootScopeID, nil))

	listed := read[generated.ExtensionActivationPage](t, outsider, secondPrefix+"/extensions/activations")

	if len(listed.Items) != 0 {
		t.Fatalf("foreign workspace listed activations: %+v", listed.Items)
	}

	refuse(t, outsider, "not_found", get, firstPrefix+"/extensions/activations", nil)
	refuse(t, outsider, "not_found", get, activationPath, nil)
	refuse(t, outsider, "not_found", patch, activationPath, object{
		"revision": activation.Revision, "state": "disabled",
	})
	refuse(t, outsider, "not_found", remove, activationPath+"?revision=1", nil)

	if len(approvals) > 0 {
		refuse(t, outsider, "not_found", post,
			activationPath+"/approvals/"+approvals[0].ID.String(),
			object{"revision": activation.Revision, "decision": "withdraw"})
	}

	unchanged := read[generated.ExtensionActivation](t, root, activationPath)

	if unchanged.State != generated.ExtensionActivationStateActive || unchanged.Revision != activation.Revision {
		t.Fatalf("activation changed from another workspace: %+v", unchanged)
	}
}

// TestActivationRemovalKeepsOrDeletesStorage covers point 6: removal preserves storage unless deletion was confirmed.
func TestActivationRemovalKeepsOrDeletesStorage(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	manifest := pluginManifest("acme/storage", "1.0.0")
	manifest.Requests = nil
	installActivationPlugin(t, root, manifest)

	activation := createActivation(t, root, prefix, "acme/storage", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)
	activationPath := prefix + "/extensions/activations/" + activation.ID.String()

	execute(t, control, `INSERT INTO extension_storage (workspace_id, package_id, scope_id, key, value, activation_id)
		VALUES ($1, 'acme/storage', $2, 'cache', $3, $4)`,
		workspace.ID, workspace.RootScopeID, []byte("kept"), activation.ID)

	succeed(t, root, http.StatusNoContent, remove,
		fmt.Sprintf("%s?revision=%d", activationPath, activation.Revision), nil)

	if count := extensionCount(t, control,
		`SELECT count(*) FROM extension_storage WHERE workspace_id = $1 AND package_id = 'acme/storage'`,
		workspace.ID); count != 1 {
		t.Fatalf("unconfirmed removal deleted storage: %d rows remain", count)
	}

	refuse(t, root, "not_found", get, activationPath, nil)

	activation = createActivation(t, root, prefix, "acme/storage", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)
	activationPath = prefix + "/extensions/activations/" + activation.ID.String()

	succeed(t, root, http.StatusNoContent, remove,
		fmt.Sprintf("%s?revision=%d&deleteStorage=true", activationPath, activation.Revision), nil)

	if count := extensionCount(t, control,
		`SELECT count(*) FROM extension_storage WHERE workspace_id = $1 AND package_id = 'acme/storage'`,
		workspace.ID); count != 0 {
		t.Fatalf("confirmed removal kept %d storage rows", count)
	}
}

// TestActivationCircuitOpensAndRetryCloses covers point 7: repeated failures degrade the activation and open the
// circuit, which refuses dispatch until retry closes it again.
func TestActivationCircuitOpensAndRetryCloses(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	manifest := pluginManifest("acme/circuit", "1.0.0")
	manifest.Requests = nil
	installActivationPlugin(t, root, manifest)

	activation := createActivation(t, root, prefix, "acme/circuit", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)
	activationPath := prefix + "/extensions/activations/" + activation.ID.String()

	handler := extensions.NewHandler(control.Pool, extensions.Options{Version: "1.5.0"})

	for attempt := 1; attempt <= 4; attempt++ {
		opened, err := handler.RecordActivationFailure(t.Context(), workspace.ID, activation.ID,
			"backend_failed", "boom")

		if err != nil {
			t.Fatal(err)
		}

		if opened {
			t.Fatalf("circuit opened on failure %d", attempt)
		}

		current := read[generated.ExtensionActivation](t, root, activationPath)

		if current.State != generated.ExtensionActivationStateActive || current.FailureCount != attempt {
			t.Fatalf("state after failure %d: %+v", attempt, current)
		}
	}

	opened, err := handler.RecordActivationFailure(t.Context(), workspace.ID, activation.ID,
		"backend_failed", "boom")

	if err != nil {
		t.Fatal(err)
	}

	if !opened {
		t.Fatal("circuit did not open on the fifth failure")
	}

	activation = read[generated.ExtensionActivation](t, root, activationPath)

	if activation.State != generated.ExtensionActivationStateDegraded || activation.FailureCount != 5 ||
		activation.CircuitUntil == nil || activation.DegradedReason == nil ||
		!strings.Contains(*activation.DegradedReason, "backend_failed") {
		t.Fatalf("degraded activation: %+v", activation)
	}

	running, err := handler.RunningActivation(t.Context(), workspace.ID, activation.ID)

	if err != nil {
		t.Fatal(err)
	}

	if running.State != "degraded" || running.CircuitUntil == nil {
		t.Fatalf("open circuit did not refuse dispatch: %+v", running)
	}

	succeed(t, root, http.StatusOK, post, activationPath+"/retry", object{"revision": activation.Revision})

	activation = read[generated.ExtensionActivation](t, root, activationPath)

	if activation.State != generated.ExtensionActivationStateActive || activation.FailureCount != 0 ||
		activation.CircuitUntil != nil || activation.DegradedReason != nil {
		t.Fatalf("retry did not close the circuit: %+v", activation)
	}

	running, err = handler.RunningActivation(t.Context(), workspace.ID, activation.ID)

	if err != nil {
		t.Fatal(err)
	}

	if running.State != "active" || running.CircuitUntil != nil {
		t.Fatalf("retry did not restore dispatch: %+v", running)
	}
}

func TestActivationApprovalAndDispatchRequireDependencies(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	baseManifest := pluginManifest("acme/base", "1.0.0")
	baseManifest.Requests = nil
	installActivationPlugin(t, root, baseManifest)
	base := createActivation(t, root, prefix, "acme/base", "1.0.0")
	base = approvePendingApprovals(t, root, prefix, base.ID)

	consumerManifest := pluginManifest("acme/consumer", "1.0.0")
	consumerManifest.Requests = nil
	consumerManifest.Dependencies = map[string]string{"acme/base": "^1.0.0"}
	installActivationPlugin(t, root, consumerManifest)
	consumer := createActivation(t, root, prefix, "acme/consumer", "1.0.0")

	basePath := prefix + "/extensions/activations/" + base.ID.String()
	base = read[generated.ExtensionActivation](t, root, basePath)
	put := root.Send(t, http.MethodPatch, basePath, object{
		"revision": base.Revision, "state": "disabled",
	})

	if put.Status != http.StatusOK {
		t.Fatalf("disable dependency: %d %s", put.Status, put.Body)
	}

	approvals := activationApprovals(t, root, prefix, consumer.ID)
	approval := findApproval(t, approvals, generated.ExtensionApprovalKindStorage, "1048576")
	consumer = read[generated.ExtensionActivation](t, root, prefix+"/extensions/activations/"+consumer.ID.String())
	refused := root.Send(t, http.MethodPost,
		prefix+"/extensions/activations/"+consumer.ID.String()+"/approvals/"+approval.ID.String(),
		object{"revision": consumer.Revision, "decision": "approve"})

	if refused.Status != http.StatusConflict || !strings.Contains(string(refused.Body), "dependency_unsatisfied") {
		t.Fatalf("approval without dependency: %d %s", refused.Status, refused.Body)
	}

	base = read[generated.ExtensionActivation](t, root, basePath)
	put = root.Send(t, http.MethodPatch, basePath, object{"revision": base.Revision, "state": "active"})

	if put.Status != http.StatusOK {
		t.Fatalf("reactivate dependency: %d %s", put.Status, put.Body)
	}

	consumer = approvePendingApprovals(t, root, prefix, consumer.ID)

	if consumer.State != generated.ExtensionActivationStateActive {
		t.Fatalf("consumer state = %s", consumer.State)
	}

	if _, err := control.Pool.Exec(t.Context(),
		`UPDATE extension_activations SET state = 'disabled' WHERE id = $1`, base.ID); err != nil {
		t.Fatal(err)
	}

	dispatch := root.Send(t, http.MethodPost,
		prefix+"/extensions/activations/"+consumer.ID.String()+"/requests",
		object{"method": "ping", "params": object{}})

	if dispatch.Status != http.StatusConflict || !strings.Contains(string(dispatch.Body), "dependency_unsatisfied") {
		t.Fatalf("dispatch without dependency: %d %s", dispatch.Status, dispatch.Body)
	}
}

func TestExtensionsDisabledStopsRuntimeButAllowsManagement(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	_, prefix := controltest.Tenant(t, root, "main")

	manifest := pluginManifest("acme/offline", "1.0.0")
	manifest.Requests = nil
	installed := installActivationPlugin(t, root, manifest)

	state := read[generated.ExtensionState](t, root, "/extensions/state")
	state = putExtensionState(t, root, object{"revision": state.Revision, "enabled": false}, http.StatusOK)

	if state.Enabled {
		t.Fatal("extensions still enabled")
	}

	activation := createActivation(t, root, prefix, "acme/offline", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.State != generated.ExtensionActivationStateActive {
		t.Fatalf("management while disabled: %s", activation.State)
	}

	path := prefix + "/extensions/activations/" + activation.ID.String()
	request := root.Send(t, http.MethodPost, path+"/requests", object{
		"method": "ping", "params": object{},
	})

	if request.Status != http.StatusServiceUnavailable || !strings.Contains(string(request.Body), "extension_disabled") {
		t.Fatalf("dispatch while disabled: %d %s", request.Status, request.Body)
	}

	served, _ := extensionFile(t, control, "/extensions/"+installed.Digest+"/dashboard/index.html", nil)
	if served.Status != http.StatusNotFound {
		t.Fatalf("package file while disabled: %d", served.Status)
	}

	updated := read[generated.ExtensionActivation](t, root, path)
	put := root.Send(t, http.MethodPatch, path, object{"revision": updated.Revision, "state": "disabled"})
	if put.Status != http.StatusOK {
		t.Fatalf("deactivate while disabled: %d %s", put.Status, put.Body)
	}

	updated = read[generated.ExtensionActivation](t, root, path)
	removed := root.Send(t, http.MethodDelete, path+"?revision="+fmt.Sprint(updated.Revision), nil)
	if removed.Status != http.StatusNoContent {
		t.Fatalf("remove while disabled: %d %s", removed.Status, removed.Body)
	}
}

// TestActivationFrameAddressAndPlacementState covers the frame contract: the running version digest addresses its
// files, approved permissions are the ones reported, and workspace members see when extensions are switched off.
func TestActivationFrameAddressAndPlacementState(t *testing.T) {
	control := extensionTestStart(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	first := pluginManifest("acme/frame", "1.0.0")
	first.Requests = &extension.Requests{
		Permissions: []string{"instance.read"}, Storage: &extension.StorageLimit{Bytes: 2048},
	}
	first.Dashboard = &extension.Dashboard{
		Entry: "dashboard/index.html",
		ExtensionPoints: []extension.ExtensionPoint{{
			ID: "widget", Type: extension.PointWorkspaceOverview, Title: "Frame widget",
			Entry: "dashboard/widget.html",
		}},
	}
	firstContent := []byte("<!doctype html><p>first frame</p>")
	firstArchive := buildExtensionArchive(t, first, map[string][]byte{
		"dashboard/index.html":  []byte("<!doctype html>index one"),
		"dashboard/widget.html": firstContent,
	})
	firstVersion := extensionInstallOK(t, root, firstArchive, true)

	second := pluginManifest("acme/frame", "1.1.0")
	second.Requests = &extension.Requests{
		Permissions: []string{"instance.read", "config.write"}, Storage: &extension.StorageLimit{Bytes: 2048},
	}
	second.Dashboard = first.Dashboard
	secondContent := []byte("<!doctype html><p>second frame</p>")
	secondArchive := buildExtensionArchive(t, second, map[string][]byte{
		"dashboard/index.html":  []byte("<!doctype html>index two"),
		"dashboard/widget.html": secondContent,
	})
	secondVersion := extensionInstallOK(t, root, secondArchive, true)

	member, memberID := addMember(t, control, root, prefix, "member")
	succeed(t, root, http.StatusCreated, post, prefix+"/grants",
		grant(memberID, "user", "viewer", workspace.RootScopeID, nil))

	activation := createActivation(t, root, prefix, "acme/frame", "1.0.0")
	activation = approvePendingApprovals(t, root, prefix, activation.ID)
	activationPath := prefix + "/extensions/activations/" + activation.ID.String()

	effective := func() generated.ExtensionActivationPage {
		t.Helper()

		return read[generated.ExtensionActivationPage](t, member,
			prefix+"/extensions/activations?scopeId="+workspace.RootScopeID.String())
	}

	checkFrame := func(version generated.ExtensionPackageVersion, content []byte) {
		t.Helper()

		page := effective()

		if !page.ExtensionsEnabled || len(page.Items) != 1 {
			t.Fatalf("member activation page: %+v", page)
		}

		item := page.Items[0]

		if item.Version != version.Version || item.Digest != version.Digest {
			t.Fatalf("running version or digest = %s %s, want %s %s",
				item.Version, item.Digest, version.Version, version.Digest)
		}

		if item.Manifest.Dashboard == nil || item.Manifest.Dashboard.ExtensionPoints == nil ||
			len(*item.Manifest.Dashboard.ExtensionPoints) != 1 {
			t.Fatalf("manifest dashboard: %+v", item.Manifest.Dashboard)
		}

		point := (*item.Manifest.Dashboard.ExtensionPoints)[0]
		address := "/extensions/" + item.Digest + "/" + point.Entry

		served, body := extensionFile(t, control, address, nil)
		doctype := "<!doctype html>"
		bootstrap := `<script src="/extensions/` + item.Digest + `/__runtime_bootstrap.js"></script>`
		expected := doctype + bootstrap + strings.TrimPrefix(string(content), doctype)

		if served.Status != http.StatusOK || !bytes.Equal(body, []byte(expected)) {
			t.Fatalf("frame file %s: %d %q, want %q", address, served.Status, body, expected)
		}

		for name, wanted := range map[string]string{
			"Access-Control-Allow-Origin": "*",
			"X-Content-Type-Options":      "nosniff",
			"Content-Type":                "text/html; charset=utf-8",
		} {
			if got := served.Header.Get(name); got != wanted {
				t.Errorf("frame %s: %s = %q, want %q", address, name, got, wanted)
			}
		}

		if policy := served.Header.Get("Content-Security-Policy"); !strings.Contains(policy,
			"default-src 'none'") || !strings.Contains(policy,
			"script-src "+control.URL+"/extensions/"+item.Digest+"/") ||
			!strings.Contains(policy, "frame-ancestors "+control.URL) ||
			!strings.Contains(policy, "sandbox allow-scripts") ||
			!strings.Contains(policy, "connect-src 'none'") {
			t.Errorf("frame %s security policy = %q", address, policy)
		}
	}

	checkFrame(firstVersion, firstContent)

	page := effective()

	if !slices.Equal(page.Items[0].ApprovedPermissions, []string{"instance.read"}) {
		t.Fatalf("approved permissions = %v", page.Items[0].ApprovedPermissions)
	}

	updatePath := activationPath + "/update"
	succeed(t, root, http.StatusOK, post, updatePath, object{
		"revision": activation.Revision, "version": "1.1.0",
	})

	activation = read[generated.ExtensionActivation](t, root, activationPath)

	if activation.State != generated.ExtensionActivationStateUpdatePending {
		t.Fatalf("update did not wait for approval: %+v", activation)
	}

	// While the update waits, the old version and its digest are still the running ones, and the pending permission
	// is not reported as approved.
	checkFrame(firstVersion, firstContent)

	page = effective()

	if !slices.Equal(page.Items[0].ApprovedPermissions, []string{"instance.read"}) {
		t.Fatalf("pending update approved permissions = %v", page.Items[0].ApprovedPermissions)
	}

	activation = approvePendingApprovals(t, root, prefix, activation.ID)

	if activation.Version != "1.1.0" {
		t.Fatalf("approved update version = %s", activation.Version)
	}

	checkFrame(secondVersion, secondContent)

	page = effective()

	if !slices.Equal(page.Items[0].ApprovedPermissions, []string{"config.write", "instance.read"}) {
		t.Fatalf("updated approved permissions = %v", page.Items[0].ApprovedPermissions)
	}

	succeed(t, root, http.StatusOK, post, activationPath+"/rollback", object{"revision": activation.Revision})

	checkFrame(firstVersion, firstContent)

	page = effective()

	if !slices.Equal(page.Items[0].ApprovedPermissions, []string{"instance.read"}) {
		t.Fatalf("rolled back approved permissions = %v", page.Items[0].ApprovedPermissions)
	}

	// Turning extensions off hides the state from administrators only; the member still learns it from the list,
	// and the package file is no longer served.
	state := read[generated.ExtensionState](t, root, "/extensions/state")
	succeed(t, root, http.StatusOK, put, "/extensions/state", object{
		"revision": state.Revision, "enabled": false,
	})

	page = effective()

	if page.ExtensionsEnabled {
		t.Fatalf("disabled extensions reported as enabled: %+v", page)
	}

	points := *page.Items[0].Manifest.Dashboard.ExtensionPoints
	frameAddress := "/extensions/" + page.Items[0].Digest + "/" + points[0].Entry
	served, _ := extensionFile(t, control, frameAddress, nil)

	if served.Status != http.StatusNotFound {
		t.Fatalf("disabled frame file %s: %d", frameAddress, served.Status)
	}
}
