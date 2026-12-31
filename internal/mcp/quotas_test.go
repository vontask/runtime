package mcp_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestQuotaToolsForwardFiltersAndValidate(t *testing.T) {
	var query url.Values
	var path string

	content, failed := ask(t, "read_quotas", object{
		"workspace": someSpace, "scope": someApp, "principalKind": "user", "principalId": someScope,
		"resource": "groups", "limit": 5000, "cursor": "next-page",
	}, func(request *http.Request) any {
		path = request.URL.Path
		query = request.URL.Query()

		return object{
			"items": []object{{
				"id": someInstance, "scopeId": someApp, "scopePath": "app",
				"resource": "groups", "unit": "count", "limit": 4,
			}},
		}
	})

	if failed {
		t.Fatalf("read_quotas: %v", content)
	}

	if path != "/workspaces/"+someSpace+"/quotas" {
		t.Fatalf("path: %s", path)
	}

	for name, want := range map[string]string{
		"scopeId": someApp, "principalKind": "user", "principalId": someScope,
		"resource": "groups", "limit": "100", "cursor": "next-page",
	} {
		if got := query.Get(name); got != want {
			t.Errorf("query %s = %q, want %q", name, got, want)
		}
	}

	record := content["record"].(object)

	if len(record["items"].([]any)) != 1 || content["notice"] == nil {
		t.Fatalf("listing: %v", content)
	}

	content, failed = ask(t, "read_quotas", object{"workspace": someSpace, "limit": 1, "cursor": "next-page"},
		func(request *http.Request) any {
			if got := request.URL.Query().Get("cursor"); got != "next-page" {
				t.Errorf("query cursor = %q, want next-page", got)
			}

			return object{
				"items": []object{{
					"id": someInstance, "scopeId": someApp, "scopePath": "app",
					"resource": "groups", "unit": "count", "limit": 4,
				}},
				"nextCursor": "after-page",
			}
		})

	if failed {
		t.Fatalf("read_quotas page: %v", content)
	}

	record = content["record"].(object)

	if record["nextCursor"] != "after-page" || field(content, "nextStep") == "" {
		t.Fatalf("listing page: %v", content)
	}

	content, failed = ask(t, "preview_quotas", object{
		"workspace": someSpace, "scope": someApp, "principalKind": "token", "principalId": someEnv,
	}, func(request *http.Request) any {
		path = request.URL.Path
		query = request.URL.Query()

		return object{
			"scopeId": someApp, "scopePath": "app", "principalKind": "token", "principalId": someEnv,
			"resources": []object{{
				"resource": "groups", "unit": "count",
				"limits": []object{{
					"quotaId": someInstance, "scopeId": someApp, "scopePath": "app",
					"limit": 5, "used": 2, "remaining": 3,
				}},
			}},
		}
	})

	if failed {
		t.Fatalf("preview_quotas: %v", content)
	}

	if path != "/workspaces/"+someSpace+"/quotas/preview" {
		t.Fatalf("path: %s", path)
	}

	for name, want := range map[string]string{
		"scopeId": someApp, "principalKind": "token", "principalId": someEnv,
	} {
		if got := query.Get(name); got != want {
			t.Errorf("query %s = %q, want %q", name, got, want)
		}
	}

	preview := content["record"].(object)
	limits := preview["resources"].([]any)[0].(object)["limits"].([]any)

	if preview["scopeId"] != someApp || len(limits) != 1 ||
		limits[0].(object)["remaining"] != float64(3) {
		t.Fatalf("preview: %v", preview)
	}

	cases := []struct {
		name      string
		tool      string
		arguments object
	}{
		{"principal kind without ID", "read_quotas", object{"principalKind": "user"}},
		{"principal ID without kind", "read_quotas", object{"principalId": someInstance}},
		{"invalid principal ID", "preview_quotas", object{"principalKind": "user", "principalId": "not-an-id"}},
		{"set without scope", "manage_quotas", object{"action": "set", "resource": "groups", "limit": 1}},
		{"set without limit", "manage_quotas", object{"action": "set", "scope": someApp, "resource": "groups"}},
		{"set with negative limit", "manage_quotas", object{
			"action": "set", "scope": someApp, "resource": "groups", "limit": -1,
		}},
		{"set with unpaired principal", "manage_quotas", object{
			"action": "set", "scope": someApp, "resource": "groups", "limit": 1, "principalKind": "user",
		}},
		{"update without quota ID", "manage_quotas", object{"action": "update", "limit": 1}},
		{"update with invalid quota ID", "manage_quotas", object{"action": "update", "quota": "bad", "limit": 1}},
		{"update with negative limit", "manage_quotas", object{
			"action": "update", "quota": someInstance, "limit": -1,
		}},
		{"delete without quota ID", "manage_quotas", object{"action": "delete"}},
	}
	calls := 0
	handler := func(*http.Request) any {
		calls++

		return object{}
	}

	for _, item := range cases {
		content, failed := ask(t, item.tool, item.arguments, handler)

		if !failed || field(content, "error", "code") != "usage" {
			t.Fatalf("%s: want usage error, got %v", item.name, content)
		}
	}

	if calls != 0 {
		t.Fatalf("invalid input reached the server %d times", calls)
	}
}

func TestQuotaToolsThroughSessionPermissionsAndHiddenScopes(t *testing.T) {
	h := newHarness(t)

	adminToken := create[generated.TokenCreated](t, h.root, h.prefix+"/tokens", object{"name": "quota-admin"})
	create[generated.Grant](t, h.root, h.prefix+"/grants", object{
		"subjectId": adminToken.Token.ID, "subjectKind": "token", "role": "admin", "scopeId": h.space.RootScopeID,
	})
	admin := h.connect(adminToken.Value)

	team := create[generated.Scope](t, h.root, h.prefix+"/scopes", object{
		"parentId": h.space.RootScopeID, "kind": "group", "slug": "team", "name": "Team",
	})

	rootQuota := admin.call("manage_quotas", object{
		"action": "set", "scope": h.space.RootScopeID.String(), "resource": "groups", "limit": 7,
	})
	rootID := field(rootQuota, "record", "id")

	if rootID == "" || field(rootQuota, "record", "scopeId") != h.space.RootScopeID.String() ||
		field(rootQuota, "record", "unit") != "count" || rootQuota["record"].(object)["limit"] != float64(7) {
		t.Fatalf("root quota: %v", rootQuota)
	}

	teamQuota := admin.call("manage_quotas", object{
		"action": "set", "scope": "team", "resource": "groups", "limit": 9,
	})
	teamID := field(teamQuota, "record", "id")

	if teamID == "" || field(teamQuota, "record", "scopeId") != team.ID.String() ||
		field(teamQuota, "nextStep") == "" {
		t.Fatalf("team quota: %v", teamQuota)
	}

	workflowToken := create[generated.TokenCreated](t, h.root, h.prefix+"/tokens", object{"name": "quota-ci"})
	tokenQuota := admin.call("manage_quotas", object{
		"action": "set", "scope": h.space.RootScopeID.String(), "resource": "workflows",
		"principalKind": "token", "principalId": workflowToken.Token.ID.String(), "limit": 2,
	})
	tokenQuotaID := field(tokenQuota, "record", "id")

	if field(tokenQuota, "record", "principalId") != workflowToken.Token.ID.String() ||
		field(tokenQuota, "record", "principalKind") != "token" ||
		field(tokenQuota, "record", "resource") != "workflows" {
		t.Fatalf("token quota: %v", tokenQuota)
	}

	listed := admin.call("read_quotas", object{"scope": "team"})["record"].(object)["items"].([]any)

	if len(listed) != 1 || field(listed[0].(object), "id") != teamID {
		t.Fatalf("filtered quotas: %v", listed)
	}

	all := admin.call("read_quotas", object{})["record"].(object)["items"].([]any)

	if len(all) != 3 {
		t.Fatalf("all quotas: %v", all)
	}

	preview := admin.call("preview_quotas", object{"scope": "team"})
	groups := quotaLimits(t, preview, "groups")

	if len(groups) != 2 {
		t.Fatalf("group limits: %v", groups)
	}

	remaining := map[string]float64{}

	for _, item := range groups {
		limit := item.(object)
		remaining[field(limit, "quotaId")] = limit["remaining"].(float64)
	}

	if remaining[rootID] != 6 || remaining[teamID] != 9 {
		t.Fatalf("remaining room: %v", remaining)
	}

	tokenPreview := admin.call("preview_quotas", object{
		"scope": h.space.RootScopeID.String(), "principalKind": "token", "principalId": workflowToken.Token.ID.String(),
	})
	workflows := quotaLimits(t, tokenPreview, "workflows")

	if len(workflows) != 1 || field(workflows[0].(object), "quotaId") != tokenQuotaID ||
		workflows[0].(object)["limit"] != float64(2) {
		t.Fatalf("token workflow limits: %v", workflows)
	}

	zeroQuota := admin.call("manage_quotas", object{
		"action": "update", "quota": tokenQuotaID, "limit": 0,
	})

	if zeroQuota["record"].(object)["limit"] != float64(0) {
		t.Fatalf("zero quota: %v", zeroQuota)
	}

	updatedRoot := admin.call("manage_quotas", object{
		"action": "update", "quota": rootID, "limit": 2,
	})

	if updatedRoot["record"].(object)["limit"] != float64(2) {
		t.Fatalf("updated root quota: %v", updatedRoot)
	}

	updatedTeam := admin.call("manage_quotas", object{
		"action": "update", "quota": teamID, "limit": 9,
	})

	if updatedTeam["record"].(object)["limit"] != float64(9) {
		t.Fatalf("updated team quota: %v", updatedTeam)
	}

	scopedToken := create[generated.TokenCreated](t, h.root, h.prefix+"/tokens", object{"name": "quota-scoped"})
	role := create[generated.RoleDefinition](t, h.root, h.prefix+"/roles", object{
		"name": "quota-manager", "permissions": []string{"policy.manage", "group.manage", "scope.manage"},
	})
	grant := create[generated.Grant](t, h.root, h.prefix+"/grants", object{
		"subjectId": scopedToken.Token.ID, "subjectKind": "token", "role": "custom", "roleId": role.ID,
		"scopeId": team.ID,
	})
	scoped := h.connect(scopedToken.Value)

	visible := scoped.call("read_quotas", object{})["record"].(object)["items"].([]any)

	if len(visible) != 1 || field(visible[0].(object), "id") != teamID {
		t.Fatalf("scoped quotas leaked hidden scopes: %v", visible)
	}

	scopedPreview := scoped.call("preview_quotas", object{"scope": team.ID.String()})
	visibleGroups := quotaLimits(t, scopedPreview, "groups")

	if len(visibleGroups) != 1 || field(visibleGroups[0].(object), "quotaId") != teamID ||
		strings.Contains(strings.ToUpper(toJSON(t, scopedPreview)), strings.ToUpper(rootID)) {
		t.Fatalf("scoped preview leaked a hidden quota: %v", scopedPreview)
	}

	refusedByEither(t, scoped, "preview_quotas", object{
		"scope": h.space.RootScopeID.String(),
	}, "forbidden", "not_found")
	refusedByEither(t, scoped, "manage_quotas", object{
		"action": "set", "scope": h.space.RootScopeID.String(), "resource": "workflows", "limit": 1,
	}, "forbidden", "not_found")
	refusedByEither(t, scoped, "manage_quotas", object{
		"action": "update", "quota": rootID, "limit": 2,
	}, "forbidden", "not_found")

	// The root quota is hidden from this credential's preview, but it still limits creation in the team.
	bearer := h.control.Bearer(scopedToken.Value)
	controltest.Expect[generated.Scope](t, bearer, http.StatusCreated, http.MethodPost, h.prefix+"/scopes", object{
		"parentId": team.ID, "kind": "group", "slug": "first", "name": "First",
	})

	afterCreate := scoped.call("preview_quotas", object{"scope": team.ID.String()})
	afterGroups := quotaLimits(t, afterCreate, "groups")

	if len(afterGroups) != 1 || field(afterGroups[0].(object), "quotaId") != teamID ||
		afterGroups[0].(object)["used"] != float64(1) || afterGroups[0].(object)["remaining"] != float64(8) {
		t.Fatalf("visible usage after create: %v", afterCreate)
	}

	if strings.Contains(strings.ToUpper(toJSON(t, afterCreate)), strings.ToUpper(rootID)) {
		t.Fatalf("hidden quota reappeared after use: %v", afterCreate)
	}

	refused := bearer.Send(t, http.MethodPost, h.prefix+"/scopes", object{
		"parentId": team.ID, "kind": "group", "slug": "second", "name": "Second",
	})

	if refused.Status != http.StatusConflict || !strings.Contains(string(refused.Body), "quota_exceeded") {
		t.Fatalf("hidden root quota did not enforce: %d %s", refused.Status, refused.Body)
	}

	controltest.Expect[any](t, h.root, http.StatusNoContent, http.MethodDelete,
		h.prefix+"/grants/"+grant.ID.String(), nil)

	refusedByEither(t, scoped, "read_quotas", object{}, "forbidden", "not_found")
	refusedByEither(t, scoped, "preview_quotas", object{"scope": team.ID.String()}, "forbidden", "not_found")
	refusedByEither(t, scoped, "manage_quotas", object{
		"action": "update", "quota": teamID, "limit": 10,
	}, "forbidden", "not_found")

	removed := admin.call("manage_quotas", object{"action": "delete", "quota": teamID})

	if removed["record"].(object)["deleted"] != true || field(removed, "record", "id") != teamID {
		t.Fatalf("deleted quota: %v", removed)
	}

	remainingRecords := admin.call("read_quotas", object{})["record"].(object)["items"].([]any)

	if len(remainingRecords) != 2 {
		t.Fatalf("quotas after delete: %v", remainingRecords)
	}

	for _, action := range []string{"quota.created", "quota.updated", "quota.deleted"} {
		var count int
		err := h.control.Pool.QueryRow(t.Context(), `
			SELECT count(*) FROM audits
			WHERE workspace_id = $1 AND action = $2 AND actor_kind = 'token' AND actor_id = $3`,
			h.space.ID, action, adminToken.Token.ID).Scan(&count)

		if err != nil || count == 0 {
			t.Fatalf("audit %s for the admin token: count=%d err=%v", action, count, err)
		}
	}
}

func quotaLimits(t *testing.T, content object, resource string) []any {
	t.Helper()

	record := content["record"].(object)
	resources, ok := record["resources"].([]any)

	if !ok {
		t.Fatalf("preview has no resources: %v", content)
	}

	for _, item := range resources {
		usage := item.(object)

		if usage["resource"] == resource {
			limits, _ := usage["limits"].([]any)

			return limits
		}
	}

	t.Fatalf("preview has no resource %s: %v", resource, content)

	return nil
}

func toJSON(t *testing.T, value any) string {
	t.Helper()

	encoded, err := json.Marshal(value)

	if err != nil {
		t.Fatal(err)
	}

	return string(encoded)
}
