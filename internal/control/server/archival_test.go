package server_test

import (
	"fmt"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (yard *yard) archive(scope uuid.UUID, body object) generated.Scope {
	yard.Helper()

	return controltest.Expect[generated.Scope](yard.T, yard.root, 200, post, yard.path(scope)+"/archive", body)
}

func (yard *yard) restore(scope uuid.UUID) generated.Scope {
	yard.Helper()

	return controltest.Expect[generated.Scope](yard.T, yard.root, 200, post, yard.path(scope)+"/restore", object{})
}

// erase returns the address that deletes a scope when it is confirmed with this text.
func (yard *yard) erase(scope uuid.UUID, confirmation string) string {
	return yard.path(scope) + "?confirm=" + url.QueryEscape(confirmation)
}

func (yard *yard) paths(query string) []string {
	yard.Helper()

	var paths []string

	for _, scope := range read[generated.ScopePage](yard.T, yard.root, yard.prefix+"/scopes?limit=200"+query).Items {
		if scope.ParentID != nil {
			paths = append(paths, scope.Path)
		}
	}

	slices.Sort(paths)

	return paths
}

func TestArchivingRetiresInstancesAndDeletingKeepsHistory(t *testing.T) {
	yard := newYard(t)
	arcade := yard.group("Arcade", nil)

	yard.move(yard.root, yard.near, arcade)
	yard.scale(yard.near, 2)

	near := yard.path(yard.near)
	target := fmt.Sprintf("%s/applications/%s/targets/%s", yard.prefix, yard.near, yard.live)
	draft := yard.prefix + "/drafts/" + create[generated.Draft](t, yard.root, yard.prefix+"/drafts", object{
		"title": "First",
	}).ID.String()

	succeed(t, yard.root, 200, put, draft+"/changes", object{
		"scopeId": yard.near, "kind": "file", "path": "a.txt", "file": object{"text": "a"},
	})
	succeed(t, yard.root, 200, put, draft+"/changes", object{
		"scopeId": yard.near, "kind": "workload", "path": "workload", "workload": object{"image": "app:1"},
	})
	succeed(t, yard.root, 201, post, draft+"/publish", object{})

	release := create[generated.Release](t, yard.root, yard.prefix+"/releases", object{
		"applicationId": yard.near, "environmentId": yard.live,
	}).ID
	deployment := create[generated.Deployment](t, yard.root, yard.prefix+"/deployments", object{"releaseId": release}).ID

	if covered := read[generated.ScopeArchive](t, yard.root, yard.path(arcade)+"/archive"); covered.Groups != 1 ||
		covered.Applications != 1 || covered.Instances != 2 || len(covered.Violations) != 0 {
		t.Errorf("archiving covers %+v", covered)
	}

	refuse(t, yard.root, "scope_in_use", post, near+"/archive", object{})
	refuse(t, yard.root, "scope_in_use", post, yard.path(arcade)+"/archive", object{})
	refuse(t, yard.root, "root_scope", post, yard.path(yard.space.RootScopeID)+"/archive", object{})
	refuse(t, yard.root, "scope_active", remove, yard.erase(arcade, "arcade"), nil)

	// Whoever may manage scopes and not scale cannot retire anything.
	keeper := yard.custom("keeper", "config.read", "scope.manage")

	refuse(t, keeper, "forbidden", post, near+"/archive", object{"retireInstances": true})

	// The application is archived through its group and returns only with it.
	yard.archive(arcade, object{"retireInstances": true})
	refuse(t, yard.root, "home_archived", post, near+"/restore", object{})
	refuse(t, yard.root, "scope_archived", put, target, object{"replicas": 1, "provider": "docker"})
	refuse(t, yard.root, "scope_archived", post, yard.prefix+"/deployments", object{"releaseId": release})
	refuse(t, yard.root, "scope_archived", post, yard.prefix+"/scopes",
		object{"parentId": arcade, "kind": "application", "slug": "new", "name": "New"})
	refuse(t, yard.root, "scope_archived", patch, yard.path(yard.far), object{"parentId": arcade})
	refuse(t, yard.root, "slug_taken", post, yard.prefix+"/scopes",
		object{"parentId": yard.space.RootScopeID, "kind": "group", "slug": "arcade", "name": "Arcade"})

	if state := read[generated.Target](t, yard.root, target); state.Replicas != 0 {
		t.Errorf("the target is %+v", state)
	}

	if found := yard.paths(""); !slices.Equal(found, []string{"far"}) {
		t.Errorf("the ordinary list is %q", found)
	}

	if found := yard.paths("&archived=true"); !slices.Equal(found, []string{"arcade", "arcade/near", "far"}) {
		t.Errorf("the list with archived scopes is %q", found)
	}

	if found := read[generated.TargetPage](t, yard.root, yard.prefix+"/targets").Items; len(found) != 0 {
		t.Errorf("the targets are %+v", found)
	}

	eventually(t, "the removal of every instance", func() bool {
		return read[generated.ScopeArchive](t, yard.root, yard.path(arcade)+"/archive").Instances == 0
	})
	eventually(t, "the end of the deployment", func() bool {
		found := read[generated.Deployment](t, yard.root, yard.prefix+"/deployments/"+deployment.String())

		return found.State == "cancelled"
	})

	refuse(t, yard.root, "confirmation_mismatch", remove, yard.erase(arcade, "Arcade"), nil)
	succeed(t, yard.root, 201, post, yard.prefix+"/grants",
		grant(read[generated.Principal](t, yard.root, "/me").ID, "user", "viewer", yard.near, nil))
	succeed(t, yard.root, 204, remove, yard.erase(arcade, "arcade"), nil)
	refuse(t, yard.root, "scope_deleted", remove, yard.erase(arcade, "arcade"), nil)
	refuse(t, yard.root, "scope_deleted", post, yard.path(arcade)+"/restore", object{})

	// Its name and place stay readable with everything that happened, and its slug is free.
	tombstone := read[generated.Scope](t, yard.root, near)

	if tombstone.DeletedAt == nil || tombstone.Path != "arcade/near" || tombstone.Name != "near" {
		t.Errorf("the record of the application is %+v", tombstone)
	}

	replacement := yard.group("Arcade", nil)

	if found := yard.paths("&deleted=true"); !slices.Equal(found, []string{"arcade", "arcade", "arcade/near", "far"}) {
		t.Errorf("the list with deleted scopes is %q", found)
	}

	if found := yard.paths("&archived=true"); !slices.Equal(found, []string{"arcade", "far"}) {
		t.Errorf("the list with archived scopes is %q", found)
	}

	read[generated.Release](t, yard.root, yard.prefix+"/releases/"+release.String())

	// The move was the first revision.
	effective := read[generated.Effective](t, yard.root, fmt.Sprintf(
		"%s/applications/%s/effective?environmentId=%s&revision=2", yard.prefix, yard.near, yard.live,
	))

	if len(effective.Files) != 1 {
		t.Errorf("revision 2 has %d files", len(effective.Files))
	}

	const actions = `SELECT count(*) FROM audits WHERE scope_id = $1 AND action = $2 AND outcome = 'succeeded'`

	for action, scope := range map[string]uuid.UUID{
		"scope.archived": arcade, "scope.deleted": arcade, "target.updated": yard.near, "deployment.cancelled": yard.near,
	} {
		if count(t, yard.control, actions, scope, action) == 0 {
			t.Errorf("%s was not audited", action)
		}
	}

	if count(t, yard.control, "SELECT count(*) FROM grants WHERE scope_id = $1", yard.near) != 0 {
		t.Error("a grant on the deleted application remains")
	}

	succeed(t, yard.root, 200, post, yard.path(replacement)+"/archive", object{})
}

// Scaling up and archiving at the same moment must never leave an archived application that wants instances.
func TestArchivingAndScalingTakeTurns(t *testing.T) {
	yard := newYard(t)
	target := fmt.Sprintf("%s/applications/%s/targets/%s", yard.prefix, yard.near, yard.live)

	for round := range 6 {
		succeed(t, yard.root, 200, put, target, object{"replicas": 0, "provider": "docker"})
		eventually(t, "the removal of every instance", func() bool {
			return count(t, yard.control, "SELECT count(*) FROM instances WHERE removed_at IS NULL") == 0
		})

		var scaled, archived int
		var group sync.WaitGroup

		group.Go(func() {
			scaled = yard.root.Send(t, put, target, object{"replicas": 1, "provider": "docker"}).Status
		})
		group.Go(func() {
			archived = yard.root.Send(t, post, yard.path(yard.near)+"/archive", object{}).Status
		})
		group.Wait()

		if (scaled == 200) == (archived == 200) {
			t.Fatalf("round %d: scaling returned %d and archiving %d", round, scaled, archived)
		}

		if archived == 200 {
			yard.restore(yard.near)
		}
	}
}

func TestArchivedGroupsGiveNoAccessToWhatTheyInclude(t *testing.T) {
	yard := newYard(t)
	far := yard.scale(yard.far, 1)
	inner := yard.group("Inner", object{"includeInstanceIds": far})
	outer := yard.group("Outer", including(inner))
	viewer, viewerID := addMember(t, yard.control, yard.root, yard.prefix, "viewer")

	yard.share(viewerID, "viewer", outer)
	yard.holds(viewer, "before", far...)
	yard.archive(inner, object{})
	yard.holds(viewer, "while the inner group is archived")

	contents := yard.contents(yard.root, outer)

	if contents.Instances != 0 || contents.IncludedApplications != 0 {
		t.Errorf("the outer group is %+v", contents)
	}

	members := read[generated.GroupMemberPage](t, yard.root, yard.path(outer)+"/members").Items

	if len(members) != 0 {
		t.Errorf("the members are %+v", members)
	}

	refuse(t, yard.root, "scope_archived", patch, yard.path(yard.group("Third", nil))+"/contents",
		object{"version": 1, "includeScopes": including(inner)["includeScopes"]})
	refuse(t, yard.root, "scope_archived", patch, yard.path(inner)+"/contents",
		object{"version": 2, "removeInstanceIds": far})

	// The inclusions return, and the access they give is approved again.
	yard.restore(inner)
	yard.holds(viewer, "after the restoration")
	yard.approve()
	yard.holds(viewer, "after another approval", far...)

	yard.archive(outer, object{})
	yard.holds(viewer, "while the outer group is archived")
	yard.restore(outer)
}

func TestRestoringAGroupLeavesWhatWasArchivedBefore(t *testing.T) {
	yard := newYard(t)
	arcade := yard.group("Arcade", nil)

	yard.move(yard.root, yard.near, arcade)
	yard.move(yard.root, yard.far, arcade)
	yard.archive(yard.near, object{})
	yard.archive(arcade, object{})
	refuse(t, yard.root, "home_archived", post, yard.path(yard.near)+"/restore", object{})
	yard.restore(arcade)

	if found := yard.paths(""); !slices.Equal(found, []string{"arcade", "arcade/far"}) {
		t.Errorf("the list is %q", found)
	}

	yard.restore(yard.near)
}

func TestManagingGroupsAllowsRemovingOnlyEmptyOnes(t *testing.T) {
	yard := newYard(t)
	keeper := yard.custom("keeper", "config.read", "group.manage")
	reader := yard.custom("reader", "config.read")
	arcade := yard.group("Arcade", nil)
	empty := yard.group("Empty", nil)

	yard.move(yard.root, yard.near, arcade)
	refuse(t, keeper, "forbidden", post, yard.path(arcade)+"/archive", object{})
	refuse(t, keeper, "forbidden", post, yard.path(yard.far)+"/archive", object{})
	refuse(t, reader, "forbidden", post, yard.path(empty)+"/archive", object{})
	succeed(t, keeper, 200, post, yard.path(empty)+"/archive", object{})
	refuse(t, reader, "forbidden", remove, yard.erase(empty, "empty"), nil)
	succeed(t, keeper, 200, post, yard.path(empty)+"/restore", object{})
	succeed(t, keeper, 200, post, yard.path(empty)+"/archive", object{})
	succeed(t, keeper, 204, remove, yard.erase(empty, "empty"), nil)
}

func TestScopeArchivalMigrationMovesBothWays(t *testing.T) {
	const before, after = 149, 180

	yard := newYard(t)
	first := yard.group("Arcade", nil)

	yard.archive(first, object{})
	succeed(t, yard.root, 204, remove, yard.erase(first, "arcade"), nil)
	yard.archive(yard.group("Arcade", nil), object{})

	yard.control.Stop()

	move := databasetest.Migrations(t, yard.control.Pool, goose.MaxVersion)

	move(before, false)

	const kept = "SELECT count(*) FROM scopes WHERE parent_id IS NOT NULL AND (slug LIKE 'deleted-%' OR slug = 'arcade')"

	if count(t, yard.control, kept) != 2 {
		t.Error("a downgrade lost an archived or deleted scope")
	}

	move(after, true)

	const active = "SELECT count(*) FROM scopes WHERE parent_id IS NOT NULL AND archived_at IS NULL"

	if found := count(t, yard.control, active); found != 4 {
		t.Errorf("after another upgrade %d scopes are active, want 4", found)
	}
}
