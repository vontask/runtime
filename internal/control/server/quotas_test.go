package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func quotasPath(prefix string) string {
	return prefix + "/quotas"
}

func (yard *yard) quota(scope uuid.UUID, resource string, limit int64, more object) generated.Quota {
	yard.Helper()

	body := object{"scopeId": scope, "resource": resource, "limit": limit}
	for key, value := range more {
		body[key] = value
	}

	return create[generated.Quota](yard.T, yard.root, quotasPath(yard.prefix), body)
}

func quotaFailure(
	t *testing.T,
	caller *controltest.Caller,
	method string,
	path string,
	body any,
	resource string,
	limit int64,
	used int64,
	scope uuid.UUID,
) generated.ErrorDetail {
	t.Helper()

	response := caller.Send(t, method, path, body)

	if response.Status != http.StatusConflict {
		t.Fatalf("%s %s: status %d, want 409: %s", method, path, response.Status, response.Body)
	}

	var failure generated.ErrorBody
	if err := json.Unmarshal(response.Body, &failure); err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	if failure.Error.Code != "quota_exceeded" {
		t.Fatalf("%s %s: code %q, want quota_exceeded: %s", method, path, failure.Error.Code, response.Body)
	}

	details := map[string]any{}
	if failure.Error.Details != nil {
		details = *failure.Error.Details
	}

	if details["resource"] != resource || details["limit"] != float64(limit) || details["used"] != float64(used) ||
		details["scopeId"] != scope.String() {
		t.Fatalf("quota details = %#v, want %s limit %d used %d scope %s",
			details, resource, limit, used, scope)
	}

	if _, exposed := details["principalId"]; exposed {
		t.Fatalf("quota details named a principal: %#v", details)
	}

	return failure.Error
}

func (yard *yard) organiser(name string, permissions ...string) (*controltest.Caller, uuid.UUID, generated.RoleDefinition) {
	yard.Helper()

	return yard.organiserAt(name, yard.space.RootScopeID, permissions...)
}

func (yard *yard) organiserAt(
	name string,
	scope uuid.UUID,
	permissions ...string,
) (*controltest.Caller, uuid.UUID, generated.RoleDefinition) {
	yard.Helper()

	caller, id := addMember(yard.T, yard.control, yard.root, yard.prefix, name)
	role := create[generated.RoleDefinition](yard.T, yard.root, yard.prefix+"/roles", object{
		"name": name, "permissions": permissions,
	})

	body := grant(id, "user", "custom", scope, nil)
	body["roleId"] = role.ID
	succeed(yard.T, yard.root, 201, post, yard.prefix+"/grants", body)

	return caller, id, role
}

func TestQuotaInheritancePreviewAndAudit(t *testing.T) {
	yard := newYard(t)
	parent := addScope(t, yard.root, yard.prefix, yard.space.RootScopeID, "group", "team").ID
	alice, aliceID, _ := yard.organiser("alice", "scope.manage", "group.manage")
	bob, _, _ := yard.organiser("bob", "scope.manage", "group.manage")

	rootQuota := yard.quota(yard.space.RootScopeID, "groups", 4, nil)
	parentQuota := yard.quota(parent, "groups", 1, object{
		"principalKind": "user", "principalId": aliceID,
	})

	// Duplicate, invalid principal, and missing permission are refused explicitly.
	refuse(t, yard.root, "quota_exists", post, quotasPath(yard.prefix), object{
		"scopeId": yard.space.RootScopeID, "resource": "groups", "limit": 9,
	})
	refuse(t, yard.root, "principal_invalid", post, quotasPath(yard.prefix), object{
		"scopeId": parent, "resource": "groups", "limit": 1,
		"principalKind": "user", "principalId": uuid.New(),
	})
	refuse(t, alice, "forbidden", post, quotasPath(yard.prefix), object{
		"scopeId": parent, "resource": "groups", "limit": 1,
	})
	refuse(t, alice, "forbidden", get, quotasPath(yard.prefix), nil)

	// Alice fits one group under the parent. The second is refused by the parent's Alice quota.
	first := create[generated.Scope](t, alice, yard.prefix+"/scopes", object{
		"parentId": parent, "kind": "group", "slug": "one", "name": "One",
	})
	if first.ParentID == nil || *first.ParentID != parent || first.Slug != "one" {
		t.Fatalf("first child = %+v", first)
	}

	quotaFailure(t, alice, post, yard.prefix+"/scopes", object{
		"parentId": parent, "kind": "group", "slug": "two", "name": "Two",
	}, "groups", 1, 1, parent)

	// Alice outside that subtree uses only the workspace quota.
	succeed(t, alice, 201, post, yard.prefix+"/scopes", object{
		"parentId": yard.space.RootScopeID, "kind": "group", "slug": "outside", "name": "Outside",
	})

	// Bob is unaffected by the principal quota on Alice.
	succeed(t, bob, 201, post, yard.prefix+"/scopes", object{
		"parentId": parent, "kind": "group", "slug": "bob-team", "name": "Bob team",
	})

	// The workspace quota now holds four groups: the earlier team, one, outside, and bob-team.
	quotaFailure(t, bob, post, yard.prefix+"/scopes", object{
		"parentId": yard.space.RootScopeID, "kind": "group", "slug": "extra", "name": "Extra",
	}, "groups", 4, 4, yard.space.RootScopeID)

	// The refusal is audited with the same safe details and no principal.
	eventually(t, "quota refusal audit", func() bool {
		var count int
		err := yard.control.Pool.QueryRow(t.Context(), `
			SELECT count(*) FROM audits
			WHERE workspace_id = $1 AND code = 'quota_exceeded'
				AND details->>'resource' = 'groups' AND (details->>'used')::bigint = 4
				AND details->>'principalId' IS NULL`, yard.space.ID).Scan(&count)

		return err == nil && count > 0
	})

	// Preview at the parent for Alice shows both sources and their usage.
	preview := read[generated.QuotaPreview](t, yard.root, quotasPath(yard.prefix)+"/preview?scopeId="+parent.String()+
		"&principalKind=user&principalId="+aliceID.String())

	if preview.ScopeID != parent || preview.PrincipalKind != generated.QuotaPrincipalKindUser ||
		preview.PrincipalID == nil || *preview.PrincipalID != aliceID {
		t.Fatalf("preview header = %+v", preview)
	}

	var groupLimits []generated.QuotaLimit
	for _, usage := range preview.Resources {
		if usage.Resource == generated.QuotaResourceGroups {
			groupLimits = usage.Limits
		} else if len(usage.Limits) != 0 {
			t.Fatalf("unexpected limits for %s: %+v", usage.Resource, usage.Limits)
		}
	}

	if len(groupLimits) != 2 {
		t.Fatalf("group limits = %+v, want 2", groupLimits)
	}

	byID := map[uuid.UUID]generated.QuotaLimit{}
	for _, limit := range groupLimits {
		byID[limit.QuotaID] = limit
	}

	rootLimit := byID[rootQuota.ID]
	parentLimit := byID[parentQuota.ID]

	if rootLimit.ScopeID != yard.space.RootScopeID || rootLimit.Limit != 4 || rootLimit.Used != 4 ||
		rootLimit.Remaining != 0 || rootLimit.PrincipalID != nil {
		t.Fatalf("root limit = %+v", rootLimit)
	}

	if parentLimit.ScopeID != parent || parentLimit.Limit != 1 || parentLimit.Used != 1 ||
		parentLimit.Remaining != 0 || parentLimit.PrincipalKind == nil ||
		*parentLimit.PrincipalKind != generated.QuotaPrincipalKindUser ||
		parentLimit.PrincipalName == nil || *parentLimit.PrincipalName != "alice" {
		t.Fatalf("parent limit = %+v", parentLimit)
	}

	// Carol may manage quotas only at the parent; she sees neither the root quota nor its usage.
	carol, _, _ := yard.organiserAt("carol", parent, "policy.manage")

	listed := read[generated.QuotaPage](t, carol, quotasPath(yard.prefix))
	if len(listed.Items) != 1 || listed.Items[0].ID != parentQuota.ID {
		t.Fatalf("carol sees quotas %+v", listed.Items)
	}

	scoped := read[generated.QuotaPreview](t, carol, quotasPath(yard.prefix)+"/preview?scopeId="+parent.String()+
		"&principalKind=user&principalId="+aliceID.String())
	for _, usage := range scoped.Resources {
		if usage.Resource != generated.QuotaResourceGroups {
			continue
		}

		if len(usage.Limits) != 1 || usage.Limits[0].QuotaID != parentQuota.ID {
			t.Fatalf("carol preview leaked another scope: %+v", usage.Limits)
		}
	}

	refuse(t, carol, "forbidden", post, quotasPath(yard.prefix), object{
		"scopeId": yard.space.RootScopeID, "resource": "groups", "limit": 1,
	})

	// Updating and deleting are audited and take effect for enforcement.
	updated := controltest.Expect[generated.Quota](t, yard.root, 200, put,
		quotasPath(yard.prefix)+"/"+parentQuota.ID.String(), object{"limit": 2})
	if updated.Limit != 2 || updated.UpdatedAt.Before(parentQuota.UpdatedAt) {
		t.Fatalf("updated quota = %+v", updated)
	}

	controltest.Expect[generated.Quota](t, yard.root, 200, put,
		quotasPath(yard.prefix)+"/"+rootQuota.ID.String(), object{"limit": 6})

	succeed(t, alice, 201, post, yard.prefix+"/scopes", object{
		"parentId": parent, "kind": "group", "slug": "two", "name": "Two",
	})

	quotaFailure(t, alice, post, yard.prefix+"/scopes", object{
		"parentId": parent, "kind": "group", "slug": "two-b", "name": "Two B",
	}, "groups", 2, 2, parent)

	succeed(t, yard.root, 204, remove, quotasPath(yard.prefix)+"/"+parentQuota.ID.String(), nil)

	succeed(t, alice, 201, post, yard.prefix+"/scopes", object{
		"parentId": parent, "kind": "group", "slug": "three", "name": "Three",
	})

	for _, action := range []string{"quota.created", "quota.updated", "quota.deleted"} {
		eventually(t, action+" audit", func() bool {
			var count int
			err := yard.control.Pool.QueryRow(t.Context(),
				"SELECT count(*) FROM audits WHERE workspace_id = $1 AND action = $2",
				yard.space.ID, action).Scan(&count)

			return err == nil && count > 0
		})
	}

	// Another workspace cannot be read through its quota endpoints.
	_, otherPrefix := controltest.Tenant(t, yard.root, "elsewhere")
	refuse(t, carol, "not_found", get, quotasPath(otherPrefix), nil)
	refuse(t, carol, "not_found", get, quotasPath(otherPrefix)+"/preview", nil)
	refuse(t, carol, "not_found", post, quotasPath(otherPrefix), object{
		"scopeId": yard.space.RootScopeID, "resource": "groups", "limit": 1,
	})
}

func TestQuotaUserAndTokenPrincipals(t *testing.T) {
	yard := newYard(t)
	alice, aliceID, role := yard.organiser("alice", "scope.manage", "group.manage", "token.manage")

	userQuota := yard.quota(yard.space.RootScopeID, "groups", 1, object{
		"principalKind": "user", "principalId": aliceID,
	})

	createGroup := func(caller *controltest.Caller, slug string) {
		t.Helper()

		succeed(t, caller, 201, post, yard.prefix+"/scopes", object{
			"parentId": yard.space.RootScopeID, "kind": "group", "slug": slug, "name": slug,
		})
	}

	createGroup(alice, "by-user")
	quotaFailure(t, alice, post, yard.prefix+"/scopes", object{
		"parentId": yard.space.RootScopeID, "kind": "group", "slug": "by-user-two", "name": "Two",
	}, "groups", 1, 1, yard.space.RootScopeID)

	// A token owned by Alice shares her user quota.
	created := create[generated.TokenCreated](t, alice, yard.prefix+"/tokens", object{"name": "ci"})
	token := yard.control.Bearer(created.Value)
	body := grant(created.Token.ID, "token", "custom", yard.space.RootScopeID, nil)
	body["roleId"] = role.ID
	succeed(t, yard.root, 201, post, yard.prefix+"/grants", body)

	quotaFailure(t, token, post, yard.prefix+"/scopes", object{
		"parentId": yard.space.RootScopeID, "kind": "group", "slug": "by-token", "name": "By token",
	}, "groups", 1, 1, yard.space.RootScopeID)

	// Raising the user quota lets the token create one group.
	succeed(t, yard.root, 200, put, quotasPath(yard.prefix)+"/"+userQuota.ID.String(), object{"limit": 2})
	createGroup(token, "by-token")

	// A token quota is an additional limit on that token alone.
	yard.quota(yard.space.RootScopeID, "groups", 1, object{
		"principalKind": "token", "principalId": created.Token.ID,
	})

	quotaFailure(t, token, post, yard.prefix+"/scopes", object{
		"parentId": yard.space.RootScopeID, "kind": "group", "slug": "token-two", "name": "Token two",
	}, "groups", 1, 1, yard.space.RootScopeID)

	// Alice's own session is not limited by the token quota and fits her user quota of three.
	succeed(t, yard.root, 200, put, quotasPath(yard.prefix)+"/"+userQuota.ID.String(), object{"limit": 3})
	createGroup(alice, "by-user-three")
}

func TestQuotaConcurrentLastSlot(t *testing.T) {
	yard := newYard(t)
	yard.quota(yard.space.RootScopeID, "groups", 1, nil)

	start := make(chan struct{})
	statuses := make([]int, 2)
	errors := make([]string, 2)

	var wait sync.WaitGroup

	for index := range 2 {
		wait.Add(1)

		go func() {
			defer wait.Done()

			<-start

			response := yard.root.Send(t, post, yard.prefix+"/scopes", object{
				"parentId": yard.space.RootScopeID, "kind": "group",
				"slug": fmt.Sprintf("race-%d", index), "name": "Race",
			})
			statuses[index] = response.Status

			if response.Status != 201 {
				errors[index] = string(response.Body)
			}
		}()
	}

	close(start)
	wait.Wait()

	created, refused := 0, 0

	for index, status := range statuses {
		switch status {
		case 201:
			created++
		case 409:
			refused++

			if !strings.Contains(errors[index], "quota_exceeded") {
				t.Fatalf("race refusal is not quota_exceeded: %s", errors[index])
			}
		default:
			t.Fatalf("race status %d: %s", status, errors[index])
		}
	}

	if created != 1 || refused != 1 {
		t.Fatalf("race produced %d created and %d refused", created, refused)
	}
}

func TestQuotaAssetReservationsAndRelease(t *testing.T) {
	yard := newYard(t)
	bytesQuota := yard.quota(yard.near, "asset_bytes", 10, nil)

	digest := func(letter string) string {
		return strings.Repeat(letter, 64)
	}

	begin := func(caller *controltest.Caller, name, digestValue string, size int64) controltest.Response {
		t.Helper()

		return caller.Send(t, post, yard.prefix+"/uploads", object{
			"scopeId": yard.near, "name": name, "digest": digestValue, "size": size,
		})
	}

	first := begin(yard.root, "first.bin", digest("a"), 10)
	if first.Status != 201 {
		t.Fatalf("first upload status %d: %s", first.Status, first.Body)
	}

	var upload generated.Upload
	if err := json.Unmarshal(first.Body, &upload); err != nil {
		t.Fatal(err)
	}

	// A second upload needs one more byte than the asset byte limit leaves.
	quotaFailure(t, yard.root, post, yard.prefix+"/uploads", object{
		"scopeId": yard.near, "name": "second.bin", "digest": digest("b"), "size": 1,
	}, "asset_bytes", 10, 10, yard.near)

	// Cancelling releases the reservation.
	succeed(t, yard.root, 204, remove, yard.prefix+"/uploads/"+upload.ID.String(), nil)

	second := begin(yard.root, "second.bin", digest("b"), 1)
	if second.Status != 201 {
		t.Fatalf("second upload status %d: %s", second.Status, second.Body)
	}

	var secondUpload generated.Upload
	if err := json.Unmarshal(second.Body, &secondUpload); err != nil {
		t.Fatal(err)
	}

	// The count quota now has one open upload reserving its new asset name.
	yard.quota(yard.near, "assets", 1, nil)

	quotaFailure(t, yard.root, post, yard.prefix+"/uploads", object{
		"scopeId": yard.near, "name": "third.bin", "digest": digest("c"), "size": 1,
	}, "assets", 1, 1, yard.near)

	// Resuming the same upload is not a new reservation and still works.
	resumed := begin(yard.root, "second.bin", digest("b"), 1)
	if resumed.Status != 201 {
		t.Fatalf("resume status %d: %s", resumed.Status, resumed.Body)
	}

	// Cancelling the open upload releases both the count and byte reservations.
	succeed(t, yard.root, 204, remove, yard.prefix+"/uploads/"+secondUpload.ID.String(), nil)

	third := begin(yard.root, "third.bin", digest("c"), 1)
	if third.Status != 201 {
		t.Fatalf("third upload status %d: %s", third.Status, third.Body)
	}

	// Updating the byte limit to zero refuses another reservation but leaves the open one.
	succeed(t, yard.root, 200, put, quotasPath(yard.prefix)+"/"+bytesQuota.ID.String(), object{"limit": 0})

	var thirdUpload generated.Upload
	if err := json.Unmarshal(third.Body, &thirdUpload); err != nil {
		t.Fatal(err)
	}

	succeed(t, yard.root, 204, remove, yard.prefix+"/uploads/"+thirdUpload.ID.String(), nil)

	response := yard.root.Send(t, post, yard.prefix+"/uploads", object{
		"scopeId": yard.near, "name": "fourth.bin", "digest": digest("d"), "size": 1,
	})
	if response.Status != 409 || !strings.Contains(string(response.Body), "quota_exceeded") {
		t.Fatalf("zero limit upload = %d: %s", response.Status, response.Body)
	}
}

func TestQuotaInstanceScalingAndReconciliation(t *testing.T) {
	yard := newYard(t)
	quota := yard.quota(yard.space.RootScopeID, "instances", 1, nil)

	path := fmt.Sprintf("%s/applications/%s/targets/%s", yard.prefix, yard.near, yard.live)

	quotaFailure(t, yard.root, put, path, object{"replicas": 2, "provider": "docker"},
		"instances", 1, 0, yard.space.RootScopeID)

	first := yard.scale(yard.near, 1)

	// Another application shares the workspace instance quota.
	other := fmt.Sprintf("%s/applications/%s/targets/%s", yard.prefix, yard.far, yard.live)
	quotaFailure(t, yard.root, put, other, object{"replicas": 1, "provider": "docker"},
		"instances", 1, 1, yard.space.RootScopeID)

	// Lowering the limit below current use does not stop reconciliation from removing instances.
	succeed(t, yard.root, 200, put, quotasPath(yard.prefix)+"/"+quota.ID.String(), object{"limit": 0})

	yard.scale(yard.near, 0)

	var remaining int
	if err := yard.control.Pool.QueryRow(t.Context(),
		"SELECT count(*) FROM instances WHERE id = $1 AND removed_at IS NULL", first[0]).Scan(&remaining); err != nil {
		t.Fatal(err)
	}

	if remaining != 0 {
		t.Fatalf("reconciler left %d instances behind", remaining)
	}

	// Scaling down released the replica, and scaling up now fits the zero limit only after raising it.
	quotaFailure(t, yard.root, put, other, object{"replicas": 1, "provider": "docker"},
		"instances", 0, 0, yard.space.RootScopeID)

	succeed(t, yard.root, 200, put, quotasPath(yard.prefix)+"/"+quota.ID.String(), object{"limit": 1})
	yard.scale(yard.far, 1)
}

func TestQuotaOtherCreatePaths(t *testing.T) {
	yard := newYard(t)

	yard.quota(yard.space.RootScopeID, "environments", 1, nil)
	quotaFailure(t, yard.root, post, yard.prefix+"/environments", object{"slug": "staging", "name": "Staging"},
		"environments", 1, 1, yard.space.RootScopeID)

	yard.quota(yard.space.RootScopeID, "applications", 2, nil)
	quotaFailure(t, yard.root, post, yard.prefix+"/scopes", object{
		"parentId": yard.space.RootScopeID, "kind": "application", "slug": "third", "name": "Third",
	}, "applications", 2, 2, yard.space.RootScopeID)

	yard.quota(yard.near, "templates", 0, nil)
	quotaFailure(t, yard.root, post, yard.prefix+"/templates", object{
		"scopeId": yard.near, "name": "Paper", "definition": object{"workload": object{"image": "example/paper:1"}},
	}, "templates", 0, 0, yard.near)

	yard.quota(yard.near, "datastores", 0, nil)
	quotaFailure(t, yard.root, post, yard.prefix+"/datastores", object{
		"scopeId": yard.near, "name": "db", "engine": "postgres", "endpoint": object{},
	}, "datastores", 0, 0, yard.near)
}

func TestQuotaWorkflowDeletionReleasesCount(t *testing.T) {
	yard := newYard(t)
	yard.quota(yard.near, "workflows", 1, nil)

	body := object{
		"scopeId": yard.near, "name": "Nightly",
		"steps":   []object{{"kind": "power", "action": "stop"}},
		"targets": []object{{"kind": "scope", "id": yard.near}},
	}

	created := create[generated.Workflow](t, yard.root, yard.prefix+"/workflows", body)

	quotaFailure(t, yard.root, post, yard.prefix+"/workflows", object{
		"scopeId": yard.near, "name": "Second",
		"steps":   []object{{"kind": "power", "action": "stop"}},
		"targets": []object{{"kind": "scope", "id": yard.near}},
	}, "workflows", 1, 1, yard.near)

	succeed(t, yard.root, 204, remove, yard.prefix+"/workflows/"+created.ID.String(), nil)

	body["name"] = "After delete"
	create[generated.Workflow](t, yard.root, yard.prefix+"/workflows", body)
}
