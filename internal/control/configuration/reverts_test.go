package configuration_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (f *fixture) revert(
	t *testing.T, caller *controltest.Caller, number int64, body object,
) (generated.RevertResult, string) {
	t.Helper()

	path := fmt.Sprintf("%s/revisions/%d/revert", f.prefix, number)
	result := controltest.Expect[generated.RevertResult](t, caller, 201, post, path, body)

	return result, f.prefix + "/drafts/" + result.Draft.ID.String()
}

// reasons maps the path of each skipped entry to its code.
func reasons(result generated.RevertResult) map[string]string {
	found := map[string]string{}

	for _, skipped := range result.Skipped {
		found[skipped.Path] = skipped.Code
	}

	return found
}

func TestRestoringARevisionReturnsItsContent(t *testing.T) {
	f := newFixture(t)

	first := f.publish(t, f.root,
		file(f.base, "server.yml", "limit: 1\n", object{"mandatory": true}),
		variable(f.app, "region", object{"literal": "here"}),
		file(f.app, "dropped.txt", "kept once", object{"environmentId": f.preview}),
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{"image": "example/app:1"}},
	)
	before := read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview)).Digest

	f.publish(t, f.root,
		file(f.base, "server.yml", "limit: 2\n"),
		variable(f.app, "region", object{"literal": "there"}),
		file(f.far, "added.txt", "new"),
	)
	f.publish(t, f.root,
		object{
			"scopeId": f.app, "environmentId": f.preview, "kind": "file", "path": "dropped.txt", "delete": true,
		},
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{"image": "example/app:2"}},
	)

	result, draft := f.revert(t, f.root, first.Number, object{"mode": "restore"})

	if result.Draft.ChangeCount != 5 || len(result.Skipped) != 0 || result.Incomplete {
		t.Fatalf("unexpected revert %+v", result)
	}

	if result.Draft.State != generated.Open || result.Draft.BaseRevision != 3 {
		t.Fatalf("the revert is not an ordinary draft: %+v", result.Draft)
	}

	// Nothing is published until the draft is.
	if got := f.content(t, f.root, f.app, f.preview, "server.yml"); got != "limit: 2\n" {
		t.Fatalf("the revert changed the published file to %q", got)
	}

	if preview := read[generated.Preview](t, f.root, draft+"/preview"); len(preview.Items) != 6 {
		t.Fatalf("the preview has %d targets", len(preview.Items))
	}

	if number := publish(t, f.root, draft).Number; number != 4 {
		t.Fatalf("the revert became revision %d", number)
	}

	if after := read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview)).Digest; after != before {
		t.Fatalf("the restored configuration has digest %s instead of %s", after, before)
	}

	if files := read[generated.Effective](t, f.root, f.effectivePath(f.far, f.preview)).Files; len(files) != 1 {
		t.Fatalf("an entry added later is still there: %+v", files)
	}

	refuse(t, f.root, "nothing_to_revert", post, f.prefix+"/revisions/1/revert", object{"mode": "restore"})
	refuse(t, f.root, "not_found", post, f.prefix+"/revisions/9/revert", object{"mode": "restore"})
}

func TestRestoringOnePlaceLeavesTheRest(t *testing.T) {
	f := newFixture(t)
	limited := object{"environmentId": f.preview}

	for _, text := range []string{"old", "new"} {
		f.publish(t, f.root,
			file(f.base, "shared.txt", text), file(f.app, "own.txt", text), file(f.app, "own-preview.txt", text, limited),
			file(f.far, "far.txt", text), file(f.far, "far-preview.txt", text, limited),
		)
	}

	for _, check := range []struct {
		body object

		paths []string
	}{
		{object{"mode": "restore", "scopeId": f.left}, []string{"own-preview.txt", "own.txt"}},
		{object{"mode": "restore", "environmentId": f.preview}, []string{"far-preview.txt", "own-preview.txt"}},
		{object{"mode": "undo", "scopeId": f.app, "environmentId": f.preview}, []string{"own-preview.txt"}},
	} {
		number := int64(1)

		if check.body["mode"] == "undo" {
			number = 2
		}

		_, draft := f.revert(t, f.root, number, check.body)
		changes := read[generated.ChangePage](t, f.root, draft+"/changes").Items
		paths := make([]string, len(changes))

		for index, change := range changes {
			paths[index] = change.Path
		}

		if fmt.Sprint(paths) != fmt.Sprint(check.paths) {
			t.Errorf("%v drafted %v instead of %v", check.body, paths, check.paths)
		}
	}

	refuse(t, f.root, "not_found", post, f.prefix+"/revisions/1/revert",
		object{"mode": "restore", "environmentId": uuid.New()})
	refuse(t, f.root, "not_found", post, f.prefix+"/revisions/1/revert",
		object{"mode": "restore", "scopeId": uuid.New()})
}

func TestUndoingARevisionKeepsLaterEdits(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, file(f.app, "a.txt", "a1"), file(f.app, "b.txt", "b1"), file(f.app, "c.txt", "c1"))
	f.publish(t, f.root,
		file(f.app, "a.txt", "a2"), file(f.app, "b.txt", "b2"), file(f.app, "c.txt", "c2"), file(f.app, "d.txt", "d2"),
	)
	f.publish(t, f.root, file(f.app, "b.txt", "b3"), file(f.app, "c.txt", "c1"), file(f.app, "e.txt", "e3"))

	result, draft := f.revert(t, f.root, 2, object{"mode": "undo"})

	// The entry c.txt already holds its earlier content, so there is nothing to report about it.
	if skipped := reasons(result); len(skipped) != 1 || skipped["b.txt"] != "changed_since" {
		t.Fatalf("unexpected skipped entries %v", skipped)
	}

	publish(t, f.root, draft)

	for path, wanted := range map[string]string{"a.txt": "a1", "b.txt": "b3", "c.txt": "c1", "e.txt": "e3"} {
		if got := f.content(t, f.root, f.app, f.preview, path); got != wanted {
			t.Errorf("%s holds %q instead of %q", path, got, wanted)
		}
	}

	if files := read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview)).Files; len(files) != 4 {
		t.Fatalf("the added file is still there: %+v", files)
	}

	failure := refuse(t, f.root, "nothing_to_revert", post, f.prefix+"/revisions/2/revert", object{"mode": "undo"})

	if skipped := (*failure.Details)["skipped"].([]any); len(skipped) != 1 {
		t.Fatalf("the refusal explains %v", skipped)
	}
}

func TestARevertConflictsWithWhatIsPublishedMeanwhile(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, file(f.app, "a.txt", "1"))
	f.publish(t, f.root, file(f.app, "a.txt", "2"))

	_, draft := f.revert(t, f.root, 1, object{"mode": "restore"})

	f.publish(t, f.root, file(f.app, "a.txt", "3"))
	refuse(t, f.root, "conflict", post, draft+"/publish", object{})
}

func TestARevertHoldsOnlyWhatTheCallerMayChange(t *testing.T) {
	f := newFixture(t)

	for _, text := range []string{"old", "new"} {
		f.publish(t, f.root,
			file(f.base, "shared.txt", text), file(f.app, "own.txt", text),
			file(f.app, "limit.txt", text, object{"mandatory": true}), file(f.far, "secret-plan.txt", text, object{"credentials": object{"all": "allow"}}),
		)
	}

	role := controltest.Expect[generated.RoleDefinition](t, f.root, 201, post, f.prefix+"/roles", object{
		"name": "Editor", "permissions": []string{"config.read", "config.write", "config.publish"},
	})
	reader := f.member(t, "reader", "viewer", f.app, nil)
	editor := f.member(t, "editor", "viewer", f.app, nil)

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants", object{
		"subjectId": identify(t, editor), "subjectKind": "user", "role": "custom", "roleId": role.ID, "scopeId": f.app,
	})

	result, draft := f.revert(t, editor, 1, object{"mode": "restore"})
	skipped := reasons(result)

	if len(skipped) != 2 || skipped["shared.txt"] != "forbidden" || skipped["limit.txt"] != "enforcement" {
		t.Fatalf("unexpected skipped entries %v", skipped)
	}

	if !result.Incomplete || result.Draft.ChangeCount != 1 {
		t.Fatalf("unexpected revert %+v", result)
	}

	publish(t, editor, draft)
	refuse(t, reader, "forbidden", post, f.prefix+"/revisions/1/revert", object{"mode": "restore"})
	refuse(t, editor, "forbidden", post, f.prefix+"/revisions/1/revert", object{"mode": "restore", "scopeId": f.base})
	refuse(t, editor, "not_found", post, f.prefix+"/revisions/1/revert", object{"mode": "restore", "scopeId": f.far})
}

func identify(t *testing.T, caller *controltest.Caller) uuid.UUID {
	t.Helper()

	return read[generated.Principal](t, caller, "/me").ID
}

func TestARevertLeavesOutWhatNoLongerFits(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(t, f.left, nil, "token", "a secret value")
	reference := object{"secret": object{"id": secret, "version": 1}}
	child := f.scope(t, f.left, "application", "child")

	f.publish(t, f.root,
		variable(f.app, "token", reference), file(f.app, "kept.txt", "old"),
		file(f.app, "archived.txt", "old", object{"environmentId": f.production}),
		file(f.left, "chosen.txt", "old", object{"exclude": []uuid.UUID{child}}),
	)
	f.publish(t, f.root,
		object{"scopeId": f.app, "kind": "variable", "path": "token", "delete": true}, file(f.app, "kept.txt", "new"),
		file(f.app, "archived.txt", "new", object{"environmentId": f.production}),
		file(f.app, "extra.txt", "new", object{"environmentId": f.production}), file(f.left, "chosen.txt", "new"),
	)

	// The secret and the selected application are now outside the places that referred to them.
	controltest.Expect[generated.Scope](t, f.root, 200, patch, f.prefix+"/scopes/"+f.app.String(),
		object{"parentId": f.right})
	controltest.Expect[generated.Scope](t, f.root, 200, patch, f.prefix+"/scopes/"+child.String(),
		object{"parentId": f.right})
	controltest.Expect[generated.Environment](t, f.root, 200, patch, f.prefix+"/environments/"+f.production.String(),
		object{"archived": true})

	result, draft := f.revert(t, f.root, 1, object{"mode": "restore"})
	skipped := reasons(result)

	if len(skipped) != 3 || skipped["token"] != "secret_unavailable" || skipped["chosen.txt"] != "invalid_selector" ||
		skipped["archived.txt"] != "environment_archived" {
		t.Fatalf("unexpected skipped entries %v", skipped)
	}

	// A deletion needs nothing from the archived environment, so it stays possible there.
	if result.Draft.ChangeCount != 2 {
		t.Fatalf("the draft has %d changes", result.Draft.ChangeCount)
	}

	publish(t, f.root, draft)

	moved := read[generated.RevisionPage](t, f.root, f.prefix+"/revisions").Items[1]

	if moved.Move == nil {
		t.Fatalf("unexpected revision %+v", moved)
	}

	refuse(t, f.root, "revision_moved", post, fmt.Sprintf("%s/revisions/%d/revert", f.prefix, moved.Number),
		object{"mode": "undo"})
}
