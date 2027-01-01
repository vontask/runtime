package governance_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// A group's activity covers itself, what lives in it, and what it includes, and never more than the reader may read.
func TestGroupActivityFollowsMembership(t *testing.T) {
	f := newFixture(t)
	near, far := f.provision(t, f.app), f.provision(t, f.far)
	asia := f.scope(t, f.base, "group", "asia")
	inner := f.scope(t, asia, "application", "inner")
	contents := f.prefix + "/scopes/" + asia.String() + "/contents"
	label := func(instance uuid.UUID, value string) {
		t.Helper()
		expect[any](t, f.root, 200, put, f.prefix+"/instances/"+instance.String()+"/labels", object{"labels": object{"mark": value}})
	}
	aim := func(application, environment uuid.UUID) {
		t.Helper()
		expect[any](t, f.root, 200, put, f.prefix+"/applications/"+application.String()+"/targets/"+environment.String(),
			object{"replicas": 0, "provider": "docker"})
	}

	// Of the application, only production is included. Of the other one, only an instance.
	expect[any](t, f.root, 200, patch, contents, object{
		"version": 1, "includeInstanceIds": []uuid.UUID{far},
		"includeScopes": []object{{"scopeId": f.app, "environmentIds": []uuid.UUID{f.production}}},
	})
	label(near, "near")
	label(far, "far")
	aim(f.app, f.production)
	aim(inner, f.preview)

	type entry struct {
		action string
		about  uuid.UUID
	}
	read := func(caller *person, query string) []entry {
		t.Helper()

		var found []entry

		for _, item := range expect[generated.AuditPage](t, caller, 200, get, f.prefix+"/audit?limit=200&"+query, nil).Items {
			about := item.ScopeID

			if item.ResourceKind == "instance" {
				about = *item.ResourceID
			}

			found = append(found, entry{item.Action, about})
		}

		return found
	}
	group := "groupId=" + asia.String()
	found := read(f.root, group)
	has := func(action string, about uuid.UUID) bool { return slices.Contains(found, entry{action, about}) }

	if !has("group.updated", asia) || !has("scope.created", inner) || !has("target.updated", inner) ||
		!has("target.updated", f.app) || !has("instance.labelled", far) {
		t.Fatalf("something is missing: %v", found)
	}

	for _, item := range found {
		if item.about == near || item.about == f.right || item.about == f.left || item.about == f.far || item.about == f.base {
			t.Fatalf("%v does not concern the group", item)
		}
	}

	// The preview target of the application was set before, and is not a member.
	if count := len(slices.DeleteFunc(slices.Clone(found), func(item entry) bool { return item.about != f.app })); count != 1 {
		t.Fatalf("%d records of the application, want those of production", count)
	}

	if single := read(f.root, "instanceId="+near.String()); len(single) == 0 || slices.ContainsFunc(single, func(item entry) bool {
		return item.about != near
	}) {
		t.Fatalf("an instance's own activity is %v", single)
	}

	// Seeing the group does not reveal the activity of members elsewhere.
	inside := f.member(t, "ida", "auditor", asia, nil)
	found = read(inside, group)

	if !has("group.updated", asia) || !has("target.updated", inner) || has("target.updated", f.app) || has("instance.labelled", far) {
		t.Fatalf("a reader of the group alone sees %v", found)
	}

	outside := f.member(t, "olaf", "auditor", f.left, nil)
	refuse(t, outside, "not_found", get, f.prefix+"/audit?"+group, nil)
	refuse(t, outside, "not_found", post, f.prefix+"/audit/export?"+group, nil)
	refuse(t, f.member(t, "vic", "viewer", f.base, nil), "forbidden", get, f.prefix+"/audit?"+group, nil)

	// Both filters together select what concerns the instance as a member.
	if both := read(f.root, group+"&instanceId="+far.String()); len(both) == 0 || both[0].about != far {
		t.Fatalf("the member's activity is %v", both)
	}

	if both := read(f.root, group+"&instanceId="+near.String()); len(both) != 0 {
		t.Fatalf("an instance outside the group has %v", both)
	}

	refuse(t, f.root, "invalid_request", get, f.prefix+"/audit?groupId="+f.app.String(), nil)

	// An export selects the same records and says that it is a part.
	var exported string

	await(t, "the records are sealed", 30*time.Second, func() bool {
		exported = string(f.root.Send(t, post, f.prefix+"/audit/export?"+group, nil).Body)

		return strings.Contains(exported, `"instance.labelled"`) && strings.Contains(exported, inner.String())
	})

	if strings.Contains(exported, near.String()) || !strings.Contains(exported, `"complete":false`) {
		t.Fatalf("exported %s", exported)
	}
}
