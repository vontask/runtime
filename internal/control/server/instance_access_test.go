package server_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// joining is a kind of change that brings an existing instance within reach of a grant on the outer group, and the change
// that takes it out again.
type joining struct {
	name string

	// waits reports whether somebody without the right to grant can still make the change under an automatic grant.
	waits bool

	enter, leave func() (group uuid.UUID, body object)
}

func (yard *yard) joinings(outer uuid.UUID, instance uuid.UUID) []joining {
	named, ruled, nested := yard.group("Named", nil), yard.group("Ruled", nil), yard.group("Nested", nil)

	yard.edit(yard.root, outer, including(named, ruled))
	yard.edit(yard.root, nested, object{"includeInstanceIds": []uuid.UUID{instance}})

	change := func(group uuid.UUID, body object) func() (uuid.UUID, object) {
		return func() (uuid.UUID, object) { return group, body }
	}

	return []joining{
		{
			"single instance", true, change(named, object{"includeInstanceIds": []uuid.UUID{instance}}),
			change(named, object{"removeInstanceIds": []uuid.UUID{instance}}),
		},
		{
			"rule", false, change(ruled, object{"rule": object{"applicationIds": []uuid.UUID{yard.near}}}),
			change(ruled, object{"clearRule": true}),
		},
		{"group", false, change(outer, including(nested)), change(outer, object{"removeScopeIds": []uuid.UUID{nested}})},
		{"application", false, change(outer, including(yard.near)), change(outer, object{
			"removeScopeIds": []uuid.UUID{yard.near},
		})},
	}
}

func (yard *yard) apply(caller *controltest.Caller, change func() (uuid.UUID, object)) {
	yard.Helper()

	group, body := change()

	yard.edit(caller, group, body)
}

func TestJoinersWaitForApproval(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 1), yard.scale(yard.far, 1)
	outer := yard.group("Outer", object{"includeInstanceIds": far})
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	local, localID := addMember(t, yard.control, yard.root, yard.prefix, "local")
	decide := yard.prefix + "/instance-access-requests/"

	succeed(t, yard.root, 201, post, yard.prefix+"/grants", grant(localID, "user", "admin", yard.far, nil))
	refuse(t, member, "not_found", get, yard.prefix+"/instances", nil)

	given := yard.share(memberID, "viewer", outer)

	if given.Included != "approval" {
		t.Fatalf("the grant is %+v", given)
	}

	yard.holds(member, "granted", far[0])

	for _, joining := range yard.joinings(outer, near[0]) {
		t.Run(joining.name, func(t *testing.T) {
			// Twice, because an earlier approval must not survive the return.
			for range 2 {
				yard.apply(yard.root, joining.enter)
				yard.holds(member, "joined", far[0])

				waiting := yard.requests(yard.root)

				if len(waiting) != 1 || waiting[0].Count != 1 || waiting[0].Instances[0].InstanceID != near[0] {
					t.Fatalf("the requests are %+v", waiting)
				}

				// Somebody who manages access elsewhere sees nothing of it and cannot decide about it.
				if found := yard.requests(local); len(found) != 0 {
					t.Fatalf("an administrator of another application sees %+v", found)
				}

				approval := yard.approval()

				for _, caller := range []*controltest.Caller{local, member} {
					for _, verb := range []string{"approve", "reject"} {
						if response := caller.Send(t, post, decide+verb, approval); response.Status < 400 {
							t.Fatalf("somebody without the permission did %s it: %s", verb, response.Body)
						}
					}
				}

				yard.holds(member, "refused approval", far[0])
				yard.approve()
				yard.holds(member, "approved", far[0], near[0])
				refuse(t, yard.root, "request_changed", post, decide+"approve", approval)

				yard.apply(yard.root, joining.leave)
				yard.holds(member, "left", far[0])

				if waiting := yard.requests(yard.root); len(waiting) != 0 {
					t.Fatalf("a request outlived the membership: %+v", waiting)
				}
			}
		})
	}

	t.Run("rejection", func(t *testing.T) {
		yard.edit(yard.root, outer, including(yard.near))
		succeed(t, yard.root, 200, post, decide+"reject", yard.approval())
		yard.edit(yard.root, outer, object{"includeInstanceIds": near})
		yard.scale(yard.near, 2)

		if waiting := yard.requests(yard.root); len(waiting) != 0 {
			t.Errorf("something was offered again: %+v", waiting)
		}

		yard.holds(member, "rejected", far[0])

		rejected := read[generated.InstanceAccessRequestPage](t, yard.root, yard.prefix+
			"/instance-access-requests?state=rejected").Items

		if len(rejected) != 1 || rejected[0].Count != 2 || len(rejected[0].Applications) != 1 {
			t.Fatalf("the rejections are %+v", rejected)
		}

		// Leaving and returning is a new arrival.
		yard.edit(yard.root, outer, object{"removeInstanceIds": near, "removeScopeIds": []uuid.UUID{yard.near}})
		yard.edit(yard.root, outer, object{"includeInstanceIds": near})

		if waiting := yard.requests(yard.root); len(waiting) != 1 {
			t.Errorf("the return is not offered: %+v", waiting)
		}

		succeed(t, yard.root, 200, post, decide+"approve", object{"filter": object{
			"groupId": outer, "requestedBefore": time.Now().Add(time.Second),
		}})
		yard.holds(member, "approved by a filter", far[0], near[0])
		yard.edit(yard.root, outer, object{"removeInstanceIds": near})
		yard.scale(yard.near, 1)
	})

	t.Run("later instances", func(t *testing.T) {
		yard.edit(yard.root, outer, including(yard.near))
		yard.approve()

		grown := yard.scale(yard.near, 3)

		yard.holds(member, "approved with the application", append(grown, far[0])...)
		yard.edit(yard.root, outer, object{"removeScopeIds": []uuid.UUID{yard.near}})
		yard.scale(yard.near, 1)
	})

	t.Run("label", func(t *testing.T) {
		marked := yard.group("Marked", object{"rule": object{"labels": object{"joined": "yes"}}})

		yard.edit(yard.root, outer, including(marked))
		yard.label(yard.root, near[0], object{"joined": "yes"})
		yard.holds(member, "labelled", far[0])
		yard.approve()
		yard.holds(member, "approved", far[0], near[0])
		yard.label(yard.root, near[0], object{})
		yard.holds(member, "unlabelled", far[0])
	})

	t.Run("approval in the edit itself", func(t *testing.T) {
		chosen := object{"instanceIds": near}

		yard.edit(yard.root, outer, object{"includeInstanceIds": near, "approved": chosen})
		yard.holds(member, "listed", far[0], near[0])
		yard.edit(yard.root, outer, object{"removeInstanceIds": near})

		editor := yard.custom("editor", "group.manage", "instance.read", "config.read")

		refuse(t, editor, "forbidden", patch, yard.path(outer)+"/contents",
			yard.versioned(outer, object{"includeInstanceIds": near, "approved": chosen}))
		yard.holds(member, "refused edit", far[0])
	})

	// A later instance with the same name is another instance.
	t.Run("removal", func(t *testing.T) {
		yard.scale(yard.far, 0)
		yard.holds(member, "removed")
		yard.scale(yard.far, 1)
		yard.holds(member, "replaced")
	})

	succeed(t, yard.root, 204, remove, yard.prefix+"/grants/"+given.ID.String(), nil)
	refuse(t, member, "not_found", get, yard.prefix+"/instances", nil)
	refuse(t, member, "not_found", get, yard.path(outer)+"/contents", nil)
}

func TestAutomaticAccessNeedsTheRightToGrant(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 1)
	crowd := yard.group("Crowd", object{"rule": object{"applicationIds": []uuid.UUID{yard.far}}})
	outer := yard.group("Outer", including(crowd))
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	patient, patientID := addMember(t, yard.control, yard.root, yard.prefix, "patient")
	editor := yard.custom("editor", "group.manage", "scope.manage", "instance.read", "config.read", "config.publish",
		"target.write")
	local, localID := addMember(t, yard.control, yard.root, yard.prefix, "local")

	succeed(t, yard.root, 201, post, yard.prefix+"/grants", grant(localID, "user", "admin", yard.far, nil))

	body := grant(memberID, "user", "operator", outer, nil)
	body["included"] = "automatic"

	// Later members can belong to any application, so managing one is not enough.
	refuse(t, local, "not_found", post, yard.prefix+"/grants", body)
	refuse(t, editor, "forbidden", post, yard.prefix+"/grants", body)

	given := create[generated.Grant](t, yard.root, yard.prefix+"/grants", body)
	careful := yard.share(patientID, "viewer", outer)
	provisioned := yard.scale(yard.far, 1)

	yard.holds(member, "provisioned", provisioned...)
	yard.holds(patient, "provisioned under approval")

	scaled := yard.scale(yard.far, 3)
	everything := slices.Concat(scaled, near)

	yard.holds(member, "scaled", scaled...)
	refuse(t, member, "instance_pending", post, yard.prefix+"/instances/"+scaled[2].String()+"/commands",
		object{"action": "restart"})
	yard.approve()
	yard.holds(patient, "approved", scaled...)

	for _, joining := range yard.joinings(outer, near[0]) {
		t.Run(joining.name, func(t *testing.T) {
			group, change := joining.enter()

			if joining.waits {
				yard.edit(editor, group, change)

				if waiting := yard.requests(yard.root); len(waiting) != 2 {
					t.Fatalf("the requests are %+v", waiting)
				}

				yard.holds(member, "joined by an editor", scaled...)
				yard.apply(editor, joining.leave)
			} else {
				yard.widens(editor, group, change)
			}

			yard.holds(member, "refused", scaled...)
			yard.apply(yard.root, joining.enter)
			yard.holds(member, "joined by an administrator", everything...)
			yard.holds(patient, "joined under approval", scaled...)
			yard.apply(editor, joining.leave)
			yard.holds(member, "left", scaled...)
		})
	}

	t.Run("a narrower rule", func(t *testing.T) {
		yard.edit(editor, crowd, object{"rule": object{
			"applicationIds": []uuid.UUID{yard.far}, "labels": object{"some": "label"},
		}})
		yard.holds(member, "narrowed")
		yard.widens(editor, crowd, object{"rule": object{"applicationIds": []uuid.UUID{yard.far}}})
		yard.edit(yard.root, crowd, object{"rule": object{"applicationIds": []uuid.UUID{yard.far}}})
		yard.holds(member, "restored", scaled...)
		yard.approve()
	})

	t.Run("a move into an included group", func(t *testing.T) {
		shelf := yard.group("Shelf", nil)

		yard.edit(yard.root, outer, including(shelf))
		refuse(t, editor, "access_widened", patch, yard.path(yard.near), object{"parentId": shelf})
		yard.move(yard.root, yard.near, shelf)
		yard.holds(member, "moved by an administrator", everything...)
		yard.holds(patient, "moved under approval", scaled...)
		yard.move(editor, yard.near, yard.space.RootScopeID)
		yard.holds(member, "moved away", scaled...)
	})

	t.Run("change between both kinds", func(t *testing.T) {
		location := yard.prefix + "/grants/"

		yard.edit(editor, outer, object{"includeInstanceIds": near})
		yard.holds(patient, "waiting", scaled...)

		// Switching approves what waits and includes what follows, so it needs the same right as granting.
		for _, caller := range []*controltest.Caller{editor, local} {
			response := caller.Send(t, patch, location+careful.ID.String(), object{"included": "automatic"})

			if response.Status != 403 && response.Status != 404 {
				t.Errorf("somebody without the right switched the grant: %d %s", response.Status, response.Body)
			}
		}

		yard.holds(patient, "refused switch", scaled...)

		changed := controltest.Expect[generated.Grant](
			t, yard.root, 200, patch, location+careful.ID.String(), object{"included": "automatic"},
		)

		if changed.Included != "automatic" {
			t.Fatalf("the grant became %+v", changed)
		}

		yard.holds(patient, "automatic", everything...)
		succeed(t, yard.root, 200, patch, location+given.ID.String(), object{"included": "approval"})

		grown := yard.scale(yard.far, 4)

		yard.holds(member, "approval", scaled...)
		yard.holds(patient, "still automatic", slices.Concat(grown, near)...)
		succeed(t, yard.root, 200, patch, location+careful.ID.String(), object{"included": "none"})
		yard.holds(patient, "homes only")
	})
}

func TestGrantOnOneInstance(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 2)
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	local, localID := addMember(t, yard.control, yard.root, yard.prefix, "local")
	grants := yard.prefix + "/instance-grants"

	succeed(t, yard.root, 201, post, yard.prefix+"/grants", grant(localID, "user", "admin", yard.near, nil))
	writer := create[generated.RoleDefinition](t, yard.root, yard.prefix+"/roles", object{
		"name": "Writer", "permissions": []string{"config.write", "secret.reveal", "target.write"},
	})

	ineffective := loan(memberID, "custom", near[0])
	ineffective["roleId"] = writer.ID

	refuse(t, yard.root, "role_ineffective", post, grants, ineffective)

	// Whoever manages the application may give access to its instances.
	given := create[generated.InstanceGrant](t, local, grants, loan(memberID, "admin", near[0]))

	if given.Warnings == nil || len(*given.Warnings) != 2 {
		t.Fatal("an instance grant should warn only about file writes and console commands")
	}

	refuse(t, local, "grant_exists", post, grants, loan(memberID, "admin", near[0]))
	yard.holds(member, "granted", near[0])

	// An administrator of one instance can do nothing beyond it.
	location := yard.prefix + "/instances/" + near[0].String()
	held := *read[generated.Instance](t, member, location).Permissions

	if len(held) != len(access.Shareable([]string{"admin"})) {
		t.Errorf("the permissions are %v", held)
	}

	for _, permission := range held {
		if !access.Shared(access.Permission(permission)) {
			t.Errorf("a grant on an instance gives %s", permission)
		}
	}

	beside := "/instances/" + near[1].String()

	for _, request := range []struct {
		method, path string

		body any
	}{
		{put, "/instances/" + near[0].String() + "/labels", object{"labels": object{"a": "b"}}},
		{post, beside + "/commands", object{"action": "restart"}},
		{get, beside + "/usage", nil},
		{get, beside + "/files", nil},
		{get, beside + "/console/history", nil},
		{put, fmt.Sprintf("/applications/%s/targets/%s", yard.near, yard.live), object{"replicas": 9, "provider": "docker"}},
		{get, "/scopes/" + yard.near.String() + "/entries", nil},
		{get, "/scopes/" + yard.far.String(), nil},
		{post, "/releases", object{"applicationId": yard.near, "environmentId": yard.live}},
		{post, "/secrets", object{"scopeId": yard.near, "name": "x", "value": "y"}},
		{get, "/secrets", nil},
		{get, "/audits", nil},
		{get, "/members", nil},
		{get, "/grants", nil},
		{get, "/agents", nil},
		{post, "/grants", grant(memberID, "user", "viewer", yard.near, nil)},
		{post, "/instance-grants", loan(localID, "viewer", near[0])},
		{get, "/instance-grants", nil},
		{get, "/instance-access-requests", nil},
		{post, "/scopes", object{"parentId": yard.space.RootScopeID, "kind": "group", "slug": "mine", "name": "Mine"}},
	} {
		response := member.Send(t, request.method, yard.prefix+request.path, request.body)

		if response.Status != 403 && response.Status != 404 {
			t.Errorf("%s %s returned %d %s", request.method, request.path, response.Status, response.Body)
		}
	}

	// These reach the instance, which has no agent.
	for _, path := range []string{"/files", "/console/history"} {
		if response := member.Send(t, get, location+path, nil); response.Status == 403 || response.Status == 404 {
			t.Errorf("%s returned %d %s", path, response.Status, response.Body)
		}
	}

	succeed(t, member, 200, get, location+"/usage", nil)
	succeed(t, member, 200, get, yard.prefix+"/transfers", nil)
	succeed(t, member, 200, get, yard.prefix+"/operations", nil)

	// The way to the instance has a name, and nothing beside it does.
	scopes := string(member.Send(t, get, yard.prefix+"/scopes", nil).Body)

	if !strings.Contains(scopes, yard.near.String()) || strings.Contains(scopes, yard.far.String()) {
		t.Errorf("the scopes are %s", scopes)
	}

	me := read[generated.Principal](t, member, "/me").Workspaces

	if len(me) != 1 || len(me[0].Grants) != 0 || len(me[0].InstanceGrants) != 1 ||
		me[0].InstanceGrants[0].InstanceID != near[0] {
		t.Errorf("the member's own access is %+v", me)
	}

	succeed(t, local, 204, remove, grants+"/"+given.ID.String(), nil)
	refuse(t, member, "not_found", get, location, nil)
	refuse(t, member, "not_found", get, yard.prefix, nil)
}

func TestEventsNeedAnApprovedInstance(t *testing.T) {
	yard := newYard(t)
	near := yard.scale(yard.near, 2)
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	outer := yard.group("Outer", object{"includeInstanceIds": near[:1]})
	given := yard.share(memberID, "viewer", outer)

	yard.edit(yard.root, outer, object{"includeInstanceIds": near[1:]})

	opened := openStream(t, yard.control, member, yard.prefix, "")

	for _, instance := range []uuid.UUID{near[1], near[0]} {
		execute(t, yard.control, `INSERT INTO events (workspace_id, type, resource_id, scope_id, environment_id)
			VALUES ($1, 'instance.probed', $2, $3, $4)`, yard.space.ID, instance, yard.near, yard.live)
	}

	event := opened.next(t)

	for event.Type != "instance.probed" {
		event = opened.next(t)
	}

	if *event.ResourceID != near[0] {
		t.Fatal("an instance that waits for approval sent an event")
	}

	succeed(t, yard.root, 204, remove, yard.prefix+"/grants/"+given.ID.String(), nil)
	refuse(t, member, "not_found", get, yard.prefix+"/events", nil)
}

// An explanation reads the same grants as the checks, so it must give the same answer in both directions.
func TestExplanationsAgreeWithChecks(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 3), yard.scale(yard.far, 2)
	inner := yard.group("Inner", object{"includeInstanceIds": []uuid.UUID{near[0], far[0]}})
	body := including(inner)
	body["includeInstanceIds"] = near[1:2]
	outer := yard.group("Outer", body)
	people := map[uuid.UUID]bool{}
	person := func(name string) uuid.UUID {
		_, id := addMember(t, yard.control, yard.root, yard.prefix, name)
		people[id] = true

		return id
	}
	ada, ben, cat, dan := person("ada"), person("ben"), person("cat"), person("dan")

	yard.share(ada, "viewer", outer)
	yard.share(ada, "operator", inner)

	some := grant(ben, "user", "operator", outer, nil)
	some["members"] = object{"instanceIds": near[:1]}

	succeed(t, yard.root, 201, post, yard.prefix+"/grants", some)
	yard.lend(ben, "admin", far[1])
	succeed(t, yard.root, 201, post, yard.prefix+"/grants", grant(ada, "user", "viewer", yard.near, &yard.live))
	succeed(t, yard.root, 201, post, yard.prefix+"/grants", grant(cat, "user", "auditor", yard.space.RootScopeID, nil))
	yard.edit(yard.root, inner, object{"includeInstanceIds": near[2:]})

	instances := slices.Concat(near, far)
	expected := map[access.Pair][]access.Permission{}
	listing := "SELECT EXISTS (SELECT 1 FROM instances i WHERE i.id = $1 AND " +
		access.InstanceClause("i.id", "i.application_id", "i.environment_id", 2) + ")"

	for id := range people {
		ctx := access.Attach(t.Context(), access.Principal{Kind: access.KindUser, ID: id})

		for index, instance := range instances {
			scope := yard.near

			if index >= len(near) {
				scope = yard.far
			}

			held, err := access.Held(ctx, yard.control.Pool, access.Request{
				Workspace: yard.space.ID, Scope: scope, Environment: &yard.live, Instance: instance,
			})

			if err != nil {
				t.Fatal(err)
			}

			if len(held) > 0 {
				expected[access.Pair{Subject: id, Instance: instance}] = held
			}

			for _, permission := range access.Shareable([]string{"admin"}) {
				var listed bool

				row := yard.control.Pool.QueryRow(ctx, listing, instance, id, access.Roles(permission))

				if err := row.Scan(&listed); err != nil || listed != slices.Contains(held, permission) {
					t.Errorf("a list says %v about %s, and the check %v: %v", listed, permission, held, err)
				}
			}
		}
	}

	explain := func(inquiry access.Inquiry) map[access.Pair]access.Finding {
		found := map[access.Pair]access.Finding{}
		inquiry.Workspace = yard.space.ID
		inquiry.Limit = 2

		for {
			page, err := access.Explain(t.Context(), yard.control.Pool, inquiry)

			if err != nil {
				t.Fatal(err)
			}

			for _, finding := range page {
				if _, twice := found[finding.Pair]; twice {
					t.Fatalf("%v appears on two pages", finding.Pair)
				}

				found[finding.Pair] = finding
			}

			if len(page) < inquiry.Limit {
				return found
			}

			inquiry.After = &page[len(page)-1].Pair
		}
	}

	compare := func(what string, inquiry access.Inquiry, within func(access.Pair) bool) {
		found := explain(inquiry)

		for pair, held := range expected {
			if within(pair) && !slices.Equal(found[pair].Permissions, held) {
				t.Errorf("%s: %v is explained with %v, but has %v", what, pair, found[pair].Permissions, held)
			}
		}

		for pair, finding := range found {
			if people[pair.Subject] && (!within(pair) || len(expected[pair]) != len(finding.Permissions)) {
				t.Errorf("%s: %+v should not be there", what, finding)
			}
		}
	}

	for id := range people {
		compare("person", access.Inquiry{Subject: &id}, func(pair access.Pair) bool { return pair.Subject == id })
	}

	for _, instance := range instances {
		compare("instance", access.Inquiry{Instance: &instance}, func(pair access.Pair) bool {
			return pair.Instance == instance
		})
	}

	inside := []uuid.UUID{near[0], near[1], near[2], far[0]}

	compare("group", access.Inquiry{Group: &outer}, func(pair access.Pair) bool {
		return slices.Contains(inside, pair.Instance)
	})

	if len(explain(access.Inquiry{Subject: &dan})) != 0 {
		t.Error("somebody without a grant has findings")
	}

	// Two grants on groups wait for this instance, and one on its application applies.
	pair := access.Pair{Subject: ada, Instance: near[2]}
	reasons := explain(access.Inquiry{Subject: &ada, Instance: &near[2]})[pair].Reasons
	approved := 0

	for _, reason := range reasons {
		switch {
		case reason.State == "approved" && reason.Scope != nil && *reason.Scope == yard.near:
			approved++
		case reason.State != "waiting" || reason.Scope == nil || len(reason.Permissions) == 0:
			t.Errorf("a reason is %+v", reason)
		}
	}

	if len(reasons) != 3 || approved != 1 {
		t.Errorf("the reasons are %+v", reasons)
	}
}
