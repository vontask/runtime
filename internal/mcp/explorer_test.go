package mcp_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (s *session) run(operation string, parameters, body object) object {
	s.harness.t.Helper()

	return s.call("call_api", compose(operation, parameters, body))
}

func compose(operation string, parameters, body object) object {
	arguments := object{"operationId": operation}

	if parameters != nil {
		arguments["parameters"] = parameters
	}

	if body != nil {
		arguments["body"] = body
	}

	return arguments
}

func TestAnyOperationCanBeFoundAndCalled(t *testing.T) {
	h := newHarness(t)
	admin := h.connect(h.token(h.root, "agent", "admin"))

	found := admin.call("describe_api", object{"query": "create environment", "limit": 2})
	items := found["items"].([]any)

	if len(items) != 2 || field(items[0].(object), "operationId") != "createEnvironment" || found["nextCursor"] == nil {
		t.Fatalf("search: %v", found)
	}

	following := admin.call("describe_api",
		object{"query": "create environment", "limit": 2, "cursor": found["nextCursor"]})["items"].([]any)

	if field(following[0].(object), "operationId") == "createEnvironment" {
		t.Fatalf("second page: %v", following)
	}

	described := admin.call("describe_api", object{"operationId": "createEnvironment"})

	if field(described, "record", "auditAction") != "environment.created" ||
		described["record"].(object)["callable"] != true {
		t.Fatalf("description: %v", described)
	}

	if next := field(admin.call("describe_api", object{"operationId": "createDeployment"}), "nextStep"); !strings.Contains(
		next, "the tool deploy") {
		t.Fatalf("a dedicated tool is not preferred: %q", next)
	}

	admin.call("describe_api", object{"schema": "EnvironmentCreate"})
	admin.refuse("not_found", "describe_api", object{"operationId": "missing"})
	admin.refuse("not_found", "describe_api", object{"query": "xylophone"})
	admin.refuse("usage", "describe_api", object{"query": "hold", "cursor": "x"})

	// The default workspace is filled in, a slug is accepted, and a page has the usual size.
	created := admin.run("createEnvironment", nil, object{"slug": "test", "name": "Test"})

	if created["status"] != float64(http.StatusCreated) || field(created, "record", "slug") != "test" ||
		!strings.Contains(field(created, "notice"), "data") {
		t.Fatalf("created: %v", created)
	}

	page := admin.run("listEnvironments", object{"limit": "1", "workspaceId": "main"}, nil)["record"].(object)
	rest := admin.run("listEnvironments", object{"limit": 1, "cursor": page["nextCursor"]}, nil)["record"].(object)

	if len(page["items"].([]any)) != 1 || len(rest["items"].([]any)) != 1 || page["nextCursor"] == nil {
		t.Fatalf("pages: %v, %v", page, rest)
	}

	// The audit log knows the token, as for every other tool.
	audited := admin.run("listAudits", object{"action": "environment.created"}, nil)["record"].(object)["items"].([]any)

	if field(audited[0].(object), "actor", "kind") != "token" {
		t.Fatalf("audit: %v", audited[0])
	}

	// A path that leaves its segment stays one value, so the server looks for a registry of this name.
	admin.refuse("usage", "call_api", compose("deleteRegistry", object{"host": ".."}, nil))

	content, failed := admin.invoke("call_api", compose("deleteRegistry", object{"host": "../environments?x=1#y"}, nil))

	if !failed || field(content, "error", "code") == "unexpected_response" {
		t.Fatalf("escaped path: %v", content)
	}

	admin.refuse("usage", "call_api", compose("createEnvironment", nil, object{"slug": "x", "name": "X", "colour": "red"}))
	admin.refuse("usage", "call_api", compose("createEnvironment", nil, object{"slug": "x"}))
	admin.refuse("usage", "call_api", compose("listEnvironments", object{"url": "https://example.com"}, nil))
	admin.refuse("usage", "call_api", object{"operationId": "getBuild", "workspace": "main"})
	admin.refuse("not_found", "call_api", object{"operationId": "GET /version"})
	admin.refuse("not_found", "call_api",
		compose("getEnvironmentHistory", object{"environmentId": h.live.ID.String()}, nil))
	admin.run("getBuild", nil, nil)

	other := create[generated.TokenCreated](t, h.root, h.prefix+"/tokens", object{"name": "other"})
	granted := create[generated.Grant](t, h.root, h.prefix+"/grants", object{
		"subjectId": other.Token.ID, "subjectKind": "token", "role": "viewer", "scopeId": h.app.ID,
	})
	gone := admin.run("deleteGrant", object{"grantId": granted.ID.String()}, nil)

	if gone["status"] != float64(http.StatusNoContent) || gone["record"] != nil {
		t.Fatalf("an empty answer: %v", gone)
	}
}

func TestGenericCallsKeepEverySafeguard(t *testing.T) {
	h := newHarness(t)

	secret := create[generated.Secret](t, h.root, h.prefix+"/secrets",
		object{"scopeId": h.space.RootScopeID, "name": "api-key", "value": seeded})
	version := object{"secretId": secret.ID.String(), "version": 1}

	admin := h.connect(h.token(h.root, "agent", "admin"))

	for name, parameters := range map[string]object{
		"revealVersion": version, "createToken": nil, "createEnrolment": nil, "createWebhook": nil, "createSecret": nil,
		"replaceRecoveryCodes": nil, "createSession": nil, "createSecondFactor": nil, "streamEvents": nil,
		"exportAudits": nil, "readEntry": nil, "uploadFile": nil, "createUpload": nil, "overrideProposal": nil,
		"restartInstallationAudits": nil, "activateMasterKey": nil,
	} {
		if next := admin.refuse("not_callable", "call_api", compose(name, parameters, nil)); !strings.Contains(
			next, "Do not look for another way") {
			t.Errorf("%s: %q", name, next)
		}

		if described := admin.call("describe_api", object{"operationId": name}); field(described, "record", "reason") == "" {
			t.Errorf("%s is described without a reason", name)
		}
	}

	if next := admin.refuse("not_callable", "call_api", compose("readFile", nil, nil)); !strings.Contains(
		next, "read_file") {
		t.Errorf("next step: %q", next)
	}

	const planted = "planted-credential-7720"

	h.control.Seeds().Add(planted)
	admin.refuse("usage", "call_api",
		compose("createMember", nil, object{"email": "eve@example.com", "password": planted}))
	admin.run("getSecret", object{"secretId": secret.ID.String()}, nil)
	admin.run("listVersions", object{"secretId": secret.ID.String()}, nil)

	if said := h.said.String(); strings.Contains(said, seeded) || strings.Contains(said, planted) {
		t.Fatal("a result contains a secret")
	}

	viewer := h.connect(h.token(h.root, "viewer", "viewer"))

	viewer.refuse("forbidden", "call_api", compose("createEnvironment", nil, object{"slug": "no", "name": "No"}))
	viewer.refuse("forbidden", "call_api", compose("listInstallationAudits", nil, nil))

	restricted := h.connect(h.token(h.root, "reader", "admin"), "--read-only")

	restricted.run("listEnvironments", nil, nil)
	restricted.run("previewBulkOperation", nil, object{"selection": object{}})
	restricted.refuse("not_callable", "call_api",
		compose("createEnvironment", nil, object{"slug": "no", "name": "No"}))

	if described := restricted.call("describe_api", object{"operationId": "createEnvironment"}); described["record"].(object)["callable"] != false {
		t.Fatalf("a restricted server offers a change: %v", described)
	}

	create[generated.Policy](t, h.root, h.prefix+"/policies", object{
		"kind": "publication", "scopeId": h.space.RootScopeID, "settings": object{
			"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false,
		},
	})

	draft := admin.draft("Governed", object{"path": "a.txt", "content": strings.Repeat("line of text\n", 4000)})
	diff := admin.run("diffDraft", object{
		"draftId": draft, "applicationId": h.app.ID.String(), "environmentId": h.live.ID.String(),
	}, nil)

	if field(diff, "truncated") == "" || !strings.Contains(fmt.Sprint(diff["record"]), "bytes omitted") {
		t.Fatalf("a long text was not cut: %v", diff["truncated"])
	}

	if next := admin.refuse("approval_required", "call_api",
		compose("publishDraft", object{"draftId": draft}, object{})); !strings.Contains(next, "submit_proposal") {
		t.Fatalf("next step: %q", next)
	}
}

func TestBulkHoldsThroughMcp(t *testing.T) {
	h := newHarness(t)
	admin := h.connect(h.token(h.root, "agent", "admin"))

	controltest.Expect[any](t, h.root, http.StatusOK, http.MethodPut,
		h.prefix+"/applications/"+h.app.ID.String()+"/targets/"+h.live.ID.String(),
		object{"replicas": 2, "provider": "docker"})

	var instances []generated.Instance

	for deadline := time.Now().Add(20 * time.Second); len(instances) < 2; time.Sleep(50 * time.Millisecond) {
		instances = controltest.Expect[generated.InstancePage](
			t, h.root, http.StatusOK, http.MethodGet, h.prefix+"/instances", nil).Items

		if time.Now().After(deadline) {
			t.Fatal("the instances were not created")
		}
	}

	scopes := []string{h.app.ID.String()}

	// A hold on one instance is what a hold of both would skip, and what a release would find.
	admin.run("createHold", nil, object{"instanceId": instances[0].ID, "reason": "broken disk"})

	preview := func(verb string) (string, map[string]bool) {
		found := admin.call("preview_bulk", object{"scopeIds": scopes, "operation": verb})
		skipped := map[string]bool{}

		for _, item := range found["record"].(object)["items"].([]any) {
			skipped[field(item.(object), "instanceId")] = item.(object)["skipped"] == true
		}

		return field(found, "record", "digest"), skipped
	}

	finish := func(verb string, more object) object {
		digest, _ := preview(verb)
		arguments := object{"action": "start", "operation": verb, "scopeIds": scopes, "digest": digest}

		for key, value := range more {
			arguments[key] = value
		}

		id := field(admin.call("manage_bulk", arguments), "record", "id")

		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			found := admin.call("inspect", object{"kind": "bulkOperation", "id": id})["record"].(object)

			if field(found, "state") == "finished" {
				return found
			}

			if time.Now().After(deadline) {
				t.Fatalf("the bulk operation did not finish: %v", found)
			}
		}
	}

	digest, skipped := preview("hold")

	if len(skipped) != 2 || !skipped[instances[0].ID.String()] || skipped[instances[1].ID.String()] {
		t.Fatalf("preview of a hold: %v", skipped)
	}

	admin.refuse("usage", "manage_bulk",
		object{"action": "start", "operation": "hold", "scopeIds": scopes, "reason": "maintenance"})
	admin.refuse("usage", "manage_bulk",
		object{"action": "start", "operation": "hold", "scopeIds": scopes, "digest": digest})
	admin.refuse("usage", "manage_bulk", object{
		"action": "start", "operation": "stop", "scopeIds": scopes, "digest": digest, "reason": "maintenance",
	})
	admin.refuse("usage", "manage_bulk", object{
		"action": "start", "operation": "release", "scopeIds": scopes, "digest": digest,
		"expiresAt": "2035-01-01T00:00:00Z",
	})
	admin.refuse("usage", "manage_bulk", object{
		"action": "start", "operation": "hold", "scopeIds": scopes, "digest": digest, "reason": "x", "hooks": "matched",
	})

	held := finish("hold", object{"reason": "maintenance", "expiresAt": "2035-01-01T00:00:00Z"})
	counts := held["counts"].(object)

	if counts["succeeded"] != float64(1) || counts["skipped"] != float64(1) || held["reason"] != "maintenance" ||
		held["expiresAt"] == nil {
		t.Fatalf("held: %v", held)
	}

	active := admin.run("listHolds", object{"active": true}, nil)["record"].(object)["items"].([]any)

	if len(active) != 2 {
		t.Fatalf("holds: %v", active)
	}

	if _, skipped := preview("release"); skipped[instances[0].ID.String()] || skipped[instances[1].ID.String()] {
		t.Fatalf("preview of a release: %v", skipped)
	}

	released := finish("release", nil)["counts"].(object)

	if released["succeeded"] != float64(2) {
		t.Fatalf("released: %v", released)
	}

	if _, skipped := preview("release"); !skipped[instances[0].ID.String()] || !skipped[instances[1].ID.String()] {
		t.Fatalf("preview without holds: %v", skipped)
	}

	hooks := finish("run-hooks", nil)

	if field(hooks, "hooks", "select") != "pending" {
		t.Fatalf("hooks: %v", hooks)
	}
}
