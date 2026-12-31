package configuration_test

import (
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// call is one request, and body builds a valid one so that only authorisation can refuse it.
type call struct {
	method, path string

	body any
}

// everyCall covers every endpoint of the three domains with resources that exist in the fixture's workspace.
func everyCall(t *testing.T, f *fixture) []call {
	t.Helper()

	secret := f.secret(t, f.base, nil, "token", "a secret value").String()

	f.publish(t, f.root,
		file(f.app, "a.txt", "a"),
		variable(f.app, "token", object{"secret": object{"id": secret}}),
		template(f.app, "b.txt", "${token}"),
	)

	release := controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": f.app, "environmentId": f.preview})
	draft := f.draft(t, f.root, file(f.app, "a.txt", "b"))
	change := read[generated.ChangePage](t, f.root, draft+"/changes").Items[0]
	entry := ""

	for _, found := range read[generated.EntryPage](t, f.root, f.prefix+"/scopes/"+f.app.String()+"/entries").Items {
		if found.Path == "a.txt" {
			entry = f.prefix + "/entries/" + found.ID.String()
		}
	}

	focus := "applicationId=" + f.app.String() + "&environmentId=" + f.preview.String()
	effective := f.prefix + "/applications/" + f.app.String() + "/effective"
	secretPath := f.prefix + "/secrets/" + secret
	releasePath := f.prefix + "/releases/" + release.ID.String()

	return []call{
		{get, f.prefix + "/scopes/" + f.app.String() + "/entries", nil},
		{get, entry, nil},
		{get, entry + "/content", nil},
		{get, f.prefix + "/drafts", nil},
		{get, draft, nil},
		{get, draft + "/changes", nil},
		{put, draft + "/changes", file(f.app, "c.txt", "c")},
		{get, draft + "/changes/" + change.ID.String() + "/content", nil},
		{get, draft + "/preview", nil},
		{get, draft + "/diff?" + focus, nil},
		{get, f.prefix + "/revisions", nil},
		{get, f.prefix + "/revisions/1", nil},
		{get, f.prefix + "/revisions/1/entries", nil},
		{get, effective + "?environmentId=" + f.preview.String(), nil},
		{get, effective + "/content?path=a.txt&environmentId=" + f.preview.String(), nil},
		{get, f.prefix + "/secrets", nil},
		{get, secretPath, nil},
		{get, secretPath + "/versions", nil},
		{get, f.prefix + "/releases", nil},
		{get, releasePath, nil},
		{get, releasePath + "/manifest", nil},
		{get, releasePath + "/content?path=a.txt", nil},
		{post, secretPath + "/versions/1/reveal", object{}},
		{post, secretPath + "/versions", object{"value": "another secret value"}},
		{post, f.prefix + "/secrets", object{"scopeId": f.app, "name": "extra", "value": "a third secret value"}},
		{post, f.prefix + "/releases", object{"applicationId": f.app, "environmentId": f.preview}},
		{post, f.prefix + "/drafts", object{"title": "Another"}},
		{remove, draft + "/changes/" + change.ID.String(), nil},
		{post, draft + "/publish", object{}},
		{post, f.prefix + "/revisions/1/revert", object{"mode": "undo", "scopeId": f.app}},
		{remove, f.draft(t, f.root, file(f.app, "d.txt", "d")), nil},
	}
}

func TestWorkspacesAreIsolated(t *testing.T) {
	f := newFixture(t)
	other := newWorkspace(t, f.control, f.root, "second")
	calls := everyCall(t, f)

	if len(calls) != 31 {
		t.Fatalf("%d of 31 endpoints are covered", len(calls))
	}

	outsider := other.member(t, "outsider", "admin", other.base, nil)

	other.publish(t, other.root, file(other.app, "a.txt", "foreign"))

	for _, call := range calls {
		if got := f.control.Anonymous().Send(t, call.method, call.path, call.body).Status; got != 401 {
			t.Errorf("anonymous %s %s: status %d", call.method, call.path, got)
		}

		refuse(t, outsider, "not_found", call.method, call.path, call.body)

		// The same identifiers under a workspace that the caller does administer.
		moved := strings.Replace(call.path, f.prefix, other.prefix, 1)
		own := moved == other.prefix+"/drafts" || moved == other.prefix+"/revisions" ||
			moved == other.prefix+"/secrets" ||
			moved == other.prefix+"/releases" || strings.Contains(moved, "/revisions/1")

		if own && call.method == get || moved == other.prefix+"/drafts" {
			response := outsider.Send(t, call.method, moved, call.body)

			if strings.Contains(string(response.Body), f.app.String()) {
				t.Errorf("%s %s leaked another workspace: %s", call.method, moved, response.Body)
			}

			continue
		}

		refuse(t, outsider, "not_found", call.method, moved, call.body)
	}

	// Foreign identifiers inside a body.
	draft := other.draft(t, outsider)

	secret := read[generated.SecretPage](t, f.root, f.prefix+"/secrets").Items[0].ID

	refuse(t, outsider, "not_found", put, draft+"/changes", file(f.app, "a.txt", "a"))
	refuse(t, outsider, "not_found", put, draft+"/changes",
		file(other.app, "a.txt", "a", object{"environmentId": f.preview}))
	refuse(t, outsider, "invalid_selector", put, draft+"/changes",
		file(other.base, "a.txt", "a", object{"include": []uuid.UUID{f.app}}))
	refuse(t, outsider, "secret_unavailable", put, draft+"/changes",
		variable(other.app, "token", object{"secret": object{"id": secret}}))
	refuse(t, outsider, "not_found", post, other.prefix+"/secrets", object{"scopeId": f.app, "name": "x", "value": "x"})

	for _, call := range calls {
		if response := f.root.Send(t, call.method, call.path, call.body); response.Status >= 300 {
			t.Errorf("owner %s %s: status %d: %s", call.method, call.path, response.Status, response.Body)
		}
	}
}

func TestGrantLimitedToAnEnvironment(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		file(f.app, "shared.txt", "shared"),
		file(f.app, "preview.txt", "preview", object{"environmentId": f.preview}),
		file(f.app, "production.txt", "production", object{"environmentId": f.production}),
	)

	member := f.member(t, "tester", "admin", f.app, &f.preview)
	draft := f.draft(t, member)

	refuse(t, member, "forbidden", put, draft+"/changes", file(f.app, "shared.txt", "x"))
	controltest.Expect[any](t, member, 200, put, draft+"/changes",
		file(f.app, "preview.txt", "x", object{"environmentId": f.preview}))

	hidden := file(f.app, "production.txt", "x", object{"environmentId": f.production})

	if status := member.Send(t, put, draft+"/changes", hidden).Status; status != 403 && status != 404 {
		t.Fatalf("changing production returned %d", status)
	}

	publish(t, member, draft)

	paths := []string{}

	for _, entry := range read[generated.EntryPage](t, member, f.prefix+"/scopes/"+f.app.String()+"/entries").Items {
		paths = append(paths, entry.Path)
	}

	slices.Sort(paths)

	if !slices.Equal(paths, []string{"preview.txt", "shared.txt"}) {
		t.Fatalf("a preview grant lists %v", paths)
	}

	read[generated.Effective](t, member, f.effectivePath(f.app, f.preview))
	refuse(t, member, "forbidden", get, f.effectivePath(f.app, f.production), nil)

	body := object{"applicationId": f.app, "environmentId": f.production}

	refuse(t, member, "forbidden", post, f.prefix+"/releases", body)
	controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases", body)

	if page := read[generated.ReleasePage](t, member, f.prefix+"/releases"); len(page.Items) != 0 {
		t.Fatalf("a preview grant lists production releases %+v", page.Items)
	}
}

func TestReadersSeeOnlyWhatReachesThem(t *testing.T) {
	f := newFixture(t)

	const hidden = "hidden-marker"

	f.publish(t, f.root,
		file(f.base, "everyone.txt", "everyone"),
		file(f.base, hidden+"-included.txt", hidden, object{"include": []uuid.UUID{f.right}}),
		file(f.base, "partial.txt", "partial", object{"include": []uuid.UUID{f.app, f.far}}),
		file(f.base, hidden+"-excluded.txt", hidden, object{"exclude": []uuid.UUID{f.left}}),
	)
	f.publish(t, f.root, file(f.other, hidden+"-sibling.txt", hidden))
	f.publish(t, f.root, file(f.app, "own.txt", "own"))

	foreign := f.draft(t, f.root, file(f.base, hidden+"-drafted.txt", hidden))
	mixed := f.draft(t, f.root, file(f.app, "mine.txt", "x"), file(f.other, hidden+".txt", hidden))
	visible := f.draft(t, f.root, file(f.app, "mine.txt", "x"))
	empty := f.draft(t, f.root)
	viewer := f.member(t, "viewer", "viewer", f.app, nil)

	focus := "?applicationId=" + f.app.String() + "&environmentId=" + f.preview.String()

	for _, path := range []string{
		"/scopes/" + f.app.String() + "/entries",
		"/drafts", "/revisions", "/revisions/1/entries", "/revisions/3/entries", "/revisions/1",
	} {
		response := viewer.Send(t, get, f.prefix+path, nil)
		body := string(response.Body)

		if response.Status != 200 {
			t.Errorf("%s: status %d: %s", path, response.Status, body)
		}

		for _, secret := range []string{hidden, f.other.String(), f.far.String(), f.right.String()} {
			if strings.Contains(body, secret) {
				t.Errorf("%s revealed %s: %s", path, secret, body)
			}
		}
	}

	effective := f.effectivePath(f.app, f.preview)

	if len(read[generated.Effective](t, viewer, effective).Files) != 3 {
		t.Fatal("the viewer cannot see the inherited files of their application")
	}

	if body := string(viewer.Send(t, get, effective, nil).Body); strings.Contains(body, hidden) {
		t.Fatalf("effective configuration revealed %s", body)
	}

	for _, entry := range read[generated.EntryPage](t, f.root, f.prefix+"/revisions/1/entries").Items {
		path := f.prefix + "/entries/" + entry.ID.String()

		if strings.Contains(entry.Path, hidden) {
			refuse(t, viewer, "not_found", get, path, nil)
			refuse(t, viewer, "not_found", get, path+"/content", nil)
		} else {
			read[generated.Entry](t, viewer, path)
		}
	}

	refuse(t, viewer, "not_found", get, f.prefix+"/revisions/2", nil)
	refuse(t, viewer, "not_found", get, f.effectivePath(f.other, f.preview), nil)

	for _, draft := range []string{foreign, mixed, empty} {
		for _, suffix := range []string{"", "/changes", "/preview", "/diff" + focus} {
			refuse(t, viewer, "not_found", get, draft+suffix, nil)
		}
	}

	read[generated.Preview](t, viewer, visible+"/preview")
	read[generated.Diff](t, viewer, visible+"/diff"+focus)
	refuse(t, viewer, "forbidden", post, visible+"/publish", object{})
	refuse(t, viewer, "forbidden", remove, visible, nil)
	refuse(t, viewer, "forbidden", post, f.prefix+"/drafts", object{"title": "No"})
}

func TestPublicationNeedsEveryChangedScope(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "developer", "admin", f.app, nil)
	draft := f.draft(t, member, file(f.app, "a.txt", "a"))

	refuse(t, member, "forbidden", put, draft+"/changes", file(f.base, "a.txt", "a"))
	refuse(t, member, "not_found", put, draft+"/changes", file(f.other, "a.txt", "a"))

	// The grant is lost between drafting and publishing.
	if _, err := f.control.Pool.Exec(t.Context(),
		"UPDATE grants SET role = 'viewer' WHERE user_id = (SELECT id FROM users WHERE name = 'developer')",
	); err != nil {
		t.Fatal(err)
	}

	refuse(t, member, "forbidden", post, draft+"/publish", object{})
}

func TestSecretUseNeedsAccessWhereTheSecretLives(t *testing.T) {
	f := newFixture(t)
	shared := f.secret(t, f.base, nil, "shared", "value")
	own := f.secret(t, f.app, nil, "own", "value")
	sibling := f.secret(t, f.other, nil, "sibling", "value")
	limited := f.secret(t, f.app, &f.production, "limited", "value")
	member := f.member(t, "developer", "admin", f.app, nil)
	draft := f.draft(t, member)

	reference := func(id uuid.UUID, options ...object) object {
		return variable(f.app, "token", object{"secret": object{"id": id}}, options...)
	}

	for _, id := range []uuid.UUID{shared, sibling, limited, uuid.New()} {
		refuse(t, member, "secret_unavailable", put, draft+"/changes", reference(id))
	}

	refuse(t, f.root, "secret_unavailable", put, f.draft(t, f.root)+"/changes", reference(sibling))
	refuse(t, member, "secret_unavailable", put, draft+"/changes",
		variable(f.app, "token", object{"secret": object{"id": own, "version": 2}}))
	controltest.Expect[any](t, member, 200, put, draft+"/changes", reference(own))
	controltest.Expect[any](t, member, 200, put, draft+"/changes",
		reference(limited, object{"environmentId": f.production}))
	refuse(t, member, "not_found", get, f.prefix+"/secrets/"+shared.String(), nil)
	refuse(t, member, "not_found", post, f.prefix+"/secrets/"+shared.String()+"/versions/1/reveal", object{})
}

func TestSecretValuesNeverLeaveTheirEndpoint(t *testing.T) {
	logs := &controltest.Journal{}
	previous := slog.Default()

	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newFixture(t)
	calls := everyCall(t, f)
	canaries := []string{"a secret value", "another secret value", "a third secret value"}

	revealed := 0

	for _, call := range slices.Concat(calls, calls) {
		response := f.root.Send(t, call.method, call.path, call.body)

		if strings.HasSuffix(call.path, "/reveal") {
			if !strings.Contains(string(response.Body), canaries[0]) ||
				response.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("reveal returned %v %s", response.Header, response.Body)
			}

			revealed++

			continue
		}

		for _, canary := range canaries {
			if strings.Contains(string(response.Body), canary) ||
				strings.Contains(fmt.Sprint(response.Header), canary) {
				t.Errorf("%s %s returned a secret value", call.method, call.path)
			}
		}
	}

	if f.count(t, "SELECT count(*) FROM audits WHERE action = 'secret.revealed'") != revealed {
		t.Fatal("a reveal was not audited")
	}

	// A wrongly typed value must not be echoed by the decoder.
	response := f.root.Send(t, http.MethodPost, f.prefix+"/secrets",
		object{"scopeId": f.app, "name": canaries[0], "value": 1})

	if response.Status != 400 {
		t.Fatalf("a malformed secret returned %d", response.Status)
	}

	tables := []string{}

	rows, err := f.control.Pool.Query(t.Context(),
		"SELECT tablename::text FROM pg_tables WHERE schemaname = current_schema()")

	if err != nil {
		t.Fatal(err)
	}

	for rows.Next() {
		var table string

		if err := rows.Scan(&table); err != nil {
			t.Fatal(err)
		}

		tables = append(tables, table)
	}

	if err := rows.Err(); err != nil || !slices.Contains(tables, "audits") || !slices.Contains(tables, "events") {
		t.Fatalf("read tables %v: %v", tables, err)
	}

	for _, canary := range canaries {
		for _, table := range tables {
			// Text columns appear as text and bytea columns as hexadecimal.
			query := `SELECT count(*) FROM "` + table + `" AS r WHERE position($1 IN to_jsonb(r)::text) > 0
				OR position(encode(convert_to($1, 'UTF8'), 'hex') IN to_jsonb(r)::text) > 0`

			if f.count(t, query, canary) != 0 {
				t.Errorf("table %s holds a secret value", table)
			}
		}

		if strings.Contains(logs.String(), canary) || strings.Contains(f.control.Logs.String(), canary) {
			t.Error("a log holds a secret value")
		}
	}
}
