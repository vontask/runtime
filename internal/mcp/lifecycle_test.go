package mcp_test

import (
	"testing"
)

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

	for _, action := range []string{"stop", "start", "restart"} {
		command := admin.call("control", object{"kind": "instance", "action": action, "id": instance})

		admin.settle("operation", field(command, "record", "id"))
	}

	admin.refuse("usage", "control", object{"kind": "instance", "action": "cancel", "id": instance})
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
