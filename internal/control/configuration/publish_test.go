package configuration_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestPublishedConfigurationResolvesByLayer(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		file(f.base, "server.yml", "name: base\nlimit: 1\n"),
		variable(f.base, "region", object{"literal": "everywhere"}),
	)
	f.publish(t, f.root,
		object{"scopeId": f.left, "kind": "patch", "path": "server.yml", "patch": object{
			"operations": []object{{"op": "set", "path": []string{"limit"}, "value": 2}},
		}},
		template(f.app, "motd.txt", "${region} $${kept} ${HOME}"),
		variable(f.app, "region", object{"literal": "here"}, object{"environmentId": f.preview}),
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{"image": "example/app:1"}},
	)

	if got := f.content(t, f.root, f.app, f.preview, "server.yml"); got != "name: base\nlimit: 2\n" {
		t.Fatalf("patched file is %q", got)
	}

	if got := f.content(t, f.root, f.far, f.preview, "server.yml"); got != "name: base\nlimit: 1\n" {
		t.Fatalf("a sibling group's file is %q", got)
	}

	effective := read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview))

	if len(effective.Files) != 2 || len(effective.Files[1].Provenance) != 2 {
		t.Fatalf("unexpected files %+v", effective.Files)
	}

	if *effective.Variables[0].Source.Literal != "here" || effective.Variables[0].Provenance.ScopePath != "left/app" {
		t.Fatalf("unexpected variable %+v", effective.Variables[0])
	}

	other := read[generated.Effective](t, f.root, f.effectivePath(f.app, f.production))

	if *other.Variables[0].Source.Literal != "everywhere" {
		t.Fatalf("an entry for one environment reached another: %+v", other.Variables)
	}

	earlier := read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview)+"&revision=1")

	if len(earlier.Files) != 1 || earlier.Digest == effective.Digest {
		t.Fatalf("revision 1 resolved to %+v", earlier.Files)
	}
}

func TestDraftConflictsOnTheEntrySlot(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, file(f.app, "a.yml", "a: 1\n"), file(f.app, "b.yml", "b: 1\n"))

	stale := f.draft(t, f.root, object{"scopeId": f.app, "kind": "exclusion", "path": "a.yml"})
	unrelated := f.draft(t, f.root, file(f.app, "b.yml", "b: 2\n"))

	f.publish(t, f.root, file(f.app, "a.yml", "a: 2\n"))

	failure := refuse(t, f.root, "conflict", post, stale+"/publish", object{})
	conflicts := (*failure.Details)["conflicts"].([]any)

	if len(conflicts) != 1 || conflicts[0].(map[string]any)["path"] != "a.yml" {
		t.Fatalf("unexpected conflicts %v", conflicts)
	}

	if preview := read[generated.Preview](t, f.root, stale+"/preview"); len(preview.Conflicts) != 1 {
		t.Fatalf("preview reports conflicts %+v", preview.Conflicts)
	}

	if number := publish(t, f.root, unrelated).Number; number != 3 {
		t.Fatalf("unrelated draft became revision %d", number)
	}

	// The same path in another environment is a separate slot.
	f.publish(t, f.root, file(f.app, "a.yml", "a: 3\n", object{"environmentId": f.preview}))
}

func TestConcurrentPublishersNeverLoseAChange(t *testing.T) {
	f := newFixture(t)

	const publishers = 16

	drafts := make([]string, 0, publishers+2)

	// Every draft affects the same applications, so each publication invalidates the others' validation.
	for index := range publishers {
		drafts = append(drafts, f.draft(t, f.root, file(f.base, fmt.Sprintf("file-%d.txt", index), "content")))
	}

	drafts = append(drafts,
		f.draft(t, f.root, file(f.app, "contested.txt", "first")),
		f.draft(t, f.root, object{"scopeId": f.app, "kind": "exclusion", "path": "contested.txt"}),
	)

	responses := make([]controltest.Response, len(drafts))

	var group sync.WaitGroup

	for index, draft := range drafts {
		group.Go(func() {
			for {
				responses[index] = f.root.Send(t, post, draft+"/publish", object{})

				if !strings.Contains(string(responses[index].Body), "publication_busy") {
					return
				}
			}
		})
	}

	group.Wait()

	numbers := map[int64]bool{}

	for _, response := range responses[:publishers] {
		var revision generated.Revision

		if err := json.Unmarshal(response.Body, &revision); err != nil || response.Status != 201 {
			t.Fatalf("status %d: %s", response.Status, response.Body)
		}

		numbers[revision.Number] = true
	}

	if len(numbers) != publishers {
		t.Fatalf("%d publishers shared %d revisions", publishers, len(numbers))
	}

	if (responses[publishers].Status == 201) == (responses[publishers+1].Status == 201) {
		t.Fatalf("contested slot returned %s and %s", responses[publishers].Body, responses[publishers+1].Body)
	}

	files := read[generated.EntryPage](t, f.root, f.prefix+"/scopes/"+f.base.String()+"/entries?limit=200").Items

	if len(files) != publishers {
		t.Fatalf("%d of %d files survived", len(files), publishers)
	}

	if head := read[generated.Workspace](t, f.root, f.prefix).Revision; head != publishers+1 {
		t.Fatalf("head is %d", head)
	}
}

// Each draft is valid alone. Together a file and a directory claim one name, which only revalidation can notice.
func TestConcurrentDraftsCannotCombineIntoAViolation(t *testing.T) {
	f := newFixture(t)

	for round := range 8 {
		name := fmt.Sprintf("path-%d", round)
		drafts := []string{
			f.draft(t, f.root, file(f.base, name, "file")),
			f.draft(t, f.root, file(f.app, name+"/child", "child")),
		}

		statuses := make([]int, len(drafts))

		var group sync.WaitGroup

		for index, draft := range drafts {
			group.Go(func() {
				statuses[index] = f.root.Send(t, post, draft+"/publish", object{}).Status
			})
		}

		group.Wait()

		if statuses[0]+statuses[1] != 201+422 {
			t.Fatalf("round %d returned %v", round, statuses)
		}
	}
}

func TestPublicationRejectsOnlyIntroducedViolations(t *testing.T) {
	f := newFixture(t)

	refuse(t, f.root, "variable_undefined", post,
		f.draft(t, f.root, template(f.app, "a.txt", "${missing}"))+"/publish", object{})

	refuse(t, f.root, "patch_without_base", post, f.draft(t, f.root, object{
		"scopeId": f.app, "kind": "patch", "path": "a.yml",
		"patch": object{"operations": []object{{"op": "set", "path": []string{"a"}, "value": 1}}},
	})+"/publish", object{})

	f.publish(t, f.root,
		template(f.app, "a.txt", "${name}"), variable(f.app, "name", object{"literal": "x"}),
	)

	// A new environment-free definition is removed behind validation's back to leave a violation in place.
	if _, err := f.control.Pool.Exec(t.Context(),
		"UPDATE entry_versions SET deleted = true, literal = NULL WHERE kind = 'variable'"); err != nil {
		t.Fatal(err)
	}

	unrelated := f.draft(t, f.root, file(f.app, "b.txt", "b"))
	preview := read[generated.Preview](t, f.root, unrelated+"/preview")

	if len(preview.Violations) != 2 || preview.Violations[0].Introduced {
		t.Fatalf("unexpected violations %+v", preview.Violations)
	}

	publish(t, f.root, unrelated)

	refuse(t, f.root, "variable_undefined", post,
		f.draft(t, f.root, template(f.app, "c.txt", "${name}"))+"/publish", object{})
}

func TestMandatoryEntriesCannotBeOverridden(t *testing.T) {
	f := newFixture(t)
	empty := f.scope(t, f.left, "group", "empty")

	f.publish(t, f.root,
		file(f.base, "policy.yml", "a: 1\n", object{"mandatory": true}),
		file(f.app, "local.yml", "a: 1\n"),
	)

	for name, change := range map[string]object{
		"replacement": file(f.app, "policy.yml", "a: 2\n"),
		"case":        file(f.app, "POLICY.yml", "a: 2\n"),
		"exclusion":   {"scopeId": f.left, "kind": "exclusion", "path": "policy.yml"},
		"patch": {"scopeId": f.app, "kind": "patch", "path": "policy.yml", "patch": object{
			"operations": []object{{"op": "set", "path": []string{"a"}, "value": 2}},
		}},
		"scope without applications": file(empty, "policy.yml", "a: 2\n"),
		"new protection":             file(f.base, "local.yml", "a: 2\n", object{"mandatory": true}),
	} {
		t.Run(name, func(t *testing.T) {
			refuse(t, f.root, "mandatory_override", post, f.draft(t, f.root, change)+"/publish", object{})
		})
	}

	f.publish(t, f.root, file(f.base, "policy.yml", "a: 3\n", object{"environmentId": f.preview}))
}

func TestRepeatedAndConvergedPublicationsCreateNoRevision(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root, file(f.app, "a.txt", "a"))
	first := publish(t, f.root, draft)

	if again := publish(t, f.root, draft); again.ID != first.ID {
		t.Fatalf("repeating a publication created revision %d", again.Number)
	}

	if converged := f.publish(t, f.root, file(f.app, "a.txt", "a")); converged.ID != first.ID {
		t.Fatalf("identical content created revision %d", converged.Number)
	}

	refuse(t, f.root, "empty_draft", post, f.draft(t, f.root)+"/publish", object{})
	refuse(t, f.root, "draft_closed", put, draft+"/changes", file(f.app, "b.txt", "b"))
	refuse(t, f.root, "draft_closed", remove, draft, nil)
}

func TestDeletionEndsAnEntryAndKeepsItsHistory(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, file(f.app, "a.txt", "one"))
	refuse(t, f.root, "nothing_to_delete", put, f.draft(t, f.root)+"/changes",
		object{"scopeId": f.app, "kind": "file", "path": "b.txt", "delete": true})
	f.publish(t, f.root, object{"scopeId": f.app, "kind": "file", "path": "a.txt", "delete": true})

	written := read[generated.EntryPage](t, f.root, f.prefix+"/revisions/2/entries").Items

	if len(written) != 1 || !written[0].Deleted {
		t.Fatalf("revision 2 wrote %+v", written)
	}

	entry := f.prefix + "/entries/" + written[0].ID.String()

	refuse(t, f.root, "not_found", get, entry+"/content", nil)

	if response := f.root.Send(t, get, entry+"/content?revision=1", nil); string(response.Body) != "one" {
		t.Fatalf("history returned %d %q", response.Status, response.Body)
	}

	refuse(t, f.root, "not_found", get, entry+"?revision=9", nil)

	// Restoring the path writes a new version of the same entry.
	f.publish(t, f.root, file(f.app, "a.txt", "two"))

	if restored := read[generated.Entry](t, f.root, entry); restored.Revision != 3 || restored.Deleted {
		t.Fatalf("restored entry is %+v", restored)
	}
}

func TestChangeValidation(t *testing.T) {
	f := newFixture(t)
	changes := f.draft(t, f.root) + "/changes"
	limited := f.secret(t, f.app, &f.production, "limited", "value")
	foreign := f.secret(t, f.right, nil, "foreign", "value")

	for name, check := range map[string]struct {
		code string
		body object
	}{
		"parent path":        {"invalid_path", file(f.app, "../a", "")},
		"reserved directory": {"invalid_path", file(f.app, ".runtime/a", "")},
		"missing payload":    {"invalid_request", object{"scopeId": f.app, "kind": "file", "path": "a"}},
		"extra payload": {"invalid_request",
			file(f.app, "a", "", object{"variable": object{"literal": "a"}})},
		"two contents": {"invalid_request",
			file(f.app, "a", "", object{"file": object{"text": "a", "base64": "YQ=="}})},
		"large file": {"file_too_large", file(f.app, "a", strings.Repeat("a", 1<<20+1))},
		"unpatchable file": {"unsupported_format", object{"scopeId": f.app, "kind": "patch", "path": "a.txt",
			"patch": object{"operations": []object{{"op": "remove", "path": []string{"a"}}}}}},
		"reserved variable": {"variable_reserved", variable(f.app, "runtime.name", object{"literal": "a"})},
		"variable name":     {"invalid_entry", variable(f.app, "Name", object{"literal": "a"})},
		"two sources": {"invalid_request",
			variable(f.app, "a", object{"literal": "a", "secret": object{"id": limited}})},
		"both selectors": {"invalid_request", file(f.base, "a", "",
			object{"include": []uuid.UUID{f.left}, "exclude": []uuid.UUID{f.app}})},
		"selector outside the scope": {"invalid_selector",
			file(f.left, "a", "", object{"include": []uuid.UUID{f.far}})},
		"secret of another scope": {"secret_unavailable",
			variable(f.app, "a", object{"secret": object{"id": foreign}})},
		"secret of one environment": {"secret_unavailable",
			variable(f.app, "a", object{"secret": object{"id": limited}})},
		"missing secret version": {"secret_unavailable", variable(f.app, "a",
			object{"secret": object{"id": limited, "version": 2}}, object{"environmentId": f.production})},
		"unknown scope":  {"not_found", file(uuid.New(), "a", "")},
		"null character": {"invalid_request", variable(f.app, "a", object{"literal": "a\x00"})},
	} {
		t.Run(name, func(t *testing.T) {
			refuse(t, f.root, check.code, put, changes, check.body)
		})
	}

	controltest.Expect[any](t, f.root, 200, put, changes,
		variable(f.app, "a", object{"secret": object{"id": limited}}, object{"environmentId": f.production}))
}

func TestPreviewCoversHundredsOfApplications(t *testing.T) {
	f := newFixture(t)

	// Inserted directly because creating them through the API would dominate the test.
	_, err := f.control.Pool.Exec(t.Context(), `
		INSERT INTO scopes (id, workspace_id, parent_id, kind, slug, name, lineage)
		SELECT made.id, $1, $2, 'application', 'app-' || made.n, 'x', ARRAY[$3, $2, made.id]::uuid[]
		FROM (SELECT gen_random_uuid() AS id, n FROM generate_series(1, 400) n) made`,
		f.workspace.ID, f.right, f.base)

	if err != nil {
		t.Fatal(err)
	}

	draft := f.draft(t, f.root,
		file(f.base, "shared.yml", "a: 1\n"),
		file(f.right, "only.yml", "a: 1\n", object{"environmentId": f.preview}),
	)
	before := f.control.Pool.Stat().AcquireCount()
	seen := map[string]bool{}
	cursor := ""

	for {
		page := read[generated.Preview](t, f.root, draft+"/preview?limit=200&cursor="+cursor)

		for _, item := range page.Items {
			seen[item.ApplicationID.String()+item.EnvironmentID.String()] = true

			want := 1

			if strings.HasPrefix(item.ApplicationPath, "right/") && item.EnvironmentID == f.preview {
				want = 2
			}

			if item.AddedFiles != want {
				t.Fatalf("unexpected item %+v", item)
			}
		}

		if page.NextCursor == nil {
			break
		}

		cursor = *page.NextCursor
	}

	if len(seen) != 403*2 {
		t.Fatalf("preview listed %d targets", len(seen))
	}

	// Each page authenticates and then reads in one transaction, so connection use cannot grow with applications.
	if used := f.control.Pool.Stat().AcquireCount() - before; used > 100 {
		t.Fatalf("preview acquired %d connections", used)
	}

	publish(t, f.root, draft)
}

func TestDiffShowsWhatADraftChanges(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		file(f.app, "gone.txt", "old"), file(f.app, "text.txt", "before"),
		variable(f.app, "name", object{"literal": "one"}),
	)

	draft := f.draft(t, f.root,
		object{"scopeId": f.app, "kind": "file", "path": "gone.txt", "delete": true},
		file(f.app, "text.txt", "after"),
		object{"scopeId": f.app, "kind": "file", "path": "raw.bin", "file": object{"base64": "AAEC"}},
		file(f.app, "large.txt", strings.Repeat("a", 300<<10)),
		variable(f.app, "name", object{"literal": "two"}),
	)

	difference := read[generated.Diff](t, f.root, draft+"/diff?applicationId="+f.app.String()+
		"&environmentId="+f.preview.String())

	statuses := map[string]string{}

	for _, item := range difference.Files {
		statuses[item.Path] = fmt.Sprintf("%s %t %t", item.Status, item.Binary, item.Truncated)

		if item.Path == "text.txt" && (*item.BeforeText != "before" || *item.AfterText != "after") {
			t.Fatalf("unexpected text %+v", item)
		}
	}

	want := map[string]string{
		"gone.txt": "removed false false", "text.txt": "changed false false",
		"raw.bin": "added true false", "large.txt": "added false true",
	}

	if fmt.Sprint(statuses) != fmt.Sprint(want) {
		t.Fatalf("diff is %v", statuses)
	}

	if len(difference.Variables) != 1 || *difference.Variables[0].After.Literal != "two" || difference.WorkloadChanged {
		t.Fatalf("unexpected variables %+v", difference.Variables)
	}
}
