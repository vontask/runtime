package configuration_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (f *fixture) path(scope uuid.UUID) string { return f.prefix + "/scopes/" + scope.String() }

func (f *fixture) archive(t *testing.T, scope uuid.UUID) generated.Scope {
	t.Helper()

	return controltest.Expect[generated.Scope](t, f.root, 200, post, f.path(scope)+"/archive", object{})
}

func TestAnArchivedApplicationBlocksNoPublication(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, variable(f.left, "name", object{"literal": "x"}), template(f.app, "a.txt", "${name}"),
		file(f.app, "own.txt", "own"))

	pending := f.draft(t, f.root, file(f.app, "b.txt", "b"))
	removal := object{"scopeId": f.left, "kind": "variable", "path": "name", "delete": true}

	refuse(t, f.root, "variable_undefined", post, f.draft(t, f.root, removal)+"/publish", object{})

	if archived := f.archive(t, f.app); archived.ArchivedAt == nil || *archived.ArchivedWith != f.app {
		t.Fatalf("the scope is %+v", archived)
	}

	// What was drafted before is refused as well, and so is every other way to change the application.
	refuse(t, f.root, "scope_archived", post, pending+"/publish", object{})
	refuse(t, f.root, "scope_archived", put, pending+"/changes", file(f.app, "c.txt", "c"))
	refuse(t, f.root, "scope_archived", post, f.prefix+"/releases",
		object{"applicationId": f.app, "environmentId": f.preview})
	refuse(t, f.root, "scope_archived", post, f.prefix+"/secrets", object{"scopeId": f.app, "name": "a", "value": "b"})
	refuse(t, f.root, "scope_archived", patch, f.path(f.app), object{"name": "Other"})
	refuse(t, f.root, "scope_archived", patch, f.path(f.app), object{"parentId": f.right})
	refuse(t, f.root, "scope_archived", post, f.path(f.app)+"/archive", object{})

	// The rest of the tree publishes as if the application were not there.
	publish(t, f.root, f.draft(t, f.root, removal))
	f.publish(t, f.root, file(f.left, "own.txt", "enforced", object{"mandatory": true}))

	effective := read[generated.Effective](t, f.root,
		f.prefix+"/applications/"+f.app.String()+"/effective?revision=1&environmentId="+f.preview.String())

	if len(effective.Files) != 2 {
		t.Fatalf("the earlier configuration has %d files", len(effective.Files))
	}

	codes := map[string]bool{}

	for _, violation := range read[generated.ScopeArchive](t, f.root, f.path(f.app)+"/archive").Violations {
		codes[violation.Code] = true
	}

	if len(codes) != 2 || !codes["variable_undefined"] || !codes["mandatory_override"] {
		t.Fatalf("restoring is stopped by %v", codes)
	}

	refuse(t, f.root, "configuration_invalid", post, f.path(f.app)+"/restore", object{})

	restored := controltest.Expect[generated.Scope](t, f.root, 200, post, f.path(f.app)+"/restore",
		object{"allowViolations": true})

	if restored.ArchivedAt != nil || restored.ArchivedWith != nil {
		t.Fatalf("the scope is %+v", restored)
	}

	// Once it is in use again, it can be repaired.
	f.publish(t, f.root, object{"scopeId": f.app, "kind": "file", "path": "a.txt", "delete": true},
		object{"scopeId": f.app, "kind": "file", "path": "own.txt", "delete": true})
	refuse(t, f.root, "scope_active", post, f.path(f.app)+"/restore", object{})
}

// A group that moved while something in it was archived no longer contains the secret that the archived entry uses.
func TestRestoringChecksThePresentTree(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(t, f.left, nil, "token", "a secret value")
	inner := f.scope(t, f.left, "group", "inner")
	child := f.scope(t, inner, "application", "child")

	f.publish(t, f.root, variable(child, "token", object{"secret": object{"id": secret}}))
	refuse(t, f.root, "secret_unavailable", patch, f.path(inner), object{"parentId": f.right})
	f.archive(t, child)
	controltest.Expect[generated.Scope](t, f.root, 200, patch, f.path(inner), object{"parentId": f.right})
	refuse(t, f.root, "secret_unavailable", post, f.path(child)+"/restore", object{})
	controltest.Expect[generated.Scope](t, f.root, 200, patch, f.path(inner), object{"parentId": f.left})
	controltest.Expect[generated.Scope](t, f.root, 200, post, f.path(child)+"/restore", object{})
}

func TestARevertLeavesOutArchivedScopes(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, file(f.app, "a.txt", "old"), file(f.far, "b.txt", "old"))
	f.publish(t, f.root, file(f.app, "a.txt", "new"), file(f.far, "b.txt", "new"))
	f.archive(t, f.app)

	result, draft := f.revert(t, f.root, 1, object{"mode": "restore"})
	skipped := reasons(result)

	if len(skipped) != 1 || skipped["a.txt"] != "scope_archived" || result.Draft.ChangeCount != 1 {
		t.Fatalf("unexpected revert %+v", result)
	}

	publish(t, f.root, draft)
}
