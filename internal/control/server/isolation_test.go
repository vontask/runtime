package server_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/api"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/release"
)

// marker is part of every name and value that only people with access to the first application may see.
const marker = "hidden"

// unprotected lists the operations that need no credential. A new one must be added here on purpose.
var unprotected = []string{
	"answerSignInChallenge", "completeAccountReset", "completeSetup", "createSession", "finishProviderSignIn",
	"getActiveTheme", "getBranding", "getBrandingImage", "getBuild", "getContract", "getSetup",
	"getSignInChallenge", "getSignInMethods", "startProviderSignIn",
}

// personal lists the operations outside a workspace that everyone may use, because they cover only the
// caller. The key that verifies audit exports is public.
var personal = []string{
	"changePassword", "confirmSecondFactor", "createSecondFactor", "createSshKey", "deleteSecondFactor",
	"deleteSession", "deleteSshKey", "getAccountSecurity", "getAuditKey", "getFileSearchOptions", "getPrincipal",
	"linkIdentity", "listSshKeys", "listWorkspaces", "replaceRecoveryCodes", "setFileSearchOptions", "unlinkIdentity",
}

// shared lists the operations that return what belongs to the whole workspace. An agent serves every application, and
// someone who manages access to one application needs to find the member, token, or role to grant.
var shared = []string{
	"getAccessSummary", "getAgent", "getAgentUsage", "getCapacity", "listAgents", "listMembers", "listRoles", "listTokens",
}

// itemised lists the operations that decide each item of the request on its own.
var itemised = []string{
	"commandInstances", "decideLoopChanges", "decideLoopCredentials", "dismissFiles", "importFiles", "releaseLoop", "requestSearch",
}

// passing holds tables that change with any request or on a timer. usage holds columns that record only when something
// was used.
var (
	passing = []string{
		"agent_channels", "agent_updaters", "audits", "audit_chains", "audit_checkpoints", "audit_positions", "audit_queue",
		"audit_repeats", "audit_seals", "event_horizon", "events", "goose_db_version", "known_browsers",
		"server_replicas", "sessions", "sign_in_flows", "update_checks", "usage_points", "usage_windows",
	}

	usage = []string{"last_used_at", "last_seen_at", "announced_offline_at"}
)

// endpoint is one operation of the OpenAPI document.
type endpoint struct {
	id     string
	method string
	path   string

	public bool

	operation *openapi3.Operation
}

func (endpoint *endpoint) workspace() bool {
	return strings.HasPrefix(endpoint.path, "/workspaces/{workspaceId}")
}

// endpoints returns every operation, reads first and deletions last, so that a fixture lasts as long as possible.
func endpoints(t *testing.T) []endpoint {
	t.Helper()

	document, err := openapi3.NewLoader().LoadFromData(api.Document)

	if err != nil {
		t.Fatal(err)
	}

	var found []endpoint

	for path, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			operation.Parameters = append(slices.Clone(item.Parameters), operation.Parameters...)

			found = append(found, endpoint{
				id: operation.OperationID, method: method, path: path, operation: operation,
				public: operation.Security != nil && len(*operation.Security) == 0,
			})
		}
	}

	order := func(endpoint endpoint) int {
		switch {
		case endpoint.id == "deleteSession":
			return 3
		case endpoint.id == "deleteBackupPolicyExemption", endpoint.id == "deleteBackupPolicySchedule":
			// Deleting a policy cascades its exemptions and schedule, so remove children first.
			return 1
		case endpoint.method == remove:
			return 2
		case endpoint.method != get:
			return 1
		default:
			return 0
		}
	}

	slices.SortFunc(found, func(first, second endpoint) int {
		return cmp.Or(cmp.Compare(order(first), order(second)), cmp.Compare(first.id, second.id))
	})

	return found
}

// estate is a workspace that holds one of everything in one application, and a second application beside it.
type estate struct {
	control *controltest.Control
	root    *controltest.Caller

	workspace generated.Workspace
	prefix    string
	near, far uuid.UUID

	// values are the path parameters and body fields, by name.
	values map[string]any

	// bodies replace the generated body of an operation, for schemas whose optional fields depend on each other.
	bodies map[string][]any

	// asked holds the paths each caller requested. The audit log repeats what somebody named without finding it.
	asked map[*controltest.Caller]string

	// secret holds the identifiers that a response to somebody without access must not contain.
	secret []string
}

func (estate *estate) hide(name string, id uuid.UUID) {
	estate.values[name] = id
	estate.secret = append(estate.secret, id.String())
}

// testSshKey returns a new Ed25519 public key line and its SHA-256 fingerprint.
func testSshKey(t *testing.T) (string, string) {
	t.Helper()

	public, _, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	key, err := ssh.NewPublicKey(ed25519.PublicKey(public))

	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), ssh.FingerprintSHA256(key)
}

func newEstate(t *testing.T) *estate {
	t.Helper()

	provider := provide(t)
	control := connect(t, provider)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	estate := &estate{
		control: control, root: root, workspace: workspace, prefix: prefix,
		values: map[string]any{"workspaceId": workspace.ID}, bodies: map[string][]any{},
		asked: map[*controltest.Caller]string{},
	}

	group := addScope(t, root, prefix, workspace.RootScopeID, "group", "hidden-group").ID
	estate.near = addScope(t, root, prefix, group, "application", "hidden-app").ID
	estate.far = addScope(t, root, prefix, workspace.RootScopeID, "application", "far").ID
	estate.secret = append(estate.secret, group.String())
	estate.hide("scopeId", estate.near)
	estate.hide("applicationId", estate.near)

	environment := addEnvironment(t, root, prefix, "live").ID
	estate.values["parentId"] = group
	estate.values["environmentId"] = environment

	estate.populate(t, environment)
	estate.enlist(t, provider)
	estate.roll(t, environment)
	estate.gather(t)

	hold := uuid.New()
	execute(t, estate.control, `INSERT INTO administrative_holds (id, workspace_id, scope_id, reason, author_kind,
		author_name, created_at, released_at, released_by_kind, released_by_name, release_reason)
		VALUES ($1, $2, $3, 'hidden hold', 'system', 'Runtime', now(), now(), 'system', 'Runtime', 'done')`,
		hold, estate.workspace.ID, estate.near)
	estate.hide("holdId", hold)
	estate.bodies["createHold"] = []any{
		object{"scopeId": estate.near, "reason": "hidden hold"},
		object{"instanceId": estate.values["instanceId"], "reason": "hidden hold"},
	}

	quota := uuid.New()
	execute(t, estate.control, `INSERT INTO quotas (id, workspace_id, scope_id, resource, limit_amount,
		author_kind, author_name) VALUES ($1, $2, $3, 'groups', 99, 'system', 'Runtime')`,
		quota, estate.workspace.ID, estate.near)
	estate.hide("quotaId", quota)

	estate.workflows(t)
	estate.backups(t, environment)
	estate.datastores(t)
	estate.migrations(t, environment)
	estate.panels(t, environment)
	estate.sources(t)
	estate.intakes(t)
	estate.labour(t)
	estate.updates(t)
	estate.branding(t)
	estate.extensions(t)
	estate.propose()

	return estate
}

// extensions adds an installed theme version so installation endpoints name a real version and accept their bodies.
func (estate *estate) extensions(t *testing.T) {
	t.Helper()

	versionID, keyID := uuid.New(), uuid.New()
	content := []byte("hidden fixture archive")
	manifest := `{"api":"v0alpha1","id":"acme/fixture","name":"Fixture","version":"1.0.0","kind":"theme",` +
		`"runtime":">=1.0.0","publisher":{"name":"Acme"},"description":"Fixture",` +
		`"theme":{"tokens":{"light":{},"dark":{}}}}`

	execute(t, estate.control, `INSERT INTO extension_packages (id, publisher, name, kind)
		VALUES ('acme/fixture', 'acme', 'fixture', 'theme')`)
	execute(t, estate.control, `INSERT INTO extension_package_versions (id, package_id, version, digest, manifest,
		size_bytes, expanded_bytes, file_count, state, author_kind, author_name)
		VALUES ($1, 'acme/fixture', '1.0.0', $2, $3::jsonb, $4, $4, 1, 'installed', 'system', 'Runtime')`,
		versionID, strings.Repeat("d", 64), manifest, len(content))
	execute(t, estate.control, `INSERT INTO extension_theme_versions (version_id, tokens_light, tokens_dark)
		VALUES ($1, '{}', '{}')`, versionID)
	execute(t, estate.control, `INSERT INTO extension_package_chunks (version_id, position, content)
		VALUES ($1, 0, $2)`, versionID, content)
	execute(t, estate.control, `INSERT INTO extension_publisher_keys (id, publisher, public_key, fingerprint,
		label, author_kind, author_name)
		VALUES ($1, 'acme', 'fixture', $2, 'Fixture', 'system', 'Runtime')`, keyID, strings.Repeat("f", 64))

	estate.values["packageId"] = "acme/fixture"
	estate.values["packageVersion"] = "1.0.0"
	estate.hide("versionId", versionID)
	estate.hide("publisherKeyId", keyID)
	estate.bodies["addExtensionPublisherKey"] = []any{object{
		"publisher": "acme", "publicKey": base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize)),
	}}
	estate.bodies["activateExtensionTheme"] = []any{object{"revision": 0}}
	estate.bodies["setExtensionState"] = []any{object{"revision": 0, "enabled": false}}

	pluginVersion, activation, approval := uuid.New(), uuid.New(), uuid.New()
	pluginManifest := `{"api":"v0alpha1","id":"acme/plugin","name":"Plugin fixture","version":"1.0.0",` +
		`"kind":"plugin","runtime":">=1.0.0","publisher":{"name":"Acme"},"description":"Plugin fixture",` +
		`"requests":{"permissions":["instance.read"]}}`

	execute(t, estate.control, `INSERT INTO extension_packages (id, publisher, name, kind)
		VALUES ('acme/plugin', 'acme', 'plugin', 'plugin')`)
	execute(t, estate.control, `INSERT INTO extension_package_versions (id, package_id, version, digest, manifest,
		size_bytes, expanded_bytes, file_count, state, author_kind, author_name)
		VALUES ($1, 'acme/plugin', '1.0.0', $2, $3::jsonb, 10, 10, 1, 'installed', 'system', 'Runtime')`,
		pluginVersion, strings.Repeat("e", 64), pluginManifest)
	execute(t, estate.control, `INSERT INTO extension_activations (id, workspace_id, scope_id, package_id,
		version_id, state, created_by_kind, created_by_name)
		VALUES ($1, $2, $3, 'acme/plugin', $4, 'pending_approval', 'system', 'Runtime')`,
		activation, estate.workspace.ID, estate.near, pluginVersion)
	execute(t, estate.control, `INSERT INTO extension_approvals (id, workspace_id, activation_id, kind, value,
		state, requested_version_id)
		VALUES ($1, $2, $3, 'permission', 'instance.read', 'pending', $4)`,
		approval, estate.workspace.ID, activation, pluginVersion)

	estate.hide("activationId", activation)
	estate.hide("approvalId", approval)
	estate.bodies["createExtensionActivation"] = []any{object{
		"packageId": "acme/plugin", "version": "1.0.0", "scopeId": estate.near,
	}}
	estate.bodies["updateExtensionActivation"] = []any{object{"revision": 999, "state": "disabled"}}
	estate.bodies["updateExtensionActivationVersion"] = []any{object{"revision": 999, "version": "1.0.0"}}
	estate.bodies["rollbackExtensionActivation"] = []any{object{"revision": 999, "version": "1.0.0"}}
	estate.bodies["retryExtensionActivation"] = []any{object{"revision": 999}}
	estate.bodies["decideExtensionApproval"] = []any{object{"revision": 999, "decision": "approve"}}
	estate.bodies["putExtensionActivationSettings"] = []any{object{"revision": 999, "values": object{}}}
	estate.bodies["createExtensionActivationRequest"] = []any{object{"operationId": "listWorkspaces"}}
}

// branding adds an uploaded image so that image paths and kinds name real values.
func (estate *estate) branding(t *testing.T) {
	t.Helper()

	content := []byte("hidden branding image")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])

	execute(t, estate.control, `INSERT INTO branding_images (kind, digest, content_type, width, height, bytes, content)
		VALUES ('logoDark', $1, 'image/png', 1, 1, $2, $3)`, digest, len(content), content)

	estate.values["kind"] = "logoDark"
	estate.values["digest"] = digest
}

// updates records a release that was refused and a finished run, which only administrators of the installation see.
func (estate *estate) updates(t *testing.T) {
	t.Helper()

	run := uuid.New()

	execute(t, estate.control, `INSERT INTO update_releases (version, channel, published_at, notes_url, refusal)
		VALUES ('9.9.9', 'stable', now(), 'https://192.0.2.1/hidden', 'hidden refusal')`)
	execute(t, estate.control, `INSERT INTO update_runs (id, state, selection, from_version, to_version, automatic,
		snapshot, windowed, batch_size, failure_limit, settle_seconds, reason, author_kind, author_name, started_at,
		finished_at) VALUES ($1, 'succeeded', 'server', '9.9.8', '9.9.9', false, 'automatic', false, 1, 1, 60,
		'hidden update', 'system', 'Runtime', now(), now())`, run)

	estate.hide("installation runId", run)
	estate.values["releaseVersion"] = "9.9.9"
}

// workflows adds a paused workflow with a failed run, and a schedule on another workflow of its own.
func (estate *estate) workflows(t *testing.T) {
	t.Helper()

	workflow, schedule, run, owner := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	execute(t, estate.control, `INSERT INTO workflows (id, workspace_id, scope_id, name, description, enabled, batch_size,
		failure_limit, author_kind, author_name) VALUES ($1, $2, $3, 'hidden-flow', '', false, 50, 1, 'system', 'Runtime')`,
		workflow, estate.workspace.ID, estate.near)
	execute(t, estate.control, `INSERT INTO workflow_steps (workflow_id, position, kind, seconds, timeout_seconds,
		retries) VALUES ($1, 0, 'wait', 60, 60, 0)`, workflow)
	execute(t, estate.control, `INSERT INTO workflow_targets (workflow_id, position, kind, target_id)
		VALUES ($1, 0, 'scope', $2)`, workflow, estate.near)
	execute(t, estate.control, `INSERT INTO workflow_runs (id, workspace_id, workflow_id, trigger, state, code, message,
		author_kind, author_name, batch_size, failure_limit, total, created_at, finished_at)
		VALUES ($1, $2, $3, 'manual', 'failed', 'step_failed', 'The workflow failed.', 'system', 'Runtime', 50, 1, 0,
			now(), now())`, run, estate.workspace.ID, workflow)
	execute(t, estate.control, `INSERT INTO workflows (id, workspace_id, scope_id, name, description, enabled, batch_size,
		failure_limit, author_kind, author_name) VALUES ($1, $2, $3, 'schedule-owner', '', true, 50, 1, 'system',
		'Runtime')`, owner, estate.workspace.ID, estate.near)
	execute(t, estate.control, `INSERT INTO workflow_schedules (id, workspace_id, workflow_id, cron, time_zone, enabled,
		missed_run, overlap, next_run_at, author_kind, author_name)
		VALUES ($1, $2, $3, '0 3 * * *', 'UTC', true, 'skip', 'skip', now() + interval '1 day', 'system', 'Runtime')`,
		schedule, estate.workspace.ID, owner)

	estate.hide("workflowId", workflow)
	estate.hide("runId", run)
	estate.hide("scheduleId", schedule)

	steps := []object{{"kind": "wait", "seconds": 1, "timeoutSeconds": 60}}
	targets := []object{{"kind": "scope", "id": estate.far}}

	estate.bodies["createWorkflow"] = []any{object{
		"scopeId": estate.far, "name": "created-flow", "steps": steps, "targets": targets,
	}}
	estate.bodies["updateWorkflow"] = []any{object{
		"name": "updated-flow", "steps": steps, "targets": targets,
	}}
	estate.bodies["createWorkflowSchedule"] = []any{object{"cron": "0 3 * * *", "timeZone": "UTC"}}
	estate.bodies["updateWorkflowSchedule"] = []any{object{"cron": "0 4 * * *", "timeZone": "UTC"}}
}

// backups adds a policy with an exemption, an available backup, a restore, and a failed batch in the first application.
func (estate *estate) backups(t *testing.T, environment uuid.UUID) {
	t.Helper()

	policy, exemption, backup, restore, batch := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	schedule := uuid.New()
	instance := estate.values["instanceId"].(uuid.UUID)
	author := uuid.New()
	digest := strings.Repeat("c", 64)

	execute(t, estate.control, `INSERT INTO backup_policies (id, workspace_id, scope_id, name, enabled,
		retention_days, retention_count, exclude, protect, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, 'hidden-policy', false, 30, 10, '{}', false, 'system', $4, 'Runtime')`,
		policy, estate.workspace.ID, estate.near, author)
	execute(t, estate.control, `INSERT INTO backup_schedules (id, workspace_id, policy_id, cron, time_zone,
		enabled, missed_run, overlap, next_run_at, author_kind, author_id, author_name)
		VALUES ($1, $2, $3, '0 3 * * *', 'UTC', true, 'skip', 'skip', now() + interval '1 day',
			'system', $4, 'Runtime')`, schedule, estate.workspace.ID, policy, author)
	execute(t, estate.control, `INSERT INTO backup_policy_exemptions (id, workspace_id, policy_id, instance_id, reason,
		author_kind, author_id, author_name)
		VALUES ($1, $2, $3, $4, 'hidden reason', 'system', $5, 'Runtime')`,
		exemption, estate.workspace.ID, policy, instance, author)
	execute(t, estate.control, `INSERT INTO backups (id, workspace_id, instance_id, application_id, environment_id,
		policy_id, source, owner, label, protected, state, running, archive_digest, archive_size, archive_profile,
		archive_key, manifest_digest, manifest_size, manifest_profile, manifest_key, author_kind, author_id,
		author_name, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'manual', 'runtime', 'hidden backup', false, 'available', false,
			$7, 128, 'backups', 'hidden/archive', $7, 64, 'backups', 'hidden/manifest', 'system', $8, 'Runtime', now())`,
		backup, estate.workspace.ID, instance, estate.near, environment, policy, digest, author)
	execute(t, estate.control, `INSERT INTO backup_restores (id, workspace_id, backup_id, instance_id, application_id,
		environment_id, state, code, running, author_kind, author_id, author_name, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'failed', 'restore_failed', false, 'system', $7, 'Runtime', now())`,
		restore, estate.workspace.ID, backup, instance, estate.near, environment, author)
	execute(t, estate.control, `INSERT INTO backup_batches (id, workspace_id, action, backup_id, state, all_or_nothing,
		author_kind, author_id, author_name, finished_at)
		VALUES ($1, $2, 'backup', $3, 'failed', false, 'system', $4, 'Runtime', now())`,
		batch, estate.workspace.ID, backup, author)
	execute(t, estate.control, `INSERT INTO backup_batch_items (batch_id, instance_id, workspace_id, position,
		application_id, environment_id, state, code, message, backup_id)
		VALUES ($1, $2, $3, 0, $4, $5, 'failed', 'digest_mismatch', 'hidden failure', $6)`,
		batch, instance, estate.workspace.ID, estate.near, environment, backup)

	estate.hide("backupPolicyId", policy)
	estate.hide("exemptionId", exemption)
	estate.hide("backupId", backup)
	estate.hide("restoreId", restore)
	estate.hide("batchId", batch)

	policyBody := object{
		"name": "created backup policy", "enabled": false, "retentionDays": 30, "retentionCount": 10,
		"exclude": []string{}, "protect": false, "scopeId": estate.near,
	}
	estate.bodies["createBackupPolicy"] = []any{policyBody}
	estate.bodies["putBackupPolicySchedule"] = []any{object{"cron": "0 3 * * *", "timeZone": "UTC"}}
	estate.bodies["setRecoverySettings"] = []any{object{
		"revision": 0, "mode": "disabled", "schedule": "0 3 * * 0", "timeZone": "UTC", "keep": 3, "overdueHours": 192,
	}}
	estate.bodies["updateBackupPolicy"] = []any{object{
		"name": "updated backup policy", "enabled": false, "retentionDays": 30, "retentionCount": 10,
		"exclude": []string{}, "protect": false, "scopeId": estate.near,
	}}
	estate.bodies["previewBackupPolicy"] = []any{object{
		"name": "preview backup policy", "enabled": false, "retentionDays": 30, "retentionCount": 10,
		"exclude": []string{}, "protect": false, "scopeId": estate.near,
	}}
	estate.bodies["undoRestore"] = []any{object{"reason": "wrong backup"}}
	estate.bodies["createBackup"] = []any{object{"instanceId": instance}}
	estate.bodies["createBackupBatch"] = []any{object{"action": "backup", "instanceIds": []uuid.UUID{instance}}}
	estate.bodies["putBackupPolicySchedule"] = []any{object{
		"cron": "0 3 * * *", "timeZone": "UTC", "enabled": true, "missedRun": "skip", "overlap": "skip",
	}}
	estate.bodies["importBackup"] = []any{object{
		"instanceId": instance, "panel": "pterodactyl", "panelBackupId": uuid.New(), "serverId": uuid.New(),
		"name": "hidden import", "size": 0, "completedAt": "2026-01-01T00:00:00Z", "profile": "stolen",
		"key": "stolen/archive.tar.gz",
	}}
}

// datastores adds a datastore with an output and a binding in the first application.
func (estate *estate) datastores(t *testing.T) {
	t.Helper()

	datastore, binding := uuid.New(), uuid.New()
	author := uuid.New()

	execute(t, estate.control, `INSERT INTO datastores (id, workspace_id, scope_id, owner_id, owner_name, name,
		description, engine, endpoint_host, endpoint_port, endpoint_database, driver)
		VALUES ($1, $2, $3, $4, 'Runtime', 'hidden-db', 'hidden datastore', 'postgres', 'hidden.internal', 5432,
			'hidden', 'external')`,
		datastore, estate.workspace.ID, estate.near, author)
	execute(t, estate.control, `INSERT INTO datastore_scopes (workspace_id, datastore_id, scope_id)
		VALUES ($1, $2, $3)`, estate.workspace.ID, datastore, estate.near)
	execute(t, estate.control, `INSERT INTO datastore_outputs (workspace_id, datastore_id, name, description,
		secret, latest_version, value) VALUES ($1, $2, 'host', 'hidden output', false, 1, 'hidden-db.internal')`,
		estate.workspace.ID, datastore)
	execute(t, estate.control, `INSERT INTO datastore_bindings (id, workspace_id, datastore_id, scope_id)
		VALUES ($1, $2, $3, $4)`, binding, estate.workspace.ID, datastore, estate.near)
	execute(t, estate.control, `INSERT INTO datastore_binding_items (workspace_id, binding_id, datastore_id,
		output_name, kind, path, source, pinned_version, literal)
		VALUES ($1, $2, $3, 'host', 'variable', 'db.host', 'literal', 1, 'hidden-db.internal')`,
		estate.workspace.ID, binding, datastore)

	estate.hide("datastoreId", datastore)
	estate.hide("bindingId", binding)
	estate.values["outputName"] = "host"

	estate.bodies["createDatastore"] = []any{object{
		"scopeId": estate.near, "name": "created-datastore", "description": "created datastore", "engine": "postgres",
		"endpoint": object{"host": "db.internal.example", "port": 5432, "database": "app"}, "driver": "external",
	}}
	estate.bodies["updateDatastore"] = []any{object{"name": "updated-datastore"}}
	estate.bodies["createDatastoreBinding"] = []any{object{
		"scopeId": estate.near, "items": []any{object{"output": "host", "kind": "variable", "path": "db.host"}},
	}}
	estate.bodies["updateDatastoreBinding"] = []any{object{
		"items": []any{object{"output": "host", "kind": "variable", "path": "db.host"}},
	}}
	estate.bodies["createDatastoreOperation"] = []any{object{
		"action": "create", "database": "app", "account": "app",
	}}
}

// migrations adds a failed relocation record in the first application.
func (estate *estate) migrations(t *testing.T, environment uuid.UUID) {
	t.Helper()

	migration := uuid.New()
	instance := estate.values["instanceId"].(uuid.UUID)
	agent := estate.values["agentId"].(uuid.UUID)

	execute(t, estate.control, `INSERT INTO instance_migrations (id, workspace_id, kind, state, instance_id,
		target_instance_id, source_agent_id, source_placement, target_agent_id, source_scope_id, source_environment_id,
		source_running, target_running, code, message, author_kind, author_name, switched_at, finished_at)
		VALUES ($1, $2, 'relocate', 'failed', $3, $3, $4, 1, $4, $5, $6, false, false, 'migration_failed',
			'hidden failure', 'system', 'Runtime', now(), now())`,
		migration, estate.workspace.ID, instance, agent, estate.near, environment)

	execute(t, estate.control, `INSERT INTO moved_data (id, workspace_id, instance_id, agent_id, placement,
		files, volumes, files_bytes, measured_at, reported_at, accepted_at)
		VALUES ($1, $2, $3, $4, 99, true, '[]'::jsonb, 0, now(), now(), now())`,
		uuid.New(), estate.workspace.ID, instance, agent)

	estate.hide("migrationId", migration)
	estate.values["placement"] = 99
	estate.bodies["createInstanceMigration"] = []any{object{
		"kind": "clone", "instanceId": instance, "targetAgentId": uuid.New(),
	}}
}

// intakes adds a cancelled import of data from the machine of the first application's instance. Its path parameter has the
// name that asset imports use, so both records share one ID.
func (estate *estate) intakes(t *testing.T) {
	t.Helper()

	execute(t, estate.control, `INSERT INTO data_imports (id, workspace_id, instance_id, agent_id, placement, path, state,
		author_kind, author_name, created_at, updated_at, finished_at)
		VALUES ($1, $2, $3, $4, 1, '/hidden/source', 'cancelled', 'system', 'Runtime', now(), now(), now())`,
		estate.values["importId"], estate.workspace.ID, estate.values["instanceId"], estate.values["agentId"])
}

// labour adds a file job that waits for its agent, in the first application's instance.
func (estate *estate) labour(t *testing.T) {
	t.Helper()

	job := uuid.New()
	execute(t, estate.control, `INSERT INTO file_jobs (id, workspace_id, instance_id, application_id, environment_id,
		agent_id, placement, action, paths, author_kind, author_id, author_name, author, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, 1, 'delete', '{hidden/folder}', 'system', $7, 'Runtime', '{}',
			now() + interval '1 day')`, job, estate.workspace.ID, estate.values["instanceId"], estate.near,
		estate.values["environmentId"], estate.values["agentId"], uuid.New())
	estate.hide("fileJobId", job)
	estate.bodies["startFileJob"] = []any{object{"action": "delete", "paths": []string{"hidden/folder"}}}
}

// panels adds a panel connection and a completed dry-run import for the import endpoints.
func (estate *estate) panels(t *testing.T, environment uuid.UUID) {
	t.Helper()

	connection := create[generated.PanelConnection](t, estate.root, estate.prefix+"/panel-connections", object{
		"name": "panel-gateway", "product": "pterodactyl", "address": "http://127.0.0.1:1",
		"applicationKey": "application-key-for-tests", "clientKey": "client-key-for-tests",
	}).ID
	imported, item := uuid.New(), uuid.New()

	execute(t, estate.control, `INSERT INTO panel_imports (id, workspace_id, connection_id, scope_id, environment_id,
		provider, dry_run, state, author_kind, author_id, author_name, finished_at)
		SELECT $1, $2, $3, $4, $5, 'docker', true, 'succeeded', 'user', u.id, 'Root', now()
		FROM users u WHERE u.email = 'root@example.com'`, imported, estate.workspace.ID, connection, estate.near, environment)
	execute(t, estate.control, `INSERT INTO panel_import_items (id, workspace_id, import_id, kind, source_id,
		source_name, action, status, target_kind, message, details)
		VALUES ($1, $2, $3, 'capability', 'hidden-capability', 'hidden-source', 'unsupported', 'unsupported', '',
			'hidden import item', '{}')`, item, estate.workspace.ID, imported)

	estate.hide("connectionId", connection)
	estate.hide("panelImportId", imported)
	estate.bodies["createPanelConnection"] = []any{object{
		"name": "panel-new", "product": "pterodactyl", "address": "http://127.0.0.1:1",
		"applicationKey": "application-key-for-tests", "clientKey": "client-key-for-tests",
	}}
	estate.bodies["updatePanelConnection"] = []any{object{"name": "panel-renamed", "clientKey": ""}}
	estate.bodies["createPanelImport"] = []any{object{
		"connectionId": connection, "scopeId": estate.near, "environmentId": environment, "dryRun": true,
	}}
}

// populate adds configuration, a secret, assets, and governance.
func (estate *estate) populate(t *testing.T, environment uuid.UUID) {
	t.Helper()

	root, prefix := estate.root, estate.prefix
	draft := create[generated.Draft](t, root, prefix+"/drafts", object{"title": "First"})
	change := object{"scopeId": estate.near, "kind": "file", "path": "hidden.txt", "file": object{"text": "hidden text"}}

	succeed(t, root, 200, put, prefix+"/drafts/"+draft.ID.String()+"/changes", change)
	succeed(t, root, 200, put, prefix+"/drafts/"+draft.ID.String()+"/changes", object{
		"scopeId": estate.near, "kind": "variable", "path": "hidden.variable", "variable": object{"literal": "hidden"},
	})
	succeed(t, root, 200, put, prefix+"/drafts/"+draft.ID.String()+"/changes", object{
		"scopeId": estate.near, "kind": "workload", "path": "workload", "workload": object{"image": "app:1"},
	})
	succeed(t, root, 201, post, prefix+"/drafts/"+draft.ID.String()+"/publish", object{})

	entries := read[generated.EntryPage](t, root, prefix+"/scopes/"+estate.near.String()+"/entries")

	estate.hide("entryId", entries.Items[0].ID)
	estate.values["number"] = 1

	for _, operation := range []string{"convertVariables", "previewVariableConversion"} {
		for _, target := range []string{"secret", "plaintext"} {
			body := object{"to": target, "entryIds": []uuid.UUID{entries.Items[1].ID}}
			estate.bodies[operation] = append(estate.bodies[operation], body)
		}
	}

	estate.values["path"] = "hidden.txt"
	estate.values["profileName"] = "assets"

	draft = create[generated.Draft](t, root, prefix+"/drafts", object{"title": "hidden draft"})
	change["file"] = object{"text": "hidden change"}
	change["path"] = "hidden-other.txt"
	added := controltest.Expect[generated.Change](
		t, root, 200, put, prefix+"/drafts/"+draft.ID.String()+"/changes", change,
	)

	estate.hide("draftId", draft.ID)
	estate.hide("changeId", added.ID)
	estate.bodies["putChange"] = []any{object{
		"scopeId": estate.near, "kind": "file", "path": "stolen.txt", "file": object{"text": "stolen"},
	}}

	estate.bodies["revertRevision"] = []any{
		object{"mode": "undo"}, object{"mode": "restore"}, object{"mode": "restore", "scopeId": estate.near},
	}

	for _, operation := range []string{"decideChangeCredentials", "allowAssetCredentials"} {
		estate.bodies[operation] = []any{object{}, object{"all": "allow"}, object{"all": "extract"}}
	}

	secret := create[generated.Secret](t, root, prefix+"/secrets", object{
		"scopeId": estate.near, "name": "hidden-secret", "value": "hidden-secret-value",
	})

	estate.hide("secretId", secret.ID)
	estate.values["version"] = 1

	content := []byte("hidden asset")
	digest := sha256.Sum256(content)
	request := object{
		"scopeId": estate.near, "name": "hidden.jar", "digest": hex.EncodeToString(digest[:]), "size": len(content),
	}
	upload := create[generated.Upload](t, root, prefix+"/uploads", request)
	location := prefix + "/uploads/" + upload.ID.String()

	if response := estate.send(t, root, put, location+"/content?offset=0", content); response.Status != 200 {
		t.Fatalf("upload: %d %s", response.Status, response.Body)
	}

	stored := controltest.Expect[generated.AssetVersion](t, root, 201, post, location+"/complete", nil)

	request["name"] = "hidden-second.jar"
	request["digest"] = strings.Repeat("a", 64)
	pending := create[generated.Upload](t, root, prefix+"/uploads", request)

	request["name"] = "hidden-third.jar"
	moving := create[generated.Upload](t, root, prefix+"/uploads", request)

	estate.hide("assetId", stored.AssetID)
	estate.hide("uploadId", pending.ID)
	estate.hide("transferId", moving.ID)

	imported := uuid.New()

	// The claim keeps every server from working on it, so it stays as it is and can still be cancelled.
	execute(t, estate.control, `WITH added AS (
			INSERT INTO asset_imports (id, workspace_id, profile, commit_id, trial, fingerprint, scopes, author_kind,
				author_id, author_name, claimed_until, expires_at)
			SELECT $1, s.workspace_id, 'hidden-profile', repeat('a', 40), false, 'hidden', ARRAY[s.id], 'user', u.id,
				'root', now() + interval '1 hour', now() + interval '1 day'
			FROM scopes s CROSS JOIN users u WHERE s.id = $2 AND u.administrator
			RETURNING id, workspace_id
		)
		INSERT INTO asset_import_entries (import_id, position, workspace_id, scope_id, path, name, md5)
		SELECT id, 1, workspace_id, $2, 'hidden/world.zip', 'hidden-world.zip', repeat('a', 32) FROM added`,
		imported, estate.near)

	estate.hide("importId", imported)
	estate.bodies["createAssetImport"] = []any{object{
		"profile": "stolen", "commit": strings.Repeat("b", 40),
		"pointers": []object{{"scopeId": estate.near, "path": "stolen.zip", "md5": strings.Repeat("b", 32)}},
	}}

	outline := object{"workload": object{"image": "example/hidden:1"}}
	designed := create[generated.Template](t, root, prefix+"/templates", object{
		"scopeId": estate.near, "name": "hidden-template", "definition": outline,
	})

	estate.hide("templateId", designed.ID)
	estate.bodies["beginFileTransfer"] = []any{
		object{"direction": "download", "path": "hidden.txt"},
		object{"direction": "upload", "path": "hidden.txt", "size": 1},
	}
	estate.bodies["createTemplate"] = []any{object{"scopeId": estate.near, "name": "stolen", "definition": outline}}
	estate.bodies["importTemplate"] = []any{object{"scopeId": estate.near, "content": "{}"}}
	estate.bodies["createTemplateVersion"] = []any{object{"definition": outline}}
	estate.bodies["applyTemplate"] = []any{object{"scopeId": estate.near, "templateId": designed.ID}}

	// This policy covers only the first application, so its publications need an approval.
	policy := create[generated.Policy](t, root, prefix+"/policies", object{
		"kind": "publication", "scopeId": estate.near,
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})
	proposal := create[generated.Proposal](t, root, prefix+"/proposals", object{
		"draftId": draft.ID, "reason": "hidden reason",
	})

	estate.hide("policyId", policy.ID)
	estate.hide("proposalId", proposal.ID)
}

// enlist adds people, access, and everything that belongs to the installation.
func (estate *estate) enlist(t *testing.T, provider *issuer) {
	t.Helper()

	root, prefix := estate.root, estate.prefix
	_, victim := addMember(t, estate.control, root, prefix, "hidden-ada")
	granted := create[generated.Grant](t, root, prefix+"/grants", grant(victim, "user", "viewer", estate.near, nil))
	role := create[generated.RoleDefinition](t, root, prefix+"/roles", object{
		"name": "Hidden role", "permissions": []string{"config.read"},
	})
	token := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "hidden-token"}).Token
	registered, _ := register(t, root, provider, false)
	mapping := create[generated.GroupMapping](t, root, prefix+"/group-mappings", object{
		"providerId": registered.ID, "group": "hidden-staff", "role": "viewer", "scopeId": estate.near,
	})

	estate.hide("userId", victim)
	estate.hide("subjectId", victim)
	estate.hide("grantId", granted.ID)
	estate.hide("mappingId", mapping.ID)
	estate.hide("tokenId", token.ID)
	estate.hide("providerId", registered.ID)
	estate.values["roleId"] = role.ID

	factor := create[generated.SecondFactorSetup](t, root, "/me/second-factors", object{
		"kind": "totp", "name": "hidden phone",
	})
	identity := uuid.New()

	execute(t, estate.control, `INSERT INTO identities (id, user_id, provider_id, subject, email)
		SELECT $1, id, $2, 'hidden-subject', 'hidden@example.com' FROM users WHERE administrator`, identity, registered.ID)

	estate.hide("factorId", factor.ID)
	estate.hide("identityId", identity)

	fixtureKey, fixtureFingerprint := testSshKey(t)
	keyID := uuid.New()

	execute(t, estate.control, `INSERT INTO ssh_keys (id, user_id, name, algorithm, fingerprint, public_key)
		SELECT $1, id, 'fixture key', 'ssh-ed25519', $2, $3 FROM users WHERE administrator`,
		keyID, fixtureFingerprint, fixtureKey)

	estate.hide("sshKeyId", keyID)

	bodyKey, _ := testSshKey(t)
	estate.bodies["createSshKey"] = []any{object{"name": "fixture key", "publicKey": bodyKey}}

	// A public address is required, and nothing is sent to it while the destination is disabled.
	destination := object{"name": "hidden-archive", "url": "https://1.1.1.1/audit", "enabled": false}
	local := create[generated.Destination](t, root, prefix+"/audit/destinations", destination)
	global := create[generated.Destination](t, root, "/audit/destinations", destination)

	// An endpoint has no access key, so the generated body would be refused for everyone.
	estate.bodies["updateDestination"] = []any{object{"name": "renamed-archive"}}
	estate.bodies["updateInstallationDestination"] = []any{object{"name": "renamed-archive"}}
	estate.hide("destinationId", local.ID)
	estate.hide("installation destinationId", global.ID)

	webhook := create[generated.WebhookSecret](t, root, prefix+"/webhooks", object{
		"name": "hidden-hook", "url": "https://1.1.1.1/hook", "enabled": false,
	}).Webhook
	sent := uuid.New()

	execute(t, estate.control, `INSERT INTO webhook_deliveries (id, webhook_id, event_id, message, expires_at)
		SELECT $1, id, '1-1', json_build_object('id', '1-1', 'type', 'draft.created', 'at', now(), 'workspaceId',
			workspace_id)::text, now() FROM webhooks WHERE id = $2`, sent, webhook.ID)

	estate.hide("webhookId", webhook.ID)
	estate.hide("deliveryId", sent)

	// The mirror is disabled, so nothing is sent to the public address that it needs.
	mirror := create[generated.Mirror](t, root, prefix+"/mirror", object{
		"url": "https://1.1.1.1/hidden.git", "credential": object{"kind": "token", "token": "hidden-token"},
	})
	recovery := uuid.New()

	execute(t, estate.control, `INSERT INTO mirror_recoveries (id, workspace_id, url, branch, dry_run, state, author_kind,
			author_id, author_name)
		SELECT $1, workspace_id, url, branch, false, 'waiting', author_kind, author_id, author_name
		FROM mirrors WHERE id = $2`, recovery, mirror.ID)

	estate.hide("mirrorId", mirror.ID)
	estate.hide("recoveryId", recovery)
	estate.bodies["createMirror"] = []any{object{
		"url": "https://1.1.1.1/stolen.git", "credential": object{"kind": "token", "token": "stolen-token"},
	}}
	estate.bodies["updateMirror"] = []any{object{"enabled": true}}
	estate.bodies["scanMirrorHost"] = []any{object{"url": "ssh://git@1.1.1.1/stolen.git"}}
	estate.bodies["acceptMirrorDivergence"] = []any{object{"commit": strings.Repeat("a", 40)}}

	keys := read[generated.MasterKeyList](t, root, "/master-keys")

	estate.values["keyId"] = keys.Items[0].KeyID
}

// propose lists a proposal for every action, each about something hidden.
func (estate *estate) propose() {
	settings := object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false}
	granted := grant(estate.values["userId"].(uuid.UUID), "user", "developer", estate.near, nil)
	mapped := object{
		"providerId": estate.values["providerId"], "group": "stolen", "role": "viewer", "scopeId": estate.near,
	}

	estate.bodies["createProposal"] = []any{object{"reason": "Because", "draftId": estate.values["draftId"]}}

	for _, change := range []object{
		{"action": "policy.create", "policy": object{
			"kind": "deployment", "scopeId": estate.near, "settings": settings,
		}},
		{"action": "policy.update", "resourceId": estate.values["policyId"], "update": object{
			"version": 1, "settings": settings,
		}},
		{"action": "policy.delete", "resourceId": estate.values["policyId"]},
		{"action": "grant.create", "grant": granted},
		{"action": "grant.delete", "resourceId": estate.values["grantId"]},
		{"action": "member.delete", "resourceId": estate.values["userId"]},
		{"action": "scope.move", "resourceId": estate.near, "parentId": estate.workspace.RootScopeID},
		{"action": "scope.archive", "resourceId": estate.near, "archival": object{"retireInstances": true}},
		{"action": "scope.restore", "resourceId": estate.near, "restoration": object{}},
		{"action": "scope.delete", "resourceId": estate.near, "confirmation": "hidden-group/hidden-app"},
		{"action": "retention.update", "retention": object{"days": 30}},
		{"action": "content_retention.update", "contentRetention": object{"graceDays": 3}},
		{"action": "destination.update", "resourceId": estate.values["destinationId"], "enabled": false},
		{"action": "destination.delete", "resourceId": estate.values["destinationId"]},
		{"action": "webhook.update", "resourceId": estate.values["webhookId"], "webhook": object{"enabled": false}},
		{"action": "webhook.delete", "resourceId": estate.values["webhookId"]},
		{"action": "mirror.update", "resourceId": estate.values["mirrorId"], "mirror": object{"enabled": true}},
		{"action": "mirror.delete", "resourceId": estate.values["mirrorId"]},
		{"action": "role.update", "resourceId": estate.values["roleId"], "role": object{"version": 1, "name": "stolen"}},
		{"action": "group_mapping.create", "mapping": mapped},
		{"action": "group_mapping.delete", "resourceId": estate.values["mappingId"]},
		{"action": "instance_grant.create", "instanceGrant": estate.bodies["createInstanceGrant"][0]},
		{"action": "grant.update", "resourceId": estate.values["grantId"], "grantUpdate": object{"included": "approval"}},
		{"action": "group.update", "resourceId": estate.values["groupId"], "group": estate.bodies["updateGroupContents"][0]},
		{"action": "instance_grant.delete", "resourceId": estate.values["instanceGrantId"]},
		{"action": "instance_access.approve", "approval": object{"items": []object{{
			"requestId": estate.values["requestId"], "instanceIds": []any{estate.values["instanceId"]},
		}}}},
	} {
		estate.bodies["createProposal"] = append(
			estate.bodies["createProposal"], object{"reason": "Because", "change": change},
		)
	}
}

// roll enrols an agent and requests a rollout, which leaves an instance and a queued operation.
func (estate *estate) roll(t *testing.T, environment uuid.UUID) {
	t.Helper()

	root, prefix := estate.root, estate.prefix
	enrolment := create[generated.EnrolmentCreated](t, root, prefix+"/enrolments", object{"name": "hidden-agent"})
	value, digest := credential.Generate(credential.PrefixAgent)

	estate.report(t, "", protocol.PathEnrol, protocol.Enrolment{
		Token: enrolment.Token, Credential: hex.EncodeToString(digest),
	})
	estate.report(t, value, protocol.PathReports, protocol.Report{
		Sequence: 1, Capacity: release.Resources{MemoryBytes: 1 << 30},
		Providers: []protocol.Provider{{Name: "docker", Available: true, Capabilities: []protocol.Capability{
			protocol.CapabilityFiles, protocol.CapabilityLifecycle, protocol.CapabilityReadiness,
			protocol.CapabilityResources, protocol.CapabilityPorts,
		}}},
	})

	target := fmt.Sprintf("%s/applications/%s/targets/%s", prefix, estate.near, environment)

	succeed(t, root, 200, put, target, object{"replicas": 1, "provider": "docker"})

	built := create[generated.Release](t, root, prefix+"/releases", object{
		"applicationId": estate.near, "environmentId": environment,
	})
	deployment := create[generated.Deployment](t, root, prefix+"/deployments", object{"releaseId": built.ID})

	estate.hide("releaseId", built.ID)
	estate.hide("deploymentId", deployment.ID)
	estate.values["revision"] = 1

	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		operations := read[generated.OperationPage](t, root, prefix+"/operations").Items

		if len(operations) != 0 {
			estate.hide("operationId", operations[0].ID)

			break
		}

		if time.Now().After(deadline) {
			t.Fatal("no operation was queued")
		}
	}

	instance := read[generated.InstancePage](t, root, prefix+"/instances").Items[0].ID

	estate.hide("instanceId", instance)
	estate.hide("instanceIds", instance)
	estate.hide("agentId", read[generated.AgentPage](t, root, prefix+"/agents").Items[0].ID)

	estate.observe(t, value, built.ID, instance)

	var placement int64

	err := estate.control.Pool.QueryRow(t.Context(), "SELECT placement FROM instances WHERE id = $1", instance).
		Scan(&placement)

	if err != nil {
		t.Fatal(err)
	}

	live := []byte("hidden note")

	estate.report(t, value, protocol.PathInventories, protocol.Inventory{
		InstanceID: instance.String(), Placement: placement, ReleaseID: built.ID.String(), At: time.Now(), Complete: true,
		Candidates: []protocol.Candidate{{
			Path: "hidden-note.txt", Digest: release.HashContent(live), Size: int64(len(live)), Modified: time.Now(),
			Content: live,
		}},
	})

	discovered := read[generated.DiscoveredFilePage](t, root, prefix+"/discovery/files").Items[0].ID

	estate.hide("fileId", discovered)
	estate.hide("fileIds", discovered)

	execute(t, estate.control, `INSERT INTO instance_crashes (instance_id, id, at, exit_code, memory_exhausted, restarted,
		output) VALUES ($1, 'hidden-crash', now(), 1, false, true, 'hidden output')`, instance)

	execute(t, estate.control, `WITH declared AS (
			INSERT INTO release_metrics (release_id, name, unit, kind, interval_seconds)
			SELECT desired_release_id, 'hidden_metric', 'hidden-unit', 'gauge', 30 FROM instances WHERE id = $1
		)
		INSERT INTO instance_metrics (instance_id, name, agent_id, unit, kind, value, measured_at, checked_at)
		SELECT id, 'hidden_metric', agent_id, 'hidden-unit', 'gauge', 1, now(), now() FROM instances WHERE id = $1`, instance)

	estate.values["metricName"] = "hidden_metric"

	// It stays removed, so that deleting its data is what the endpoint would do for a caller it accepts.
	execute(t, estate.control, `WITH gone AS (
			INSERT INTO instances (id, workspace_id, application_id, environment_id, name, ordinal, provider, agent_id,
				placement, desired_removed, removed_at)
			SELECT gen_random_uuid(), workspace_id, application_id, environment_id, 'hidden-gone', 99, provider, agent_id,
				1, true, now()
			FROM instances WHERE id = $1 RETURNING id, workspace_id, agent_id
		)
		INSERT INTO retained_data (instance_id, workspace_id, agent_id, volumes, files, reported_at)
		SELECT id, workspace_id, agent_id, '[{"name": "hidden-world"}]', false, now() FROM gone`, instance)

	var gone uuid.UUID

	if err := estate.control.Pool.QueryRow(t.Context(), "SELECT instance_id FROM retained_data").Scan(&gone); err != nil {
		t.Fatal(err)
	}

	estate.hide("sourceInstanceId", gone)
	estate.values["volume"] = "world"

	// A request names its host and the response repeats it, so only the account is marked as hidden.
	succeed(t, root, 200, put, prefix+"/registries/registry.example.com", object{
		"username": "hidden-robot", "password": "hidden-password",
	})

	estate.values["host"] = "registry.example.com"

	pending := create[generated.EnrolmentCreated](t, root, prefix+"/enrolments", object{"name": "hidden-next"})

	estate.hide("enrolmentId", pending.Enrolment.ID)
}

// observe reports that somebody edited a live file of the instance.
func (estate *estate) observe(t *testing.T, token string, released uuid.UUID, instance uuid.UUID) {
	t.Helper()

	var placement int64

	statement := "SELECT placement FROM instances WHERE id = $1"

	if err := estate.control.Pool.QueryRow(t.Context(), statement, instance).Scan(&placement); err != nil {
		t.Fatal(err)
	}

	content := []byte("hidden live text")

	estate.report(t, token, protocol.PathObservations, protocol.ObservationBatch{
		PolicyVersion: 1, Observations: []protocol.Observation{{
			InstanceID: instance.String(), ReleaseID: released.String(), Placement: placement, Managed: 1, At: time.Now(),
			Changes: []protocol.Change{{
				Path: "hidden.txt", Digest: release.HashContent(content), Form: protocol.FormContent, Content: content,
				Size: int64(len(content)), Count: 1, First: time.Now(), Latest: time.Now(),
			}},
		}},
	})

	changes := read[generated.LoopChangePage](t, estate.root, estate.prefix+"/loop/changes").Items

	estate.hide("loopChangeId", changes[0].ID)
	estate.hide("changeIds", changes[0].ID)
}

// gather includes the instance in a group within another, with a grant, somebody who waits for approval, and a command.
func (estate *estate) gather(t *testing.T) {
	t.Helper()

	root, prefix := estate.root, estate.prefix
	instances := []any{estate.values["instanceId"]}
	inner := addScope(t, root, prefix, estate.workspace.RootScopeID, "group", "hidden-inner").ID
	outer := addScope(t, root, prefix, estate.workspace.RootScopeID, "group", "hidden-outer").ID
	contents := func(group uuid.UUID) string { return prefix + "/scopes/" + group.String() + "/contents" }

	succeed(t, root, 200, patch, contents(outer), object{
		"version": 1, "includeScopes": []object{{"scopeId": inner}}, "rule": object{"labels": object{"tier": "hidden-tier"}},
	})

	subject := estate.values["subjectId"]
	granted := object{"subjectKind": "user", "subjectId": subject, "role": "operator", "scopeId": outer}
	grant := create[generated.Grant](t, root, prefix+"/grants", granted)

	succeed(t, root, 200, patch, contents(inner), object{"version": 1, "includeInstanceIds": instances})

	single := object{"subjectKind": "user", "subjectId": subject, "role": "viewer", "instanceId": instances[0]}
	shared := create[generated.InstanceGrant](t, root, prefix+"/instance-grants", single)
	waiting := read[generated.InstanceAccessRequestPage](t, root, prefix+"/instance-access-requests").Items
	selection := object{"scopeIds": []uuid.UUID{outer}}
	confirmed := controltest.Expect[generated.BulkPreview](
		t, root, 200, post, prefix+"/bulk-operations/preview", object{"selection": selection},
	)
	command := object{"action": "restart", "selection": selection, "digest": confirmed.Digest}
	bulk := create[generated.BulkOperation](t, root, prefix+"/bulk-operations", command)

	estate.hide("groupId", outer)
	estate.hide("inner group", inner)
	estate.hide("group grant", grant.ID)
	estate.hide("instanceGrantId", shared.ID)
	estate.hide("requestId", waiting[0].ID)
	estate.hide("bulkId", bulk.ID)

	stolen := maps.Clone(single)
	stolen["role"] = "operator"
	estate.bodies["createInstanceGrant"] = []any{stolen}
	estate.bodies["updateGroupContents"] = []any{
		object{"version": 2, "includeInstanceIds": instances}, object{"version": 2, "removeScopeIds": []uuid.UUID{inner}},
	}
	estate.bodies["previewGroupContents"] = estate.bodies["updateGroupContents"]
	estate.bodies["createBulkOperation"] = []any{command}
	estate.bodies["previewBulkOperation"] = []any{object{"selection": selection}, object{"selection": object{
		"instanceIds": instances,
	}}}

	choice := object{"items": []object{{"requestId": waiting[0].ID}}}
	estate.bodies["approveInstanceAccess"] = []any{choice}
	estate.bodies["rejectInstanceAccess"] = []any{choice}

	bulkChanges := object{"add": []object{{
		"subjects": []object{{"kind": "user", "id": estate.values["subjectId"]}},
		"targets":  []object{{"scopeId": estate.near}},
		"role":     "viewer",
	}}}
	estate.bodies["previewAccessBulk"] = []any{object{"changes": bulkChanges}}
	estate.bodies["applyAccessBulk"] = []any{object{"changes": bulkChanges, "digest": "stale"}}
}

func (estate *estate) report(t *testing.T, token string, path string, body any) {
	t.Helper()

	encoded, _ := json.Marshal(body)
	request, _ := http.NewRequestWithContext(t.Context(), post, estate.control.URL+path, bytes.NewReader(encoded))

	request.Header.Set(protocol.HeaderVersion, strconv.Itoa(protocol.Version))
	request.Header.Set("Content-Type", "application/json")

	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	if response.StatusCode >= 300 {
		content, _ := io.ReadAll(response.Body)

		t.Fatalf("%s: %d %s", path, response.StatusCode, content)
	}
}

// send performs a request without decoding it. Binary bodies are sent as they are, and a stream is read for a moment.
func (estate *estate) send(
	t *testing.T,
	caller *controltest.Caller,
	method string,
	path string,
	body any,
) controltest.Response {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)

	defer cancel()

	content, binary := body.([]byte)

	if !binary && body != nil {
		content, _ = json.Marshal(body)
	}

	request, err := http.NewRequestWithContext(ctx, method, caller.URL+"/api/v1"+path, bytes.NewReader(content))

	if err != nil {
		t.Fatal(err)
	}

	caller.Authorise(request)

	if binary {
		request.Header.Set("Content-Type", "application/octet-stream")
	}

	// Without an event ID the stream would hold only what happens from now on.
	if strings.HasSuffix(path, "/events") {
		request.Header.Set("Last-Event-ID", "1-0")
	}

	request.Header.Set("Idempotency-Key", uuid.NewString())

	sum := sha256.Sum256(content)

	request.Header.Set(protocol.HeaderDigest, protocol.FormatDigest(hex.EncodeToString(sum[:])))

	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)

	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer response.Body.Close()

	streaming := strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream")

	if streaming {
		defer time.AfterFunc(700*time.Millisecond, cancel).Stop()
	}

	received, err := io.ReadAll(response.Body)

	if err != nil && !streaming {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	// An event without a scope tells every member that something changed, and holds only an identifier.
	if streaming {
		received = bytes.Join(slices.DeleteFunc(bytes.Split(received, []byte("\n")), func(line []byte) bool {
			return !bytes.Contains(line, []byte(`"scopeId"`))
		}), []byte("\n"))
	}

	return controltest.Response{Status: response.StatusCode, Header: response.Header, Body: received}
}

// request is one call of an operation.
type request struct {
	path string
	body any
}

var placeholder = regexp.MustCompile(`\{(\w+)\}`)

// requests builds calls that the contract accepts, so that authorisation is what answers them. One leaves out every
// optional query parameter, and one names a hidden resource in each that takes an identifier.
func (estate *estate) requests(t *testing.T, endpoint *endpoint, workspace uuid.UUID) []request {
	t.Helper()

	path := placeholder.ReplaceAllStringFunc(endpoint.path, func(match string) string {
		name := match[1 : len(match)-1]

		if name == "workspaceId" {
			return workspace.String()
		}

		return url.PathEscape(fmt.Sprint(estate.value(t, endpoint, name)))
	})
	required, filtered := url.Values{}, url.Values{}

	for _, reference := range endpoint.operation.Parameters {
		parameter := reference.Value

		if parameter.In != "query" {
			continue
		}

		identifier := parameter.Schema.Value.Format == "uuid" && parameter.Name != "principalId" &&
			parameter.Name != "resourceId"

		if parameter.Required || identifier {
			value := fmt.Sprint(estate.example(t, endpoint, parameter.Name, parameter.Schema.Value))

			filtered.Set(parameter.Name, value)

			if parameter.Required {
				required.Set(parameter.Name, value)
			}
		}
	}

	if endpoint.id == "deleteRetainedData" {
		filtered.Set("placement", fmt.Sprint(estate.values["placement"]))
	}

	if endpoint.id == "removeExtensionActivation" {
		filtered.Set("revision", "999")
		required.Set("revision", "999")
	}

	if endpoint.id == "searchFiles" {
		required.Set("name", "hidden")
		filtered.Set("name", "hidden")
	}

	bodies := estate.bodies[endpoint.id]

	if bodies == nil {
		bodies = []any{estate.body(t, endpoint)}
	}

	var found []request

	for _, query := range []string{required.Encode(), filtered.Encode()} {
		for _, body := range bodies {
			found = append(found, request{path: strings.TrimSuffix(path+"?"+query, "?"), body: body})
		}

		if len(required) == len(filtered) {
			break
		}
	}

	return found
}

func (estate *estate) value(t *testing.T, endpoint *endpoint, name string) any {
	t.Helper()

	if endpoint.id == "removeExtensionPublisherKey" && name == "keyId" {
		return estate.values["publisherKeyId"]
	}

	if endpoint.id == "removeExtensionPackageVersion" && name == "version" {
		return estate.values["packageVersion"]
	}

	if value, ok := estate.values["installation "+name]; ok && !endpoint.workspace() {
		return value
	}

	value, ok := estate.values[name]

	if !ok {
		t.Fatalf("%s: the fixture has no %s, so nothing proves that it stays hidden", endpoint.id, name)
	}

	return value
}

func (estate *estate) body(t *testing.T, endpoint *endpoint) any {
	t.Helper()

	if endpoint.operation.RequestBody == nil {
		return nil
	}

	for kind, content := range endpoint.operation.RequestBody.Value.Content {
		if kind != "application/json" {
			return []byte("stolen")
		}

		return estate.example(t, endpoint, "", content.Schema.Value)
	}

	return nil
}

// example returns a value that satisfies the schema, with only the properties that it needs.
func (estate *estate) example(t *testing.T, endpoint *endpoint, name string, schema *openapi3.Schema) any {
	t.Helper()

	switch {
	case schema.Format == "uuid":
		return estate.value(t, endpoint, name)
	case len(schema.Enum) != 0:
		return schema.Enum[0]
	case schema.Type.Is("object"):
		return estate.compose(t, endpoint, schema)
	case schema.Type.Is("array"):
		if schema.MinItems == 0 {
			return []any{}
		}

		return []any{estate.example(t, endpoint, name, schema.Items.Value)}
	case schema.Type.Is("boolean"):
		return false
	case schema.Type.Is("integer"):
		if schema.Min != nil {
			return int64(*schema.Min)
		}

		return 1
	}

	known := map[string]string{
		"email": "stolen@example.com", "url": "https://192.0.2.1/stolen", "issuer": "https://192.0.2.1",
		"path": "hidden.txt", "currentPassword": "not the password", "hash": strings.Repeat("a", 64),
		"version": "9.9.9", "timeZone": "UTC",
	}

	if value, ok := known[name]; ok {
		return value
	}

	digests := []string{strings.Repeat("b", 64), "1B2M2Y8AsgTpgAmY7PhCfg=="}

	for _, candidate := range append([]string{"stolen", "000000", "stolen words"}, digests...) {
		if schema.VisitJSON(candidate) == nil {
			return candidate
		}
	}

	t.Fatalf("%s: no example fits %s", endpoint.id, name)

	return nil
}

func (estate *estate) compose(t *testing.T, endpoint *endpoint, schema *openapi3.Schema) any {
	t.Helper()

	composed := object{}
	names := slices.Sorted(maps.Keys(schema.Properties))

	for _, name := range append(slices.Clone(schema.Required), names...) {
		if composed[name] == nil && (slices.Contains(schema.Required, name) || uint64(len(composed)) < schema.MinProps) {
			composed[name] = estate.example(t, endpoint, name, schema.Properties[name].Value)
		}
	}

	return composed
}

// rows returns the lasting content of the database, by table.
func (estate *estate) rows(t *testing.T) map[string][]string {
	t.Helper()

	query := func(statement string, arguments ...any) []string {
		found, err := estate.control.Pool.Query(t.Context(), statement, arguments...)

		if err != nil {
			t.Fatal(err)
		}

		values, err := pgx.CollectRows(found, pgx.RowTo[string])

		if err != nil {
			t.Fatal(err)
		}

		return values
	}

	content := map[string][]string{}

	for _, table := range query("SELECT tablename::text FROM pg_tables WHERE schemaname = 'public'") {
		if !slices.Contains(passing, table) {
			content[table] = query("SELECT (to_jsonb(item) - $1::text[])::text FROM "+table+" AS item", usage)
		}
	}

	return content
}

// unharmed fails the test when a row that existed before has changed or gone.
func (estate *estate) unharmed(t *testing.T, before, after map[string][]string) {
	t.Helper()

	for table, rows := range before {
		for _, row := range rows {
			if !slices.Contains(after[table], row) {
				t.Errorf("%s lost or changed %s", table, row)
			}
		}
	}
}

// untouched also fails the test when a new row belongs to the workspace or names something hidden in it.
func (estate *estate) untouched(t *testing.T, before, after map[string][]string) {
	t.Helper()

	estate.unharmed(t, before, after)

	for table, rows := range after {
		for _, row := range rows {
			added := !slices.Contains(before[table], row)

			if added && (strings.Contains(row, estate.workspace.ID.String()) || estate.reveals(row, "")) {
				t.Errorf("%s gained %s", table, row)
			}
		}
	}
}

// reveals reports whether the content holds something hidden that the caller did not send.
func (estate *estate) reveals(content string, sent string) bool {
	return strings.Contains(strings.ToLower(content), marker) || slices.ContainsFunc(estate.secret, func(id string) bool {
		return strings.Contains(content, id) && !strings.Contains(sent, id)
	})
}

// call sends every request of an operation and fails the test when a response reveals something hidden, or when the
// contract refused the request before anything checked the caller.
func (estate *estate) call(
	t *testing.T,
	caller *controltest.Caller,
	endpoint *endpoint,
	workspace uuid.UUID,
	check func(code string, response controltest.Response) bool,
) {
	t.Helper()

	for _, request := range estate.requests(t, endpoint, workspace) {
		response := estate.send(t, caller, endpoint.method, request.path, request.body)
		code := failure(response)
		sent := request.path

		// These answer each identifier that the caller named in the body.
		if slices.Contains(itemised, endpoint.id) {
			sent += fmt.Sprint(request.body)
		}

		if estate.asked[caller] += request.path; endpoint.id == "listAudits" || endpoint.id == "exportAudits" ||
			endpoint.id == "listInstallationAudits" || endpoint.id == "exportInstallationAudits" {
			sent = estate.asked[caller]
		}

		if code == "invalid_request" || !check(code, response) {
			t.Errorf("%s (%s %s): %d %s", endpoint.id, endpoint.method, request.path, response.Status, response.Body)
		} else if !slices.Contains(shared, endpoint.id) && estate.reveals(string(response.Body), sent) {
			t.Errorf("%s (%s %s) reveals %s", endpoint.id, endpoint.method, request.path, response.Body)
		}
	}
}

// failure returns the error code of a refused request.
func failure(response controltest.Response) string {
	var body generated.ErrorBody

	if response.Status < 400 {
		return ""
	}

	_ = json.Unmarshal(response.Body, &body)

	return cmp.Or(body.Error.Code, "unstructured")
}

func TestEveryEndpointIsIsolated(t *testing.T) {
	estate := newEstate(t)
	control, root, prefix := estate.control, estate.root, estate.prefix
	operations := endpoints(t)

	other, otherPrefix := controltest.Tenant(t, root, "other")
	stranger, strangerID := addMember(t, control, root, otherPrefix, "eve")

	succeed(t, root, 201, post, otherPrefix+"/grants", grant(strangerID, "user", "admin", other.RootScopeID, nil))

	outsider, outsiderID := addMember(t, control, root, prefix, "omar")

	succeed(t, root, 201, post, prefix+"/grants", grant(outsiderID, "user", "admin", estate.far, nil))

	idle, _ := addMember(t, control, root, prefix, "ida")
	removed, removedID := addMember(t, control, root, prefix, "rex")

	succeed(t, root, 201, post, prefix+"/grants", grant(removedID, "user", "admin", estate.workspace.RootScopeID, nil))
	succeed(t, root, 204, remove, prefix+"/members/"+removedID.String(), nil)

	token := create[generated.TokenCreated](t, root, prefix+"/tokens", object{"name": "revoked"})

	succeed(t, root, 201, post, prefix+"/grants",
		grant(token.Token.ID, "token", "admin", estate.workspace.RootScopeID, nil))

	revoked := control.Bearer(token.Value)

	succeed(t, revoked, 200, get, prefix, nil)
	succeed(t, root, 204, remove, prefix+"/tokens/"+token.Token.ID.String(), nil)

	ended, _ := addMember(t, control, root, prefix, "max")

	succeed(t, ended, 204, remove, "/sessions/current", nil)

	t.Run("public operations are listed", func(t *testing.T) {
		var found []string

		for _, endpoint := range operations {
			if endpoint.public {
				found = append(found, endpoint.id)
			}
		}

		slices.Sort(found)

		if !slices.Equal(found, unprotected) {
			t.Fatalf("public operations are %v", found)
		}
	})

	before := estate.rows(t)

	for name, caller := range map[string]*controltest.Caller{
		"revoked token": revoked, "ended session": ended, "no credential": control.Anonymous(),
	} {
		t.Run(name, func(t *testing.T) {
			for _, endpoint := range operations {
				if endpoint.public {
					continue
				}

				estate.call(t, caller, &endpoint, estate.workspace.ID, func(code string, _ controltest.Response) bool {
					return code == "unauthenticated"
				})
			}

			estate.untouched(t, before, estate.rows(t))
		})
	}

	for name, caller := range map[string]*controltest.Caller{
		"member of another workspace": stranger, "removed member": removed,
	} {
		t.Run(name, func(t *testing.T) {
			for _, endpoint := range operations {
				if endpoint.public || endpoint.id == "deleteSession" {
					continue
				}

				estate.call(t, caller, &endpoint, estate.workspace.ID, func(code string, _ controltest.Response) bool {
					switch {
					case endpoint.workspace():
						return code == "not_found"
					case slices.Contains(personal, endpoint.id):
						return true
					default:
						return code == "forbidden" || code == "not_found"
					}
				})
			}

			estate.untouched(t, before, estate.rows(t))
		})
	}

	// The stranger administers the other workspace, so only the identifiers in the request are foreign.
	t.Run("foreign identifiers in an own workspace", func(t *testing.T) {
		own := func(row string) bool { return strings.Contains(row, other.ID.String()) }

		for table := range before {
			before[table] = slices.DeleteFunc(before[table], own)
		}

		for _, endpoint := range operations {
			if !endpoint.workspace() {
				continue
			}

			// A registry's host and a metric are names that every workspace may use for itself.
			foreign := strings.Count(endpoint.path, "{") > 1 && !strings.HasSuffix(endpoint.path, "/{host}") &&
				!strings.Contains(endpoint.path, "{metricName}")

			estate.call(t, stranger, &endpoint, other.ID, func(code string, _ controltest.Response) bool {
				return !foreign || code == "not_found"
			})
		}

		estate.untouched(t, before, estate.rows(t))
	})

	for name, caller := range map[string]*controltest.Caller{
		"administrator of another application": outsider, "member without access": idle,
	} {
		t.Run(name, func(t *testing.T) {
			for _, endpoint := range operations {
				if !endpoint.workspace() {
					continue
				}

				estate.call(t, caller, &endpoint, estate.workspace.ID, func(string, controltest.Response) bool {
					return true
				})
			}

			estate.unharmed(t, before, estate.rows(t))
		})
	}

	// The same requests reach the resources when an administrator sends them, so the refusals above were about access.
	t.Run("administrator", func(t *testing.T) {
		for _, endpoint := range operations {
			if endpoint.public {
				continue
			}

			for _, request := range estate.requests(t, &endpoint, estate.workspace.ID) {
				response := estate.send(t, root, endpoint.method, request.path, request.body)

				switch failure(response) {
				case "unauthenticated", "forbidden", "not_found", "invalid_request", "internal", "unstructured":
					t.Errorf("%s (%s %s): %d %s", endpoint.id, endpoint.method, request.path, response.Status, response.Body)
				}

				if endpoint.id == "streamEvents" && !estate.reveals(string(response.Body), "") {
					t.Errorf("the stream replayed nothing hidden: %s", response.Body)
				}
			}

			// Starting to add another app would replace one that was never confirmed.
			if endpoint.id == "confirmSecondFactor" {
				execute(t, control, "UPDATE second_factors SET confirmed_at = now() WHERE id = $1", estate.values["factorId"])
			}
		}
	})
}
