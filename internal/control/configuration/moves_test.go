package configuration_test

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (f *fixture) scopePath(id uuid.UUID) string {
	return f.prefix + "/scopes/" + id.String()
}

func (f *fixture) move(t *testing.T, caller *controltest.Caller, scope uuid.UUID, parent uuid.UUID) {
	t.Helper()

	controltest.Expect[generated.Scope](t, caller, 200, patch, f.scopePath(scope), object{"parentId": parent})
}

func (f *fixture) head(t *testing.T) int64 {
	t.Helper()

	return read[generated.Workspace](t, f.root, f.prefix).Revision
}

func (f *fixture) movePreview(t *testing.T, scope uuid.UUID, parent uuid.UUID) generated.Preview {
	t.Helper()

	return read[generated.Preview](t, f.root, f.scopePath(scope)+"/move/preview?parentId="+parent.String())
}

// resolve returns an application in the preview environment. Revision zero means the latest.
func (f *fixture) resolve(t *testing.T, application uuid.UUID, revision int64) generated.Effective {
	t.Helper()

	path := f.effectivePath(application, f.preview)

	if revision != 0 {
		path += "&revision=" + strconv.FormatInt(revision, 10)
	}

	return read[generated.Effective](t, f.root, path)
}

func TestAnOldRevisionKeepsItsTree(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	inner := f.scope(t, f.left, "group", "inner")

	f.publish(t, f.root,
		file(f.left, "name.txt", "left"), file(f.right, "name.txt", "right"), file(inner, "inner.txt", "inner"),
		// Selectors follow the tree as well: this reaches an application only while it is beneath the left group.
		file(f.base, "left-only.txt", "left", object{"include": []uuid.UUID{f.left}}),
		file(f.base, "not-left.txt", "other", object{"exclude": []uuid.UUID{f.left}}),
	)

	digests := map[int64]string{1: f.resolve(t, f.app, 1).Digest}

	// It moves twice, once beneath a group that then moves too, so that the past takes more than one step back.
	for _, step := range [][2]uuid.UUID{{f.app, inner}, {inner, f.right}, {f.app, f.base}} {
		f.move(t, f.root, step[0], step[1])

		latest := f.resolve(t, f.app, 0)
		digests[latest.Revision] = latest.Digest
	}

	if len(digests) != 4 || f.head(t) != 4 {
		t.Fatalf("three moves led to revision %d with %d results", f.head(t), len(digests))
	}

	for revision, digest := range digests {
		if found := f.resolve(t, f.app, revision).Digest; found != digest {
			t.Errorf("revision %d resolved to %s when it was the latest and to %s now", revision, digest, found)
		}
	}

	for revision, wanted := range map[int64]string{
		1: "left-only.txt name.txt", 2: "inner.txt left-only.txt name.txt", 3: "inner.txt name.txt not-left.txt",
		4: "not-left.txt",
	} {
		paths := []string{}

		for _, item := range f.resolve(t, f.app, revision).Files {
			paths = append(paths, item.Path)
		}

		if found := strings.Join(paths, " "); found != wanted {
			t.Errorf("revision %d has %s, want %s", revision, found, wanted)
		}
	}

	// A new scope has no history, and a rename is no part of one.
	added := f.scope(t, f.right, "application", "added")
	before := f.resolve(t, added, 1).Digest

	controltest.Expect[any](t, f.root, 200, patch, f.scopePath(f.right), object{"slug": "renamed", "name": "Renamed"})

	if after := f.resolve(t, added, 1).Digest; after != before || f.head(t) != 4 {
		t.Errorf("a rename changed %s to %s, at revision %d", before, after, f.head(t))
	}
}

func TestAMoveIsARevision(t *testing.T) {
	t.Parallel()

	f := newFixture(t)

	f.publish(t, f.root, file(f.right, "name.txt", "right"))
	f.move(t, f.root, f.app, f.right)

	found := read[generated.Revision](t, f.root, f.prefix+"/revisions/2")

	if found.Move == nil || found.Move.ScopeID != f.app || *found.Move.FormerParentID != f.left ||
		*found.Move.ParentID != f.right || found.ChangeCount != 0 || found.DraftID != nil ||
		found.Author.Name == "" || found.Message != "Change the home of app" {
		t.Fatalf("got %+v", found)
	}

	if page := read[generated.EntryPage](t, f.root, f.prefix+"/revisions/2/entries"); len(page.Items) != 0 {
		t.Errorf("the move wrote %+v", page.Items)
	}

	if page := read[generated.RevisionPage](t, f.root, f.prefix+"/revisions"); len(page.Items) != 2 {
		t.Errorf("listed %+v", page.Items)
	}

	// Somebody who sees only the application does not learn where it came from.
	inside := f.member(t, "inside", "viewer", f.app, nil)
	seen := read[generated.Revision](t, inside, f.prefix+"/revisions/2")

	if seen.Move == nil || seen.Move.FormerParentID != nil || seen.Move.ParentID == nil {
		t.Errorf("a viewer of the application got %+v", seen.Move)
	}

	outside := f.member(t, "outside", "viewer", f.other, nil)

	refuse(t, outside, "not_found", get, f.prefix+"/revisions/2", nil)
	refuse(t, outside, "not_found", get, f.prefix+"/revisions/2/entries", nil)

	const audited = `SELECT string_agg(action, ' ' ORDER BY action) FROM audits
		WHERE scope_id = $1 AND outcome = 'succeeded' AND action IN ('scope.moved', 'revision.published')`

	var actions string

	if err := f.control.Pool.QueryRow(t.Context(), audited, f.app).Scan(&actions); err != nil {
		t.Fatal(err)
	}

	if actions != "revision.published scope.moved" {
		t.Errorf("audited %q", actions)
	}
}

func TestAMoveIsValidated(t *testing.T) {
	t.Parallel()

	f := newFixture(t)

	f.publish(t, f.root,
		file(f.right, "rules.txt", "required", object{"mandatory": true}), file(f.app, "rules.txt", "own"))

	body := object{"parentId": f.right}
	preview := f.movePreview(t, f.app, f.right)

	if len(preview.Violations) != 2 || !preview.Violations[0].Introduced || len(preview.Items) != 2 {
		t.Fatalf("previewed %+v", preview)
	}

	refuse(t, f.root, "mandatory_override", patch, f.scopePath(f.app), body)
	refuse(t, f.root, "mandatory_override", patch, f.scopePath(f.left), body)

	// A group without applications holds an override that would only show once one is created.
	empty := f.scope(t, f.left, "group", "empty")

	f.publish(t, f.root, file(empty, "rules.txt", "own"))
	refuse(t, f.root, "mandatory_override", patch, f.scopePath(empty), body)

	if f.head(t) != 2 || read[generated.Scope](t, f.root, f.scopePath(f.app)).Path != "left/app" {
		t.Error("a refused move left something behind")
	}
}

func TestAMoveCannotStrandSecretsOrTemplates(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	token := f.secret(t, f.left, nil, "token", "secret-of-the-left")
	made := controltest.Expect[generated.Template](t, f.root, 201, post, f.prefix+"/templates", object{
		"scopeId": f.left, "name": "Paper", "definition": object{"workload": object{"image": "example/paper:1"}},
	})

	f.publish(t, f.root, variable(f.app, "token", object{"secret": object{"id": token}}))
	refuse(t, f.root, "secret_unavailable", patch, f.scopePath(f.app), object{"parentId": f.right})

	f.publish(t, f.root, object{"scopeId": f.other, "kind": "workload", "path": "workload",
		"workload": object{"template": object{"id": made.ID, "version": 1}}})
	refuse(t, f.root, "template_unavailable", patch, f.scopePath(f.other), object{"parentId": f.right})

	// Both travel with the group that holds them.
	f.move(t, f.root, f.left, f.right)
}

func TestAMovePreviewsWhatItChanges(t *testing.T) {
	t.Parallel()

	const value = "never-shown-anywhere"

	f := newFixture(t)
	sealed := f.secret(t, f.right, nil, "sealed", value)

	f.publish(t, f.root,
		file(f.left, "name.txt", "left"), file(f.right, "name.txt", "right"),
		variable(f.left, "size", object{"literal": "1"}),
		variable(f.right, "sealed", object{"secret": object{"id": sealed}}),
		template(f.app, "own.txt", "own"),
	)

	preview := f.movePreview(t, f.app, f.right)

	if len(preview.Items) != 2 || preview.Items[0].ChangedFiles != 1 || preview.Items[0].ChangedVariables != 2 ||
		preview.Items[0].ApplicationPath != "right/app" || len(preview.Conflicts) != 0 {
		t.Fatalf("previewed %+v", preview)
	}

	path := f.scopePath(f.app) + "/move/diff?parentId=" + f.right.String() + "&environmentId=" + f.preview.String()
	response := f.root.Send(t, get, path+"&applicationId="+f.app.String(), nil)

	if response.Status != 200 || strings.Contains(string(response.Body), value) {
		t.Fatalf("diff: %d %s", response.Status, response.Body)
	}

	difference := read[generated.Diff](t, f.root, path+"&applicationId="+f.app.String())

	if len(difference.Files) != 1 || *difference.Files[0].BeforeText != "left" || *difference.Files[0].AfterText != "right" ||
		len(difference.Variables) != 2 || difference.Variables[0].After.Secret == nil {
		t.Fatalf("compared %+v", difference)
	}

	refuse(t, f.root, "not_found", get, path+"&applicationId="+f.far.String(), nil)
	refuse(t, f.root, "scope_cycle", get, f.scopePath(f.left)+"/move/preview?parentId="+f.left.String(), nil)
	refuse(t, f.root, "invalid_parent", get, f.scopePath(f.left)+"/move/preview?parentId="+f.far.String(), nil)
	refuse(t, f.root, "root_scope", get, f.scopePath(f.base)+"/move/preview?parentId="+f.left.String(), nil)

	// What was previewed is what the application receives.
	f.move(t, f.root, f.app, f.right)

	if found := f.content(t, f.root, f.app, f.preview, "name.txt"); found != "right" {
		t.Errorf("the application received %q", found)
	}
}

func TestAMoveNeedsPermission(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	role := func(name string, permissions ...string) uuid.UUID {
		return *controltest.Expect[generated.RoleDefinition](t, f.root, 201, post, f.prefix+"/roles",
			object{"name": name, "permissions": permissions}).ID
	}

	mover := f.member(t, "mover", "viewer", f.base, nil)
	id := read[generated.Principal](t, mover, "/me").ID
	allow := func(role uuid.UUID, environment *uuid.UUID) {
		body := object{"subjectId": id, "subjectKind": "user", "role": "custom", "roleId": role, "scopeId": f.base}

		if environment != nil {
			body["environmentId"] = *environment
		}

		controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants", body)
	}

	manager, publisher := role("Manager", "scope.manage"), role("Publisher", "config.publish")
	body := object{"parentId": f.right}

	allow(manager, nil)
	refuse(t, mover, "forbidden", patch, f.scopePath(f.app), body)

	// A move reaches every environment, so permission in one of them is not enough.
	allow(publisher, &f.preview)
	refuse(t, mover, "forbidden", patch, f.scopePath(f.app), body)
	controltest.Expect[any](t, mover, 200, patch, f.scopePath(f.app), object{"name": "Still allowed"})

	allow(publisher, nil)
	f.move(t, mover, f.app, f.right)

	inside := f.member(t, "inside", "viewer", f.left, nil)

	refuse(t, inside, "not_found", get, f.scopePath(f.other)+"/move/preview?parentId="+f.right.String(), nil)

	other := newWorkspace(t, f.control, f.root, "elsewhere")

	refuse(t, f.root, "not_found", patch, f.scopePath(f.app), object{"parentId": other.left})
	refuse(t, f.root, "not_found", get, f.scopePath(f.app)+"/move/preview?parentId="+other.left.String(), nil)

	other.publish(t, f.root, file(other.left, "a.txt", "a"))
	other.move(t, f.root, other.app, other.right)

	if f.head(t) != 1 || other.head(t) != 2 {
		t.Errorf("the workspaces are at %d and %d", f.head(t), other.head(t))
	}
}

func TestAMoveConflictsWithDraftsItAlters(t *testing.T) {
	t.Parallel()

	f := newFixture(t)

	f.publish(t, f.root, file(f.left, "a.txt", "left"), file(f.right, "a.txt", "right"))

	// The first changes what the moved application receives, and the second a variable that its group had. The others
	// mean the same wherever the application is.
	altered := f.draft(t, f.root, file(f.right, "a.txt", "new"), file(f.far, "far.txt", "far"))
	templated := f.draft(t, f.root, template(f.app, "size.txt", "${size}"))
	unaffected := f.draft(t, f.root, file(f.app, "own.txt", "own"))
	elsewhere := f.draft(t, f.root, file(f.other, "own.txt", "own"))

	controltest.Expect[any](t, f.root, 200, put, templated+"/changes", variable(f.left, "size", object{"literal": "1"}))
	f.publish(t, f.root, variable(f.right, "size", object{"literal": "2"}))
	f.move(t, f.root, f.app, f.right)

	preview := read[generated.Preview](t, f.root, altered+"/preview")

	if len(preview.Conflicts) != 1 || preview.Conflicts[0].Path != "a.txt" || preview.Conflicts[0].EntryID != nil ||
		preview.Conflicts[0].MovedScopeID == nil || *preview.Conflicts[0].MovedScopeID != f.app ||
		preview.Conflicts[0].Revision != 3 {
		t.Fatalf("the draft conflicts with %+v", preview.Conflicts)
	}

	refuse(t, f.root, "conflict", post, altered+"/publish", object{})
	refuse(t, f.root, "conflict", post, templated+"/publish", object{})

	publish(t, f.root, unaffected)
	publish(t, f.root, elsewhere)

	// A new draft starts from the tree that its author sees.
	f.publish(t, f.root, file(f.right, "a.txt", "new"))

	// Moving there and back leaves nothing to review again.
	again := f.draft(t, f.root, file(f.right, "a.txt", "newer"))

	f.move(t, f.root, f.app, f.left)
	f.move(t, f.root, f.app, f.right)
	publish(t, f.root, again)
}

// Restoring the entries of an old revision leaves scopes where they are, and is held to the tree they are in now.
func TestARevertDoesNotUndoAMove(t *testing.T) {
	t.Parallel()

	f := newFixture(t)

	f.publish(t, f.root, file(f.app, "rules.txt", "own"))
	f.publish(t, f.root, object{"scopeId": f.app, "kind": "file", "path": "rules.txt", "delete": true},
		file(f.right, "rules.txt", "required", object{"mandatory": true}))
	f.move(t, f.root, f.app, f.right)

	reverted := f.draft(t, f.root, file(f.app, "rules.txt", "own"))

	refuse(t, f.root, "mandatory_override", post, reverted+"/publish", object{})
	f.publish(t, f.root, file(f.right, "rules.txt", "optional"))
	publish(t, f.root, reverted)

	if path := read[generated.Scope](t, f.root, f.scopePath(f.app)).Path; path != "right/app" {
		t.Errorf("the application is at %s", path)
	}
}

func TestMovesAndPublicationsTakeTurns(t *testing.T) {
	t.Parallel()

	f := newFixture(t)

	f.publish(t, f.root, file(f.left, "a.txt", "left"), file(f.right, "a.txt", "right"))

	drafts := make([]string, 6)

	for index := range drafts {
		drafts[index] = f.draft(t, f.root, file(f.far, fmt.Sprintf("%d.txt", index), "far"))
	}

	var group sync.WaitGroup

	for index, draft := range drafts {
		group.Go(func() {
			if response := f.root.Send(t, post, draft+"/publish", object{}); response.Status != 201 {
				t.Errorf("publish: %d %s", response.Status, response.Body)
			}
		})
		group.Go(func() {
			parent := []uuid.UUID{f.left, f.right}[index%2]

			if response := f.root.Send(t, patch, f.scopePath(f.app), object{"parentId": parent}); response.Status != 200 {
				t.Errorf("move: %d %s", response.Status, response.Body)
			}
		})
	}

	group.Wait()

	const numbers = `SELECT count(*) = max(number) AND max(number) = (SELECT revision FROM workspaces WHERE id = $1)
		FROM revisions WHERE workspace_id = $1`

	var gapless bool

	if err := f.control.Pool.QueryRow(t.Context(), numbers, f.workspace.ID).Scan(&gapless); err != nil || !gapless {
		t.Fatalf("revision numbers have gaps: %v", err)
	}

	// Every revision agrees with the home that the moves up to it left behind.
	home := "left"

	for number := int64(1); number <= f.head(t); number++ {
		if move := read[generated.Revision](t, f.root, f.prefix+"/revisions/"+strconv.FormatInt(number, 10)).Move; move != nil {
			home = map[uuid.UUID]string{f.left: "left", f.right: "right"}[*move.ParentID]
		}

		files := f.resolve(t, f.app, number).Files
		index := slices.IndexFunc(files, func(item generated.EffectiveFile) bool { return item.Path == "a.txt" })

		if source := files[index].Provenance[0].ScopeID; source != map[string]uuid.UUID{"left": f.left, "right": f.right}[home] {
			t.Errorf("revision %d inherits from %s instead of %s", number, source, home)
		}
	}
}

func TestALargeGroupMovesQuickly(t *testing.T) {
	f := newFixture(t)

	_, err := f.control.Pool.Exec(t.Context(), `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		SELECT made.id, $1, $2, 'application', 'app-' || made.n, 'x', ARRAY[$3, $2, made.id]::uuid[]
		FROM (SELECT gen_random_uuid() AS id, n FROM generate_series(1, 1500) n) made`,
		f.workspace.ID, f.left, f.base)

	if err != nil {
		t.Fatal(err)
	}

	// Kept for every application and environment, the bytes alone would take 6 GB.
	f.publish(t, f.root,
		file(f.left, "own.txt", strings.Repeat("left ", 200_000)),
		file(f.right, "inherited.txt", strings.Repeat("right", 200_000)))

	before := f.control.Pool.Stat().AcquireCount()
	started := time.Now()
	peak := watchMemory(t)
	preview := f.movePreview(t, f.left, f.right)

	if len(preview.Items) == 0 || preview.NextCursor == nil {
		t.Fatalf("previewed %d items", len(preview.Items))
	}

	f.move(t, f.root, f.left, f.right)

	elapsed := time.Since(started)

	highest := peak()

	t.Logf("a preview and a move of 1502 applications in 2 environments took %s and %d MiB", elapsed, highest>>20)

	if highest > 1<<30 {
		t.Errorf("a preview and a move held %d MiB", highest>>20)
	}

	if elapsed > 20*time.Second {
		t.Errorf("a preview and a move took %s", elapsed)
	}

	if used := f.control.Pool.Stat().AcquireCount() - before; used > 100 {
		t.Errorf("a preview and a move acquired %d connections", used)
	}

	if f.resolve(t, f.app, 1).Digest == f.resolve(t, f.app, 2).Digest {
		t.Error("the move had no effect")
	}
}

// watchMemory samples the heap until the returned function reports its highest size.
func watchMemory(t *testing.T) func() uint64 {
	t.Helper()

	var highest uint64

	done, finished := make(chan struct{}), make(chan struct{})

	go func() {
		defer close(finished)

		for {
			var stats runtime.MemStats

			runtime.ReadMemStats(&stats)
			highest = max(highest, stats.HeapAlloc)

			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()

	return func() uint64 {
		close(done)
		<-finished

		return highest
	}
}
