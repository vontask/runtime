package mcp_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func count(content object) int {
	record, _ := content["record"].(map[string]any)
	items, _ := record["items"].([]any)

	return len(items)
}

func TestGroupsWorkThroughMcp(t *testing.T) {
	h := newHarness(t)
	group := create[generated.Scope](t, h.root, h.prefix+"/scopes",
		object{"parentId": h.space.RootScopeID, "kind": "group", "slug": "asia", "name": "Asia"})
	other := create[generated.Scope](t, h.root, h.prefix+"/scopes",
		object{"parentId": h.space.RootScopeID, "kind": "group", "slug": "other", "name": "Other"})
	admin := h.connect(h.token(h.root, "agent", "admin"))

	var instance string

	for deadline := time.Now().Add(20 * time.Second); instance == ""; time.Sleep(50 * time.Millisecond) {
		page := controltest.Expect[generated.InstancePage](t, h.root, 200, http.MethodGet, h.prefix+"/instances", nil)

		if len(page.Items) > 0 {
			instance = page.Items[0].ID.String()
		}

		if time.Now().After(deadline) {
			t.Fatal("no instance was created")
		}
	}

	preview := admin.call("preview_group", object{"group": "asia", "includeScopes": []string{"app"}, "environments": []string{"live"}})
	version := preview["related"].(map[string]any)["version"]

	if version == nil || field(preview, "nextStep") == "" {
		t.Fatalf("preview: %v", preview)
	}

	if found := admin.call("inspect_group", object{"group": "asia", "view": "instances"}); count(found) != 0 {
		t.Fatalf("a preview changed the group: %v", found)
	}

	change := object{"group": "asia", "includeScopes": []string{"app"}, "environments": []string{"live"}, "version": version}

	admin.call("change_group", change)

	if next := admin.refuse("group_changed", "change_group", change); next == "" {
		t.Fatal("a stale change explains no way forward")
	}

	for _, view := range []object{
		{"view": "members", "relation": "included"}, {"view": "instances", "query": "app"}, {"view": "groups", "group": "app"},
	} {
		if view["group"] == nil {
			view["group"] = "asia"
		}

		if found := admin.call("inspect_group", view); count(found) != 1 {
			t.Fatalf("%v: %v", view, found)
		}
	}

	if found := admin.call("inspect_group", object{"group": "asia", "view": "waiting"}); count(found) != 0 {
		t.Fatalf("nothing should wait: %v", found)
	}

	reason := admin.call("inspect_group", object{"group": "asia", "view": "reason", "instance": instance})
	direct := controltest.Expect[object](t, h.root, 200, http.MethodGet,
		h.prefix+"/scopes/"+group.ID.String()+"/instances/"+instance, nil)

	if len(direct) == 0 || len(reason["record"].(map[string]any)) != len(direct) {
		t.Fatalf("MCP says %v and the API says %v", reason, direct)
	}

	contents := admin.call("inspect_group", object{"group": "asia"})
	current := contents["record"].(map[string]any)["version"]

	admin.refuse("scope_cycle", "change_group", object{"group": "asia", "includeScopes": []string{"asia"}, "version": current})
	admin.refuse("usage", "preview_group", object{"group": "asia", "environments": []string{"live"}})
	admin.call("change_group", object{
		"group": "asia", "version": current, "removeScopes": []string{"app"},
		"rule": object{"applications": []string{"app"}, "environments": []string{"live"}, "providers": []string{"docker"}},
	})

	if found := admin.call("inspect_group", object{"group": "asia", "view": "instances"}); count(found) != 1 {
		t.Fatalf("the rule matched %v", found)
	}

	for _, input := range []object{{"group": "asia"}, {"instance": instance}} {
		if items := admin.call("search_audit", input)["items"].([]any); len(items) == 0 && input["group"] != nil {
			t.Fatalf("%v: no activity", input)
		}
	}

	// A credential that reaches only another group learns nothing, not even that this one exists.
	created := create[generated.TokenCreated](t, h.root, h.prefix+"/tokens", object{"name": "narrow"})

	create[generated.Grant](t, h.root, h.prefix+"/grants", object{
		"subjectId": created.Token.ID, "subjectKind": "token", "role": "admin", "scopeId": other.ID,
	})

	narrow := h.connect(created.Value)

	for _, view := range []string{"contents", "members", "instances", "groups", "reason"} {
		narrow.refuse("not_found", "inspect_group", object{"group": group.ID.String(), "view": view, "instance": uuid.NewString()})
	}

	narrow.refuse("not_found", "change_group", object{"group": group.ID.String(), "version": 1, "clearRule": true})
	narrow.refuse("not_found", "search_audit", object{"group": group.ID.String()})

	viewer := h.connect(h.token(h.root, "viewer", "viewer"))

	viewer.call("inspect_group", object{"group": "asia"})
	viewer.refuse("forbidden", "change_group", object{"group": "asia", "version": current, "clearRule": true})
	viewer.refuse("forbidden", "preview_group", object{"group": "asia", "clearRule": true})
}
