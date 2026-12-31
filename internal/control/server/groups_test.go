package server_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// yard is a workspace with two applications whose instances come from their targets, as in production.
type yard struct {
	*testing.T

	control *controltest.Control
	root    *controltest.Caller
	space   generated.Workspace
	prefix  string

	near, far, live uuid.UUID
}

func newYard(t *testing.T) *yard {
	t.Helper()

	control := controltest.Start(t)
	root := control.Setup(t)
	space, prefix := controltest.Tenant(t, root, "main")

	return &yard{
		T: t, control: control, root: root, space: space, prefix: prefix,
		near: addScope(t, root, prefix, space.RootScopeID, "application", "near").ID,
		far:  addScope(t, root, prefix, space.RootScopeID, "application", "far").ID,
		live: addEnvironment(t, root, prefix, "live").ID,
	}
}

// scale sets the number of instances of an application, waits for them, and returns them in order.
func (yard *yard) scale(application uuid.UUID, replicas int) []uuid.UUID {
	yard.Helper()

	target := fmt.Sprintf("%s/applications/%s/targets/%s", yard.prefix, application, yard.live)

	succeed(yard.T, yard.root, 200, put, target, object{"replicas": replicas, "provider": "docker"})

	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		rows, err := yard.control.Pool.Query(yard.Context(), `
			SELECT id FROM instances WHERE application_id = $1 AND removed_at IS NULL ORDER BY ordinal`, application)

		if err != nil {
			yard.Fatal(err)
		}

		found, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

		if err != nil {
			yard.Fatal(err)
		}

		if len(found) == replicas {
			return found
		}

		if time.Now().After(deadline) {
			yard.Fatalf("there are %d instances, want %d", len(found), replicas)
		}
	}
}

// group creates a group in the root and changes its contents.
func (yard *yard) group(name string, body object) uuid.UUID {
	yard.Helper()

	slug := strings.ReplaceAll(strings.ToLower(name), " ", "-")
	id := addScope(yard.T, yard.root, yard.prefix, yard.space.RootScopeID, "group", slug).ID

	if body != nil {
		yard.edit(yard.root, id, body)
	}

	return id
}

func (yard *yard) path(scope uuid.UUID) string { return yard.prefix + "/scopes/" + scope.String() }

func (yard *yard) contents(caller *controltest.Caller, group uuid.UUID) generated.GroupContents {
	yard.Helper()

	return read[generated.GroupContents](yard.T, caller, yard.path(group)+"/contents")
}

// versioned completes a change with the version that the group has now.
func (yard *yard) versioned(group uuid.UUID, body object) object {
	yard.Helper()

	body["version"] = yard.contents(yard.root, group).Version

	return body
}

func (yard *yard) edit(caller *controltest.Caller, group uuid.UUID, body object) {
	yard.Helper()

	succeed(yard.T, caller, 200, patch, yard.path(group)+"/contents", yard.versioned(group, body))
}

func (yard *yard) widens(caller *controltest.Caller, group uuid.UUID, body object) {
	yard.Helper()

	refuse(yard.T, caller, "access_widened", patch, yard.path(group)+"/contents", yard.versioned(group, body))
}

func (yard *yard) move(caller *controltest.Caller, scope uuid.UUID, home uuid.UUID) {
	yard.Helper()

	succeed(yard.T, caller, 200, patch, yard.path(scope), object{"parentId": home})
}

func (yard *yard) instances(caller *controltest.Caller, group uuid.UUID) generated.GroupInstancePage {
	yard.Helper()

	return read[generated.GroupInstancePage](yard.T, caller, yard.path(group)+"/instances?limit=200")
}

func eventually(t *testing.T, what string, reached func() bool) {
	t.Helper()

	for deadline := time.Now().Add(20 * time.Second); !reached(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
	}
}

func including(scopes ...uuid.UUID) object {
	items := make([]object, len(scopes))

	for index, scope := range scopes {
		items[index] = object{"scopeId": scope}
	}

	return object{"includeScopes": items}
}

func (yard *yard) label(caller *controltest.Caller, instance uuid.UUID, labels object) {
	yard.Helper()

	succeed(yard.T, caller, 200, put, yard.prefix+"/instances/"+instance.String()+"/labels", object{"labels": labels})
}

// share gives a role on a group and everything it includes now.
func (yard *yard) share(subject uuid.UUID, role string, group uuid.UUID) generated.Grant {
	yard.Helper()

	return create[generated.Grant](yard.T, yard.root, yard.prefix+"/grants", grant(subject, "user", role, group, nil))
}

// lend gives a role on one instance.
func (yard *yard) lend(subject uuid.UUID, role string, instance uuid.UUID) generated.InstanceGrant {
	yard.Helper()

	return create[generated.InstanceGrant](yard.T, yard.root, yard.prefix+"/instance-grants", loan(subject, role, instance))
}

func loan(subject uuid.UUID, role string, instance uuid.UUID) object {
	return object{"subjectKind": "user", "subjectId": subject, "role": role, "instanceId": instance}
}

// custom returns somebody with exactly these permissions in the whole workspace.
func (yard *yard) custom(name string, permissions ...string) *controltest.Caller {
	yard.Helper()

	caller, id := addMember(yard.T, yard.control, yard.root, yard.prefix, name)
	role := create[generated.RoleDefinition](yard.T, yard.root, yard.prefix+"/roles", object{
		"name": name, "permissions": permissions,
	})
	body := grant(id, "user", "custom", yard.space.RootScopeID, nil)
	body["roleId"] = role.ID

	succeed(yard.T, yard.root, 201, post, yard.prefix+"/grants", body)

	return caller
}

// holds fails the test unless the caller can read exactly these instances, by every way to read them.
func (yard *yard) holds(caller *controltest.Caller, what string, wanted ...uuid.UUID) {
	yard.Helper()

	everything := read[generated.InstancePage](yard.T, yard.root, yard.prefix+"/instances?limit=200").Items
	listed := string(caller.Send(yard.T, get, yard.prefix+"/instances?limit=200", nil).Body)

	for _, instance := range everything {
		expected := slices.Contains(wanted, instance.ID)

		for _, path := range []string{"", "/crashes"} {
			status := caller.Send(yard.T, get, yard.prefix+"/instances/"+instance.ID.String()+path, nil).Status

			if expected && status != 200 || !expected && status != 404 {
				yard.Errorf("%s: reading %s%s returned %d", what, instance.Name, path, status)
			}
		}

		if strings.Contains(listed, instance.ID.String()) != expected {
			yard.Errorf("%s: the list is wrong about %s: %s", what, instance.Name, listed)
		}
	}
}

func (yard *yard) requests(caller *controltest.Caller) []generated.InstanceAccessRequest {
	yard.Helper()

	return read[generated.InstanceAccessRequestPage](yard.T, caller, yard.prefix+"/instance-access-requests").Items
}

// approval names every request that waits.
func (yard *yard) approval() object {
	yard.Helper()

	items := []object{}

	for _, request := range yard.requests(yard.root) {
		items = append(items, object{"requestId": request.ID})
	}

	return object{"items": items}
}

func (yard *yard) approve() {
	yard.Helper()

	succeed(yard.T, yard.root, 200, post, yard.prefix+"/instance-access-requests/approve", yard.approval())
}

// swift fails the test when something takes longer than a person would accept.
func swift(t *testing.T, what string, work func()) {
	t.Helper()

	began := time.Now()

	work()

	elapsed := time.Since(began)

	t.Logf("%s took %s", what, elapsed)

	if elapsed > 3*time.Second {
		t.Errorf("%s was too slow", what)
	}
}

// weave stores a graph of groups whose edges are inclusions, or homes where home says so.
func (yard *yard) weave(name string, count int, edges [][2]int, home func(edge [2]int) bool) []uuid.UUID {
	yard.Helper()

	ids := make([]uuid.UUID, count)
	parents := make([]int, count)
	lineages := make([][]uuid.UUID, count)

	for index := range ids {
		ids[index] = uuid.New()
		parents[index] = -1
	}

	var groups, members []uuid.UUID

	for _, edge := range edges {
		if home(edge) {
			parents[edge[1]] = edge[0]
		} else {
			groups = append(groups, ids[edge[0]])
			members = append(members, ids[edge[1]])
		}
	}

	for index, id := range ids {
		parent := yard.space.RootScopeID
		lineages[index] = []uuid.UUID{parent}

		if above := parents[index]; above >= 0 {
			parent = ids[above]
			lineages[index] = lineages[above]
		}

		lineages[index] = append(slices.Clone(lineages[index]), id)
		slug := fmt.Sprintf("%s-%04d", name, index)

		execute(yard.T, yard.control, `INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
			VALUES ($1, $2, $3, 'group', $4, $4, $5)`, id, yard.space.ID, parent, slug, lineages[index])
	}

	execute(yard.T, yard.control, `INSERT INTO scope_inclusions (workspace_id, group_id, member_id)
		SELECT $1, g, m FROM unnest($2::uuid[], $3::uuid[]) AS r (g, m)`, yard.space.ID, groups, members)

	return ids
}

func TestLargeGroupGraphsResolveQuickly(t *testing.T) {
	const depth, levels, width = 400, 120, 3

	yard := newYard(t)
	instances := yard.scale(yard.near, 2)
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")

	var chain, ladder [][2]int

	for index := range depth - 1 {
		chain = append(chain, [2]int{index, index + 1})
	}

	// Every group contains every group of the next level, which makes more than 3^118 paths.
	for level := range levels - 1 {
		for from := range width {
			for to := range width {
				ladder = append(ladder, [2]int{level*width + from, (level+1)*width + to})
			}
		}
	}

	never := func([2]int) bool { return false }

	for name, graph := range map[string]struct {
		groups, steps int

		edges [][2]int

		home func([2]int) bool
	}{
		"deep":  {depth, depth, chain, never},
		"homes": {depth, depth, chain, func([2]int) bool { return true }},
		"mixed": {depth, depth, chain, func(edge [2]int) bool { return edge[0]%2 == 0 }},
		"dense": {levels * width, levels, ladder, func(edge [2]int) bool { return edge[0]%width == edge[1]%width }},
	} {
		t.Run(name, func(t *testing.T) {
			ids := yard.weave(name, graph.groups, graph.edges, graph.home)
			top, bottom := ids[0], ids[len(ids)-1]
			given := yard.share(memberID, "viewer", top)
			path := yard.path(bottom) + "/contents"

			swift(t, "including an instance at the bottom", func() {
				yard.edit(yard.root, bottom, object{"includeInstanceIds": instances[:1]})
			})
			swift(t, "a preview", func() {
				preview := controltest.Expect[generated.GroupPreview](t, yard.root, 200, post, path+"/preview",
					object{"version": 2, "includeInstanceIds": instances[1:]})

				if len(preview.Grants) != 1 || preview.Grants[0].Waiting != 1 || len(preview.Groups) < graph.steps {
					t.Errorf("the preview shows %d groups and %+v", len(preview.Groups), preview.Grants)
				}
			})
			swift(t, "resolving", func() {
				if found := yard.instances(yard.root, top); len(found.Items) != 1 || found.Items[0].InstanceID != instances[0] {
					t.Errorf("the instances are %+v", found.Items)
				}
			})
			swift(t, "explaining", func() {
				reason := read[generated.GroupProvenance](t, yard.root, yard.path(top)+"/instances/"+instances[0].String())

				if len(reason.Path) != graph.steps || reason.Path[0].ID != top || reason.Path[graph.steps-1].ID != bottom {
					t.Errorf("the path has %d steps, want %d", len(reason.Path), graph.steps)
				}

				if len(reason.Reasons) != 1 || !reason.Reasons[0].Included || reason.Reasons[0].Matched {
					t.Errorf("the reasons are %+v", reason.Reasons)
				}
			})
			swift(t, "reading and listing", func() {
				if found := yard.contents(yard.root, top); found.Instances != 1 || found.Waiting != 1 || !found.Included {
					t.Errorf("the group is %+v", found)
				}

				read[generated.GroupMemberPage](t, yard.root, yard.path(yard.space.RootScopeID)+"/members")
			})
			swift(t, "refusing a circle", func() {
				body := including(top)
				body["version"] = 2
				refusal := refuse(t, yard.root, "scope_cycle", patch, path, body)

				if path, _ := (*refusal.Details)["path"].([]any); len(path) != graph.steps+1 {
					t.Errorf("the circle has %d steps", len(path))
				}

				refuse(t, yard.root, "scope_cycle", patch, yard.path(top), object{"parentId": bottom})
			})

			yard.holds(member, "waiting")
			yard.approve()
			yard.holds(member, "approved", instances[0])

			swift(t, "moving the top", func() {
				yard.move(yard.root, top, yard.group("Shelf "+name, nil))
			})
			swift(t, "removing the instance", func() {
				yard.edit(yard.root, bottom, object{"removeInstanceIds": instances[:1]})
			})

			yard.holds(member, "removed")
			succeed(t, yard.root, 204, remove, yard.prefix+"/grants/"+given.ID.String(), nil)
		})
	}
}

func TestHomesAndInclusionsNeverFormACircle(t *testing.T) {
	yard := newYard(t)
	first, second, third := yard.group("First", nil), yard.group("Second", nil), yard.group("Third", nil)

	yard.edit(yard.root, first, including(second))
	yard.move(yard.root, third, second)

	names := func(refusal generated.ErrorDetail) []string {
		var found []string

		for _, step := range (*refusal.Details)["path"].([]any) {
			found = append(found, step.(object)["name"].(string))
		}

		return found
	}

	refuse(t, yard.root, "scope_cycle", patch, yard.path(first)+"/contents", yard.versioned(first, including(first)))

	included := refuse(t, yard.root, "scope_cycle", patch, yard.path(third)+"/contents",
		yard.versioned(third, including(first)))

	if found := names(included); !slices.Equal(found, []string{"third", "first", "second", "third"}) {
		t.Fatalf("the circle is %v", found)
	}

	// A move closes the same circle.
	moved := refuse(t, yard.root, "scope_cycle", patch, yard.path(first), object{"parentId": third})

	if found := names(moved); !slices.Equal(found, []string{"first", "second", "third", "first"}) {
		t.Fatalf("the circle is %v", found)
	}

	refuse(t, yard.root, "scope_cycle", patch, yard.path(second), object{"parentId": third})

	// The refused changes left nothing behind, and each is possible once the circle is gone.
	yard.edit(yard.root, first, object{"removeScopeIds": []uuid.UUID{second}})
	yard.edit(yard.root, third, including(first))
	refuse(t, yard.root, "already_home", patch, yard.path(second)+"/contents", yard.versioned(second, including(third)))
	refuse(t, yard.root, "root_scope", patch, yard.path(second)+"/contents",
		yard.versioned(second, including(yard.space.RootScopeID)))

	// Including and moving at the same time cannot close a circle together either.
	for round := range 15 {
		var sides [3]uuid.UUID

		for index := range sides {
			sides[index] = yard.group(fmt.Sprintf("Side %d of %d", index, round), nil)
		}

		var group sync.WaitGroup

		statuses := make([]int, len(sides))

		for index := range sides {
			group.Go(func() {
				next := sides[(index+1)%len(sides)]
				body := including(next)
				body["version"] = 1
				method, path := patch, yard.path(sides[index])+"/contents"

				if (index+round)%2 == 0 {
					path, body = yard.path(next), object{"parentId": sides[index]}
				}

				response := yard.root.Send(t, method, path, body)
				statuses[index] = response.Status

				if response.Status != 200 && !strings.Contains(string(response.Body), "scope_cycle") {
					t.Errorf("a change returned %d %s", response.Status, response.Body)
				}
			})
		}

		group.Wait()
		slices.Sort(statuses)

		if !slices.Equal(statuses, []int{200, 200, 409}) {
			t.Fatalf("round %d returned %v", round, statuses)
		}
	}
}

func TestGroupsExplainEveryWay(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 2), yard.scale(yard.far, 1)

	yard.label(yard.root, near[0], object{"tier": "gold", "mode": "survival"})

	rule := yard.group("Rule", object{"rule": object{"labels": object{"tier": "gold"}}, "includeInstanceIds": near[:1]})
	inner := yard.group("Inner", including(rule))
	body := including(inner, rule)
	body["rule"] = object{
		"applicationIds": []uuid.UUID{yard.far}, "environmentIds": []uuid.UUID{yard.live}, "providers": []string{"docker"},
	}
	outer := yard.group("Outer", body)
	found := yard.instances(yard.root, outer)

	if len(found.Items) != 2 || found.Incomplete {
		t.Fatalf("the instances are %+v", found)
	}

	explained := read[generated.GroupProvenance](t, yard.root, yard.path(outer)+"/instances/"+near[0].String())

	if len(explained.Reasons) != 1 || !explained.Reasons[0].Included || !explained.Reasons[0].Matched {
		t.Errorf("the reasons are %+v", explained.Reasons)
	}

	if len(explained.Edges) != 3 || len(explained.Scopes) != 3 {
		t.Errorf("the graph is %+v", explained)
	}

	if len(explained.Path) != 2 || explained.Path[1].ID != rule {
		t.Errorf("the shortest path is %+v", explained.Path)
	}

	refuse(t, yard.root, "not_found", get, yard.path(outer)+"/instances/"+near[1].String(), nil)

	// Somebody who reads one application learns that there is more, and not what.
	viewer, viewerID := addMember(t, yard.control, yard.root, yard.prefix, "viewer")

	succeed(t, yard.root, 201, post, yard.prefix+"/grants", grant(viewerID, "user", "viewer", yard.near, nil))
	refuse(t, viewer, "not_found", get, yard.path(outer)+"/contents", nil)

	other := grant(viewerID, "user", "viewer", outer, nil)
	other["included"] = "none"

	succeed(t, yard.root, 201, post, yard.prefix+"/grants", other)

	if partial := yard.instances(viewer, outer); len(partial.Items) != 1 || !partial.Incomplete {
		t.Errorf("a viewer of one application gets %+v", partial)
	}

	for _, path := range []string{"/contents", "/members", "/instances", "/instances/" + near[0].String()} {
		response := viewer.Send(t, get, yard.path(outer)+path, nil)

		if response.Status != 200 {
			t.Errorf("%s returned %d %s", path, response.Status, response.Body)
		}

		for _, hidden := range []uuid.UUID{far[0], yard.far, inner, rule} {
			if strings.Contains(string(response.Body), hidden.String()) {
				t.Errorf("%s names something that the viewer cannot see: %s", path, response.Body)
			}
		}
	}

	if group := yard.contents(viewer, outer); group.Instances != 1 || !group.Incomplete {
		t.Errorf("the viewer sees %+v", group)
	}

	refuse(t, viewer, "not_found", get, yard.path(outer)+"/instances/"+far[0].String(), nil)

	refusal := refuse(t, yard.root, "group_in_use", remove, yard.path(rule), nil)

	if groups, _ := (*refusal.Details)["groups"].([]any); len(groups) != 2 {
		t.Errorf("the refusal names %+v", refusal.Details)
	}

	// The grant still names the outer group.
	refuse(t, yard.root, "group_in_use", remove, yard.path(outer), nil)
	succeed(t, yard.root, 204, remove, yard.path(yard.group("Unused", object{"includeInstanceIds": far})), nil)
	refuse(t, yard.root, "root_scope", remove, yard.path(yard.space.RootScopeID), nil)
	refuse(t, yard.root, "group_required", remove, yard.path(yard.near), nil)
}

func TestGroupListsWhatLivesThereAndWhatIsIncluded(t *testing.T) {
	yard := newYard(t)
	near, far := yard.scale(yard.near, 2), yard.scale(yard.far, 1)
	practice, tournaments := yard.group("Practice", nil), yard.group("Tournaments", nil)
	other := addEnvironment(t, yard.root, yard.prefix, "other").ID

	yard.move(yard.root, yard.near, practice)

	plain := yard.contents(yard.root, practice)

	if plain.Included || plain.HomeApplications != 1 || plain.IncludedApplications != 0 || plain.Instances != 2 {
		t.Errorf("an ordinary group is %+v", plain)
	}

	yard.edit(yard.root, practice, object{"includeInstanceIds": far})
	yard.edit(yard.root, tournaments, object{"includeScopes": []object{
		{"scopeId": practice}, {"scopeId": yard.far, "environmentIds": []uuid.UUID{other}},
	}})

	contents := yard.contents(yard.root, tournaments)

	if contents.HomeApplications != 0 || contents.IncludedApplications != 2 || contents.Instances != 3 {
		t.Errorf("the group is %+v", contents)
	}

	var members []string

	for cursor := ""; ; {
		page := read[generated.GroupMemberPage](t, yard.root, yard.path(practice)+"/members?limit=1"+cursor)

		for _, item := range page.Items {
			members = append(members, fmt.Sprint(item.Relation, " ", item.Kind, " ", item.Name != "", " ", item.Instances))
		}

		if page.NextCursor == nil {
			break
		}

		cursor = "&cursor=" + *page.NextCursor
	}

	if !slices.Equal(members, []string{"home application true 2", "included instance true 1"}) {
		t.Errorf("the members are %q", members)
	}

	listed := read[generated.GroupMemberPage](t, yard.root, yard.path(tournaments)+"/members?relation=included").Items

	if len(listed) != 2 || listed[0].ID != practice || !listed[0].Expandable || listed[0].Instances != 3 ||
		listed[0].Home == nil || listed[0].Home.Kind != "root" || listed[1].Instances != 0 || listed[1].EnvironmentIds == nil {
		t.Errorf("the included members are %+v", listed)
	}

	groups := read[generated.IncludingGroupPage](t, yard.root, yard.path(yard.far)+"/groups").Items

	if len(groups) != 1 || groups[0].Group.ID != tournaments || groups[0].Matched {
		t.Errorf("the application is also in %+v", groups)
	}

	// A later instance in a chosen environment belongs to the group, and one elsewhere does not.
	target := yard.prefix + "/applications/" + yard.far.String() + "/targets/" + other.String()

	succeed(t, yard.root, 200, put, target, object{"replicas": 1, "provider": "docker"})
	eventually(t, "the new instance", func() bool { return yard.contents(yard.root, tournaments).Instances == 4 })

	explained := read[generated.GroupProvenance](t, yard.root, yard.path(tournaments)+"/instances/"+near[0].String())

	if len(explained.Path) != 3 || explained.Path[2].ID != yard.near || !explained.Reasons[0].Home {
		t.Errorf("the way to the instance is %+v", explained)
	}
}

// Including something changes neither what is configured nor who may read or change it.
func TestInclusionKeepsConfigurationApart(t *testing.T) {
	yard := newYard(t)
	instance := yard.scale(yard.near, 1)[0]
	group := yard.group("Tournaments", nil)
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	change := func(scope uuid.UUID, text string) {
		draft := yard.prefix + "/drafts/" + create[generated.Draft](t, yard.root, yard.prefix+"/drafts", object{
			"title": "Change",
		}).ID.String()

		succeed(t, yard.root, 200, put, draft+"/changes", object{
			"scopeId": scope, "kind": "file", "path": "a.txt", "file": object{"text": text},
		})
		succeed(t, yard.root, 201, post, draft+"/publish", object{})
	}
	release := func() string {
		return create[generated.Release](t, yard.root, yard.prefix+"/releases", object{
			"applicationId": yard.near, "environmentId": yard.live,
		}).Digest
	}

	change(yard.space.RootScopeID, "root")
	yard.share(memberID, "admin", group)

	version := read[generated.Workspace](t, yard.root, yard.prefix).Revision
	before := release()

	yard.edit(yard.root, group, including(yard.near))

	if read[generated.Workspace](t, yard.root, yard.prefix).Revision != version {
		t.Error("including an application published a revision")
	}

	yard.approve()
	change(group, "group")

	if release() != before {
		t.Error("the release of an included application has settings of the group")
	}

	yard.holds(member, "included", instance)

	scope := yard.near.String()

	for _, request := range []struct {
		method, path string

		body any
	}{
		{get, "/scopes/" + scope + "/entries", nil},
		{post, "/secrets", object{"scopeId": scope, "name": "x", "value": "y"}},
		{post, "/releases", object{"applicationId": scope, "environmentId": yard.live}},
		{put, fmt.Sprintf("/applications/%s/targets/%s", scope, yard.live), object{"replicas": 9, "provider": "docker"}},
		{post, fmt.Sprintf("/applications/%s/targets/%s/restart", scope, yard.live), nil},
		{patch, "/scopes/" + scope, object{"name": "Mine"}},
		{post, "/grants", grant(memberID, "user", "viewer", yard.near, nil)},
	} {
		response := member.Send(t, request.method, yard.prefix+request.path, request.body)

		if response.Status != 403 && response.Status != 404 {
			t.Errorf("%s %s returned %d %s", request.method, request.path, response.Status, response.Body)
		}
	}

	// A new home changes the settings, which shows that the comparison above can fail.
	yard.move(yard.root, yard.near, group)

	if release() == before {
		t.Error("the release of a moved application lacks settings of its home")
	}

	if members := read[generated.GroupMemberPage](t, yard.root, yard.path(group)+"/members").Items; len(members) != 1 ||
		members[0].Relation != "home" {
		t.Errorf("the application is in the group as %+v", members)
	}
}

// Homes have no limit of depth, so deep trees must stay as quick as others.
func TestDeepHomesStayQuick(t *testing.T) {
	yard := newYard(t)
	ids := yard.weave("deep", 400, nil, nil)
	parents := yard.space.RootScopeID

	for index, id := range ids {
		execute(t, yard.control, `UPDATE scopes s SET parent_id = $2, lineage = p.lineage || s.id
			FROM scopes p WHERE s.id = $1 AND p.id = $2`, id, parents)

		parents = ids[index]
	}

	bottom := ids[len(ids)-1]

	swift(t, "moving an application to the bottom", func() { yard.move(yard.root, yard.near, bottom) })

	yard.scale(yard.near, 5)

	for _, path := range []string{
		"/scopes?limit=200", "/scopes/" + yard.near.String(), "/scopes/" + yard.near.String() + "/entries",
		"/instances", "/scopes/" + ids[0].String() + "/contents", "/scopes/" + ids[0].String() + "/members",
	} {
		swift(t, path, func() { succeed(t, yard.root, 200, get, yard.prefix+path, nil) })
	}

	swift(t, "resolving a release", func() {
		draft := yard.prefix + "/drafts/" + create[generated.Draft](t, yard.root, yard.prefix+"/drafts", object{
			"title": "First",
		}).ID.String()

		succeed(t, yard.root, 200, put, draft+"/changes", object{
			"scopeId": yard.near, "kind": "file", "path": "a.txt", "file": object{"text": "a"},
		})
		succeed(t, yard.root, 201, post, draft+"/publish", object{})
		create[generated.Release](t, yard.root, yard.prefix+"/releases", object{
			"applicationId": yard.near, "environmentId": yard.live,
		})
	})
	swift(t, "moving the whole tree", func() { yard.move(yard.root, ids[1], yard.space.RootScopeID) })
}

// The number of queries must not depend on the number of instances, and neither may a page get slow with them.
func TestLargeFleetsStayQuick(t *testing.T) {
	const applications, replicas = 50, 100

	yard := newYard(t)
	member, memberID := addMember(t, yard.control, yard.root, yard.prefix, "member")
	region, everything := yard.group("Region", nil), yard.group("Everything", nil)

	yard.edit(yard.root, everything, including(region))
	yard.share(memberID, "operator", everything)
	execute(t, yard.control, `WITH added AS (
			INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
			SELECT id, $1, $2, 'application', 'app-' || n, 'App ' || n, ARRAY[$3::uuid, $2::uuid, id]
			FROM (SELECT gen_random_uuid() AS id, n FROM generate_series(1, $4::integer) n) s RETURNING id
		), aimed AS (
			INSERT INTO targets (id, workspace_id, application_id, environment_id, provider, replicas)
			SELECT gen_random_uuid(), $1, id, $5, 'docker', $6 FROM added RETURNING application_id
		)
		SELECT count(*) FROM aimed`, yard.space.ID, region, yard.space.RootScopeID, applications, yard.live, replicas)
	execute(t, yard.control, `INSERT INTO instances (id, workspace_id, application_id, environment_id, ordinal, name, provider)
		SELECT gen_random_uuid(), $1, t.application_id, $2, n, 'server-' || n, 'docker'
		FROM targets t CROSS JOIN generate_series(0, $3::integer - 1) n WHERE t.workspace_id = $1`,
		yard.space.ID, yard.live, replicas)

	// Autovacuum does this in a workspace that has grown over time.
	execute(t, yard.control, "ANALYZE")

	if found := yard.contents(yard.root, everything); found.Instances != applications*replicas {
		t.Fatalf("the group is %+v", found)
	}

	swift(t, "approving everything", yard.approve)

	selection := object{"scopeIds": []uuid.UUID{everything}}

	var confirmed generated.BulkPreview

	swift(t, "previewing a bulk operation", func() { confirmed = yard.confirm(member, selection) })
	swift(t, "accepting a bulk operation", func() {
		begun := create[generated.BulkOperation](t, member, yard.prefix+"/bulk-operations", object{
			"action": "restart", "selection": selection, "digest": confirmed.Digest,
		})

		if begun.Counts.Total != applications*replicas {
			t.Errorf("the operation is %+v", begun)
		}
	})

	for name, path := range map[string]string{
		"contents": "/scopes/" + everything.String() + "/contents", "members": "/scopes/" + region.String() + "/members",
		"instances of a group": "/scopes/" + everything.String() + "/instances", "instances": "/instances",
		"scopes": "/scopes", "requests": "/instance-access-requests",
	} {
		for _, caller := range []*controltest.Caller{yard.root, member} {
			if caller == member && name == "requests" {
				continue
			}

			swift(t, name, func() { succeed(t, caller, 200, get, yard.prefix+path, nil) })
		}
	}

	swift(t, "previewing a move of everything", func() {
		succeed(t, yard.root, 200, get, yard.path(region)+"/move/access?parentId="+everything.String(), nil)
	})
	swift(t, "removing everything", func() {
		yard.edit(yard.root, everything, object{"removeScopeIds": []uuid.UUID{region}})
	})
}
