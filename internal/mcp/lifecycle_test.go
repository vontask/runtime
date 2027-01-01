package mcp_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// upload publishes a version of an asset owned by the workspace root, which this server cannot do itself.
func (h *harness) upload(name, content string) generated.AssetVersion {
	h.t.Helper()

	sum := sha256.Sum256([]byte(content))

	started := create[generated.Upload](h.t, h.root, h.prefix+"/uploads", object{
		"scopeId": h.space.RootScopeID, "name": name, "digest": hex.EncodeToString(sum[:]), "size": len(content),
	})

	path := h.prefix + "/uploads/" + started.ID.String()
	address := h.control.URL + "/api/v1" + path + "/content?offset=0"
	request, err := http.NewRequestWithContext(h.t.Context(), http.MethodPut, address, bytes.NewReader([]byte(content)))

	if err != nil {
		h.t.Fatal(err)
	}

	h.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		h.t.Fatal(err)
	}

	_ = response.Body.Close()

	if response.StatusCode != http.StatusOK {
		h.t.Fatalf("the upload returned %d", response.StatusCode)
	}

	return controltest.Expect[generated.AssetVersion](h.t, h.root, 201, http.MethodPost, path+"/complete", nil)
}

func TestDraftsPlaceAssets(t *testing.T) {
	h := newHarness(t)

	admin := h.connect(h.token(h.root, "agent", "admin"))
	first := h.upload("plugin.jar", "one")

	h.upload("plugin.jar", "two")

	if found := admin.call("find", object{"kind": "asset"})["items"].([]any); len(found) != 1 ||
		field(found[0].(object), "id") != first.AssetID.String() {
		t.Fatalf("assets: %v", found)
	}

	draft := admin.draft("Plugins",
		object{"kind": "asset", "path": "plugins/a.jar", "asset": "plugin.jar"},
		object{
			"kind": "asset", "path": "plugins/b.jar", "asset": first.AssetID.String(), "assetVersion": 1,
			"executable": true,
		},
	)

	placed := map[string]object{}

	for _, item := range admin.call("inspect", object{"kind": "draft", "id": draft})["related"].(object)["items"].([]any) {
		change := item.(object)

		placed[field(change, "path")] = change["asset"].(object)
	}

	if newest := placed["plugins/a.jar"]; newest["version"] != 2.0 || newest["executable"] == true {
		t.Fatalf("by name: %v", newest)
	}

	if pinned := placed["plugins/b.jar"]; pinned["version"] != 1.0 || pinned["executable"] != true {
		t.Fatalf("by ID and version: %v", pinned)
	}

	entry := object{"draft": draft, "action": "set", "scope": "app", "kind": "asset", "path": "plugins/c.jar"}

	admin.refuse("usage", "edit_draft", entry)

	entry["asset"] = "missing.jar"

	admin.refuse("not_found", "edit_draft", entry)
	admin.call("publish_draft", object{"draft": draft})
}

func (s *session) settle(kind, id string) object {
	s.harness.t.Helper()

	ended := s.call("follow", object{"kind": kind, "id": id, "waitSeconds": 60})

	if state := field(ended, "record", "state"); state != "succeeded" {
		s.harness.t.Fatalf("%s ended as %q: %v", kind, state, ended)
	}

	return ended
}

func (s *session) release(content string) object {
	s.harness.t.Helper()

	s.call("publish_draft", object{"draft": s.draft(content,
		object{"path": "a.txt", "content": content},
		object{"kind": "workload", "document": object{"image": "busybox:1.37.0", "command": []string{"sleep", "600"}}},
	)})

	deployed := s.call("deploy", object{"application": "app", "environment": "live"})

	s.settle("deployment", field(deployed, "record", "id"))

	return deployed
}

func TestRolloutRollbackAndInstanceCommands(t *testing.T) {
	h := newHarness(t)

	h.enrol()

	admin := h.connect(h.token(h.root, "agent", "admin"))

	first := admin.release("one")

	admin.release("two")

	back := admin.call("rollback", object{"application": "app", "environment": "live"})

	if field(back, "record", "releaseId") != field(first, "record", "releaseId") {
		t.Fatalf("rollback: %v", back)
	}

	admin.settle("deployment", field(back, "record", "id"))

	items := admin.call("find", object{"kind": "instance"})["items"].([]any)
	instance := field(items[0].(object), "id")

	if _, err := h.control.Pool.Exec(t.Context(), `INSERT INTO release_metrics (release_id, name, unit, kind, interval_seconds)
		SELECT desired_release_id, 'players', '', 'gauge', 30 FROM instances WHERE id = $1`, instance); err != nil {
		t.Fatal(err)
	}

	related := admin.call("inspect", object{"kind": "instance", "id": instance})["related"].(object)["items"].([]any)
	summary := admin.call("find", object{"kind": "metric", "application": "app"})["items"].([]any)

	if len(related) != 1 || len(summary) != 1 || summary[0].(object)["missing"] != 1.0 {
		t.Fatalf("metrics: %v and %v", related, summary)
	}

	if metric := related[0].(object); metric["state"] != "missing" || metric["points"] != nil {
		t.Fatalf("metric: %v", metric)
	}

	for _, action := range []string{"stop", "start", "restart"} {
		command := admin.call("control", object{"kind": "instance", "action": action, "id": instance})

		admin.settle("operation", field(command, "record", "id"))
	}

	admin.refuse("usage", "control", object{"kind": "instance", "action": "cancel", "id": instance})

	unknown := "00000000-0000-4000-8000-000000000001"
	batch := admin.call("control", object{
		"kind": "instance", "action": "restart", "id": instance, "others": []string{unknown, instance},
	})
	outcomes := batch["record"].(object)["items"].([]any)

	if len(outcomes) != 2 || field(outcomes[1].(object), "error", "code") != "not_found" {
		t.Fatalf("batch: %v", batch)
	}

	admin.settle("operation", field(outcomes[0].(object), "operation", "id"))

	restarted := admin.call("control", object{
		"kind": "application", "action": "restart", "id": "app", "environment": "live",
	})

	if field(restarted, "record", "kind") != "restart" {
		t.Fatalf("restart: %v", restarted)
	}

	admin.settle("deployment", field(restarted, "record", "id"))
	admin.refuse("usage", "control", object{"kind": "application", "action": "stop", "id": "app", "environment": "live"})
}

func TestChangeHooksThroughMcp(t *testing.T) {
	h := newHarness(t)

	h.enrol()

	admin := h.connect(h.token(h.root, "agent", "admin"))
	rule := object{"kind": "http", "method": "POST", "url": "http://127.0.0.1:1/reload", "paths": []string{"a.txt"}}

	admin.call("publish_draft", object{"draft": admin.draft("one",
		object{"path": "a.txt", "content": "one"},
		object{"kind": "workload", "document": object{
			"image": "busybox:1.37.0", "command": []string{"sleep", "600"},
			"hooks": object{"changes": object{"rules": object{"tide": rule}}},
		}},
	)})

	target := object{"application": "app", "environment": "live"}
	admin.settle("deployment", field(admin.call("deploy", target), "record", "id"))
	admin.call("publish_draft", object{"draft": admin.draft("two", object{"path": "a.txt", "content": "two"})})

	target["live"], target["changeHooks"] = true, "sometimes"
	admin.refuse("usage", "deploy", target)

	target["changeHooks"] = "deferred"
	deployed := admin.call("deploy", target)

	if field(deployed, "record", "changeHooks") != "deferred" {
		t.Fatalf("deployment: %v", deployed)
	}

	admin.settle("deployment", field(deployed, "record", "id"))

	instance := field(admin.call("find", object{"kind": "instance"})["items"].([]any)[0].(object), "id")
	command := object{"kind": "instance", "action": "restart", "id": instance, "hooks": "pending"}
	admin.refuse("usage", "control", command)

	command["action"], command["hooks"] = "run-hooks", "named"
	admin.refuse("invalid_request", "control", command)

	command["hookNames"] = []string{"tide"}
	started := admin.call("control", command)

	if field(started, "record", "kind") != "run-hooks" {
		t.Fatalf("operation: %v", started)
	}

	admin.settle("operation", field(started, "record", "id"))
}

func TestDeploymentApprovalThroughTheSession(t *testing.T) {
	h := newHarness(t)

	h.enrol()

	author := h.connect(h.token(h.root, "author", "admin"))
	reviewer := h.connect(h.token(h.ben, "reviewer", "admin"))

	author.release("one")

	create[any](t, h.root, h.prefix+"/policies", object{
		"kind": "deployment", "scopeId": h.space.RootScopeID, "settings": object{
			"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false,
		},
	})

	deployed := author.call("deploy", object{"application": "app", "environment": "live"})
	id := field(deployed, "record", "id")

	if field(deployed, "record", "state") != "awaiting_approval" || field(deployed, "nextStep") == "" {
		t.Fatalf("deploy: %v", deployed)
	}

	author.refuse("approval_required", "control", object{"kind": "deployment", "action": "start", "id": id})

	seen := reviewer.call("inspect", object{"kind": "deployment", "id": id})
	digests := object{
		"kind":     "deployment",
		"id":       id,
		"decision": "approve",
		"content":  field(seen, "related", "readiness", "content"),
		"impact":   field(seen, "related", "readiness", "impact"),
	}

	author.refuse("approval_not_counted", "decide", digests)
	reviewer.call("decide", digests)

	author.call("control", object{"kind": "deployment", "action": "start", "id": id})
	author.settle("deployment", id)

	refused := field(author.call("deploy", object{"application": "app", "environment": "live"}), "record", "id")

	reviewer.call("decide", object{"kind": "deployment", "id": refused, "decision": "reject", "comment": "Not yet"})

	if state := field(author.call("inspect", object{"kind": "deployment", "id": refused}), "record", "state"); state !=
		"cancelled" {
		t.Fatalf("rejected deployment: %s", state)
	}
}

func TestDraftsCanBeRevisedAndProposalsRefused(t *testing.T) {
	h := newHarness(t)

	admin := h.connect(h.token(h.root, "agent", "admin"))

	draft := admin.draft("Revised", object{"path": "a.txt", "content": "a"}, object{"path": "b.txt", "content": "b"})

	changes := func() []any {
		return admin.call("inspect", object{"kind": "draft", "id": draft})["related"].(object)["items"].([]any)
	}

	admin.call("edit_draft",
		object{"draft": draft, "action": "remove", "changeId": field(changes()[0].(object), "id")})

	if left := changes(); len(left) != 1 {
		t.Fatalf("changes: %v", left)
	}

	proposal := field(admin.call("submit_proposal", object{"draft": draft, "reason": "Because"}), "record", "id")
	remark := object{"kind": "proposal", "id": proposal, "decision": "comment", "comment": "Look at this"}

	if items := admin.call("find", object{"kind": "proposal"})["items"].([]any); len(items) != 1 {
		t.Fatalf("proposals: %v", items)
	}

	admin.call("decide", remark)

	remark["decision"] = "reject"

	if state := field(admin.call("decide", remark), "record", "state"); state != "rejected" {
		t.Fatalf("rejected proposal: %s", state)
	}

	admin.call("edit_draft", object{"draft": draft, "action": "discard"})

	if state := field(admin.call("inspect", object{"kind": "draft", "id": draft}), "record", "state"); state !=
		"discarded" {
		t.Fatalf("discarded draft: %s", state)
	}
}

func TestAgentsExtractButNeverAllowCredentials(t *testing.T) {
	h := newHarness(t)

	admin := h.connect(h.token(h.root, "agent", "admin"))
	draft := admin.draft("Credentials")
	entry := object{
		"draft": draft, "action": "set", "scope": "app", "path": "config.yml", "content": "password: Vx7mQp2LzR9tKw4n\n",
	}

	if next := admin.refuse("credentials_detected", "edit_draft", entry); !strings.Contains(next, "person") {
		t.Errorf("the next step does not mention a person: %s", next)
	}

	entry["extract"] = []string{"all"}
	written := admin.call("edit_draft", entry)["record"].(object)

	if extracted := written["credentials"].(object)["extracted"].([]any); len(extracted) != 1 {
		t.Fatalf("extracted: %v", written)
	}

	admin.refuse("usage", "edit_draft", object{"draft": draft, "action": "extract", "changeId": field(written, "id")})
	admin.call("publish_draft", object{"draft": draft})
}
