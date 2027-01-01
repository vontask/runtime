package configuration_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const planted = "correct-horse-battery-7391"

func (f *fixture) conversions() string {
	return f.prefix + "/variables/conversions"
}

// entries returns the live variables of a scope by name, which must be unique there.
func (f *fixture) entries(t *testing.T, scope uuid.UUID) map[string]generated.Entry {
	t.Helper()

	found := map[string]generated.Entry{}
	page := read[generated.EntryPage](t, f.root, f.prefix+"/scopes/"+scope.String()+"/entries?limit=200")

	for _, entry := range page.Items {
		found[entry.Path] = entry
	}

	return found
}

func literal(value string) object {
	return object{"literal": value}
}

func sealed(id uuid.UUID) object {
	return object{"secret": object{"id": id}}
}

func conversionTo(target string, entries ...uuid.UUID) object {
	return object{"to": target, "entryIds": entries}
}

func (f *fixture) protect(t *testing.T, caller *controltest.Caller, entries ...uuid.UUID) generated.Conversion {
	t.Helper()

	return controltest.Expect[generated.Conversion](t, caller, 201, post, f.conversions(), conversionTo("secret", entries...))
}

func (f *fixture) foresee(t *testing.T, caller *controltest.Caller, body object) generated.ConversionPreview {
	t.Helper()

	return controltest.Expect[generated.ConversionPreview](t, caller, 200, post, f.conversions()+"/preview", body)
}

// confirm returns the body with the confirmation of a new preview.
func (f *fixture) confirm(t *testing.T, caller *controltest.Caller, body object) object {
	t.Helper()

	preview := f.foresee(t, caller, body)

	if preview.Confirmation == nil || preview.ConfirmationExpiresAt == nil {
		t.Fatalf("the preview has no confirmation: %+v", preview)
	}

	return merge(maps.Clone(body), object{"confirmation": *preview.Confirmation})
}

func failedEntries(t *testing.T, failure generated.ErrorDetail) map[string]string {
	t.Helper()

	encoded, err := json.Marshal(failure.Details)

	if err != nil {
		t.Fatal(err)
	}

	var details struct {
		Entries []struct{ EntryID, Name, Code string }
	}

	if err := json.Unmarshal(encoded, &details); err != nil {
		t.Fatal(err)
	}

	found := map[string]string{}

	for _, entry := range details.Entries {
		found[entry.Name] = entry.Code
	}

	return found
}

func TestConversionChangesNoResolvedFile(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		variable(f.left, "db.password", literal(planted), deciding("allow"), object{"mandatory": true, "exclude": []uuid.UUID{f.other}}),
		variable(f.app, "app.name", literal("demo")),
		merge(template(f.left, "server.conf", "password=${db.password} ${app.name}\n"), object{"include": []uuid.UUID{f.app}}),
		template(f.app, "app.conf", "p=${db.password}\n"),
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{
			"image": "example/app:1", "environment": object{"PASSWORD": "${db.password}"},
		}},
	)

	entry := f.entries(t, f.left)["db.password"]
	path := f.effectivePath(f.app, f.preview)
	before := read[generated.Effective](t, f.root, path)

	preview := f.foresee(t, f.root, conversionTo("secret", entry.ID))
	item := preview.Items[0]

	if preview.Confirmation != nil || preview.BaseRevision != 1 || len(preview.Violations) != 0 || len(item.Blockers) != 0 {
		t.Fatalf("the preview is %+v", preview)
	}

	// The variable excludes one of the two applications beneath it, and there are two environments.
	if item.ApplicationCount != 2 || !item.Applications[0].Inherited || !item.Applications[0].Workload ||
		!slices.Equal(item.Applications[0].Files, []string{"app.conf", "server.conf"}) {
		t.Fatalf("the affected applications are %+v", item.Applications)
	}

	converted := f.protect(t, f.root, entry.ID)

	if converted.Revision == nil || converted.Revision.Number != 2 || converted.DraftID != nil {
		t.Fatalf("the conversion is %+v", converted)
	}

	protected := f.entries(t, f.left)["db.password"]

	if protected.ID != entry.ID || !protected.Mandatory || !slices.Equal(protected.Exclude, []uuid.UUID{f.other}) ||
		protected.Variable.Literal != nil || protected.Variable.Secret == nil || protected.Variable.Secret.Version != nil {
		t.Fatalf("the entry became %+v", protected)
	}

	after := read[generated.Effective](t, f.root, path)

	if !equalFiles(before.Files, after.Files) || string(before.Workload) != string(after.Workload) {
		t.Fatal("the resolved files or the workload changed")
	}

	secret := read[generated.Secret](t, f.root, f.prefix+"/secrets/"+protected.Variable.Secret.ID.String())

	if secret.Name != "db.password" || secret.ScopeID != f.left || secret.EnvironmentID != nil || *secret.Unused {
		t.Fatalf("the secret is %+v", secret)
	}

	revealed := controltest.Expect[generated.VersionRevealed](
		t, f.root, 200, post, f.prefix+"/secrets/"+secret.ID.String()+"/versions/1/reveal", nil,
	)

	if revealed.Value != planted {
		t.Fatal("the secret holds another value")
	}

	// The way back restores the value exactly, and the digest of everything that a release contains.
	body := f.confirm(t, f.root, conversionTo("plaintext", entry.ID))

	f.control.Disclose(t, planted)
	controltest.Expect[generated.Conversion](t, f.root, 201, post, f.conversions(), body)

	restored := read[generated.Effective](t, f.root, path)

	if restored.Digest != before.Digest {
		t.Fatal("converting there and back changed the release")
	}

	if !*read[generated.Secret](t, f.root, f.prefix+"/secrets/"+secret.ID.String()).Unused {
		t.Fatal("the secret that was left behind is not marked as unused")
	}

	for action, wanted := range map[string]int{
		"variable.protected": 1, "variable.exposed": 1, "secret.created": 1, "revision.published": 3,
	} {
		if found := f.count(t, "SELECT count(*) FROM audits WHERE action = $1 AND outcome = 'succeeded'", action); found != wanted {
			t.Errorf("%s was recorded %d times", action, found)
		}
	}

	const complete = `
		SELECT count(*) FROM audits WHERE action IN ('variable.protected', 'variable.exposed')
			AND details->>'name' = 'db.password' AND details->>'secretName' = 'db.password'
			AND details->>'secretVersion' = '1' AND revision IN (2, 3) AND scope_id = $1 AND resource_id = $2`

	if f.count(t, complete, f.left, entry.ID) != 2 {
		t.Error("the audit records are incomplete")
	}

	// Both servers and people decide from the events, so they must not carry the value either.
	if f.count(t, "SELECT count(*) FROM audits WHERE details::text LIKE '%' || $1 || '%'", planted) != 0 {
		t.Error("an audit record holds the value")
	}
}

func equalFiles(left []generated.EffectiveFile, right []generated.EffectiveFile) bool {
	return slices.EqualFunc(left, right, func(one generated.EffectiveFile, other generated.EffectiveFile) bool {
		return one.Path == other.Path && one.Digest == other.Digest && one.Template == other.Template
	})
}

func TestManyVariablesConvertTogether(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		variable(f.base, "a.token", literal("value-for-a-0001"), deciding("allow")),
		variable(f.app, "a.token", literal("value-for-a-0002"), deciding("allow")),
		variable(f.app, "b.token", literal("value-for-b-0001"), deciding("allow"), object{"environmentId": f.production}),
		variable(f.far, "c.token", literal("value-for-c-0001"), deciding("allow")),
	)

	base, app := f.entries(t, f.base), f.entries(t, f.app)
	ids := []uuid.UUID{base["a.token"].ID, app["b.token"].ID}
	converted := f.protect(t, f.root, ids...)

	if len(converted.Items) != 2 || converted.Items[0].EntryID != ids[0] || converted.Items[1].Secret == nil {
		t.Fatalf("the result is %+v", converted)
	}

	// The override is an entry of its own and was not selected.
	if override := f.entries(t, f.app)["a.token"]; override.Variable.Literal == nil || override.Revision != 1 {
		t.Fatalf("the override became %+v", override)
	}

	if f.count(t, "SELECT count(*) FROM revisions") != 2 || f.count(t, "SELECT change_count FROM revisions WHERE number = 2") != 2 {
		t.Fatal("the conversion is not one revision")
	}

	body := f.confirm(t, f.root, conversionTo("plaintext", ids...))

	f.control.Disclose(t, "value-for-a-0001", "value-for-b-0001")

	exposed := controltest.Expect[generated.Conversion](t, f.root, 201, post, f.conversions(), body)

	if exposed.Revision.Number != 3 || exposed.Items[0].History != nil || *exposed.Items[0].Secret.Version != 1 {
		t.Fatalf("the result is %+v", exposed)
	}

	if value := f.entries(t, f.app)["b.token"].Variable.Literal; value == nil || *value != "value-for-b-0001" {
		t.Fatal("a value was not restored")
	}
}

func TestConversionNeedsEveryPermission(t *testing.T) {
	f := newFixture(t)
	held := f.secret(t, f.base, nil, "shared", planted)

	f.publish(t, f.root,
		variable(f.left, "plain", literal("nothing special")),
		variable(f.app, "strict", literal("nothing special"), object{"mandatory": true}),
		variable(f.app, "sealed", sealed(held)),
	)

	app, left := f.entries(t, f.app), f.entries(t, f.left)
	viewer := f.member(t, "viewer", "viewer", f.base, nil)
	developer := f.member(t, "developer", "developer", f.base, nil)
	operator := f.member(t, "operator", "operator", f.app, nil)
	local := f.member(t, "local", "admin", f.app, nil)
	stranger := f.member(t, "stranger", "admin", f.far, nil)

	for _, attempt := range []struct {
		caller *controltest.Caller
		code   string
		to     string
		entry  uuid.UUID
	}{
		{viewer, "forbidden", "secret", left["plain"].ID},
		{developer, "forbidden", "secret", left["plain"].ID},
		// This one reads the variable because it inherits it, and may only write below it.
		{operator, "forbidden", "secret", left["plain"].ID},
		{operator, "forbidden", "plaintext", app["sealed"].ID},
		// An administrator of the application must not disclose a secret that belongs to everybody.
		{local, "forbidden", "plaintext", app["sealed"].ID},
		{stranger, "not_found", "secret", left["plain"].ID},
		{stranger, "not_found", "plaintext", app["sealed"].ID},
	} {
		body := conversionTo(attempt.to, attempt.entry)
		failure := refuse(t, attempt.caller, attempt.code, post, f.conversions(), body)

		refuse(t, attempt.caller, attempt.code, post, f.conversions()+"/preview", body)

		if failure.Details == nil {
			t.Errorf("the refusal names no variable: %+v", failure)
		}
	}

	if f.count(t, "SELECT count(*) FROM revisions") != 1 || f.count(t, "SELECT count(*) FROM secrets") != 1 {
		t.Fatal("a refused conversion left something behind")
	}

	f.protect(t, operator, app["strict"].ID)
}

func TestExposingNeedsAFittingConfirmation(t *testing.T) {
	f := newFixture(t)
	first, second := f.secret(t, f.app, nil, "first", planted), f.secret(t, f.app, nil, "second", planted+"-2")

	f.publish(t, f.root, variable(f.app, "one", sealed(first)), variable(f.app, "two", sealed(second)))

	entries := f.entries(t, f.app)
	one, two := entries["one"].ID, entries["two"].ID
	body := conversionTo("plaintext", one)
	other := f.member(t, "other", "admin", f.base, nil)
	path := f.conversions()

	refuse(t, f.root, "confirmation_required", post, path, body)
	refuse(t, f.root, "confirmation_required", post, path, merge(maps.Clone(body), object{"confirmation": "invented"}))

	confirmed := f.confirm(t, f.root, body)

	refuse(t, other, "confirmation_required", post, path, confirmed)
	refuse(t, f.root, "confirmation_stale", post, path, merge(maps.Clone(confirmed), object{"entryIds": []uuid.UUID{one, two}}))

	draft := f.draft(t, f.root)
	id := draft[strings.LastIndex(draft, "/")+1:]

	refuse(t, f.root, "confirmation_stale", post, path, merge(maps.Clone(confirmed), object{"draftId": id}))

	rotate := func() {
		controltest.Expect[any](t, f.root, 201, post, f.prefix+"/secrets/"+first.String()+"/versions", object{"value": planted + "-3"})
	}

	rotate()
	refuse(t, f.root, "confirmation_stale", post, path, confirmed)

	confirmed = f.confirm(t, f.root, body)
	f.publish(t, f.root, file(f.far, "unrelated.txt", "changed"))
	refuse(t, f.root, "confirmation_stale", post, path, confirmed)

	confirmed = f.confirm(t, f.root, body)

	if _, err := f.control.Pool.Exec(t.Context(), "UPDATE conversion_confirmations SET expires_at = now()"); err != nil {
		t.Fatal(err)
	}

	refuse(t, f.root, "confirmation_required", post, path, confirmed)

	if f.count(t, "SELECT count(*) FROM entry_versions WHERE literal IS NOT NULL") != 0 {
		t.Fatal("a value was exposed")
	}

	confirmed = f.confirm(t, f.root, body)

	// The remaining secret starts with the same text, so both count as disclosed.
	f.control.Disclose(t, planted, planted+"-3")

	// Only one of two requests with the same confirmation succeeds.
	statuses := make([]int, 2)

	var requests sync.WaitGroup

	for index := range statuses {
		requests.Go(func() {
			statuses[index] = f.root.Send(t, post, path, confirmed).Status
		})
	}

	requests.Wait()
	slices.Sort(statuses)

	if statuses[0] != 201 || statuses[1] != 409 {
		t.Fatalf("two requests with one confirmation returned %v", statuses)
	}

	if value := f.entries(t, f.app)["one"].Variable.Literal; value == nil || *value != planted+"-3" {
		t.Fatal("another version was exposed than the one in use")
	}

	if f.count(t, "SELECT count(*) FROM entry_versions WHERE literal = $1", planted) != 0 {
		t.Fatal("an earlier version was exposed too")
	}
}

func TestOneBlockedVariableStopsAll(t *testing.T) {
	f := newFixture(t)
	held := f.secret(t, f.app, nil, "taken", planted)

	f.publish(t, f.root,
		variable(f.app, "fine", literal("some value")),
		variable(f.app, "empty", literal("")),
		variable(f.app, "taken", literal("some value")),
		variable(f.app, "long", literal(strings.Repeat("é", 65537))),
		variable(f.app, "sealed", sealed(held)),
		file(f.app, "a.txt", "a"),
	)

	entries := f.entries(t, f.app)
	ids := []uuid.UUID{}

	for _, name := range []string{"fine", "empty", "taken", "long", "sealed", "a.txt"} {
		ids = append(ids, entries[name].ID)
	}

	found := failedEntries(t, refuse(t, f.root, "conversion_blocked", post, f.conversions(), conversionTo("secret", ids...)))
	wanted := map[string]string{
		"empty": "value_empty", "taken": "secret_exists", "long": "value_too_large", "sealed": "already_secret",
		"a.txt": "not_a_variable",
	}

	if !maps.Equal(found, wanted) {
		t.Fatalf("the refusal names %v", found)
	}

	preview := f.foresee(t, f.root, conversionTo("secret", ids...))

	if len(preview.Items) != 6 || len(preview.Items[0].Blockers) != 0 || preview.Items[2].Blockers[0].Code != "secret_exists" {
		t.Fatalf("the preview is %+v", preview.Items)
	}

	preview = f.foresee(t, f.root, conversionTo("plaintext", entries["fine"].ID))

	if preview.Confirmation != nil || preview.Items[0].Blockers[0].Code != "already_plaintext" {
		t.Fatalf("the preview is %+v", preview)
	}

	missing := uuid.New()

	refuse(t, f.root, "not_found", post, f.conversions(), conversionTo("secret", entries["fine"].ID, missing))

	if f.count(t, "SELECT count(*) FROM revisions") != 1 || f.count(t, "SELECT count(*) FROM secrets") != 1 ||
		f.count(t, "SELECT count(*) FROM drafts") != 1 {
		t.Fatal("a refused conversion left something behind")
	}
}

func TestFailureInTheMiddleLeavesNothing(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, variable(f.app, "a", literal("value one")), variable(f.app, "b", literal("value two")))

	entries := f.entries(t, f.app)

	// The first secret is stored before the second one fails.
	if _, err := f.control.Pool.Exec(t.Context(), "ALTER TABLE secrets ADD CHECK (name <> 'b')"); err != nil {
		t.Fatal(err)
	}

	response := f.root.Send(t, post, f.conversions(), conversionTo("secret", entries["a"].ID, entries["b"].ID))

	if response.Status != 500 {
		t.Fatalf("the conversion returned %d: %s", response.Status, response.Body)
	}

	for _, query := range []string{
		"SELECT count(*) FROM secrets",
		"SELECT count(*) FROM secret_versions",
		"SELECT count(*) - 1 FROM drafts",
		"SELECT count(*) - 1 FROM revisions",
		"SELECT count(*) FROM entry_versions WHERE secret_id IS NOT NULL",
		"SELECT count(*) FROM audits WHERE action IN ('variable.protected', 'secret.created')",
	} {
		if found := f.count(t, query); found != 0 {
			t.Errorf("%s returned %d", query, found)
		}
	}
}

func TestSecretLeftBehindIsReused(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, variable(f.app, "token", literal("the first value")))

	id := f.entries(t, f.app)["token"].ID
	first := f.protect(t, f.root, id).Items[0].Secret.ID
	body := f.confirm(t, f.root, conversionTo("plaintext", id))

	controltest.Expect[any](t, f.root, 201, post, f.conversions(), body)
	f.publish(t, f.root, variable(f.app, "token", literal("the second value")))

	again := f.protect(t, f.root, id)

	if again.Items[0].Secret.ID != first {
		t.Fatal("the conversion created another secret")
	}

	if secret := read[generated.Secret](t, f.root, f.prefix+"/secrets/"+first.String()); secret.LatestVersion != 2 {
		t.Fatalf("the secret is %+v", secret)
	}

	// Another variable now uses the secret, so its next version would change that variable too.
	body = f.confirm(t, f.root, conversionTo("plaintext", id))

	f.publish(t, f.root, variable(f.app, "second", sealed(first)))
	refuse(t, f.root, "confirmation_stale", post, f.conversions(), body)
	controltest.Expect[any](t, f.root, 201, post, f.conversions(), f.confirm(t, f.root, conversionTo("plaintext", id)))
	refuse(t, f.root, "secret_exists", post, f.conversions(), conversionTo("secret", id))

	page := read[generated.EntryPage](t, f.root, f.prefix+"/secrets/"+first.String()+"/variables")

	if len(page.Items) != 1 || page.Items[0].Path != "second" {
		t.Fatalf("the secret is used by %+v", page.Items)
	}
}

func TestSettingBlocksProtection(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		variable(f.app, "level", literal("some value")),
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{
			"image": "example/app:1",
			"settings": []object{{
				"path": "server.properties", "patch": object{"operations": []object{
					{"op": "set", "path": []string{"level"}, "value": "${level}"},
				}},
			}},
		}},
	)

	id := f.entries(t, f.app)["level"].ID
	failure := refuse(t, f.root, "secret_in_setting", post, f.conversions(), conversionTo("secret", id))

	if failure.Details == nil {
		t.Fatal("the refusal lists no violation")
	}

	preview := f.foresee(t, f.root, conversionTo("secret", id))

	if len(preview.Violations) == 0 || !preview.Violations[0].Introduced || *preview.Violations[0].Path != "level" {
		t.Fatalf("the preview is %+v", preview)
	}
}

func TestHistoryIsCounted(t *testing.T) {
	f := newFixture(t)
	plain := variable(f.left, "db.password", literal("some old value"), deciding("allow"))

	f.publish(t, f.root, plain, template(f.app, "a.conf", "${db.password}"))
	f.release(t, f.app, f.production)
	f.publish(t, f.root, variable(f.left, "db.password", literal("another value"), deciding("allow")))
	f.release(t, f.app, f.production)
	f.publish(t, f.root, plain)
	f.release(t, f.app, f.preview)
	f.draft(t, f.root, plain)

	// Another place, and the same value under another name, are not this variable.
	f.publish(t, f.root, variable(f.far, "db.password", literal("some old value"), deciding("allow")),
		variable(f.left, "other", literal("some old value")))

	history := f.protect(t, f.root, f.entries(t, f.left)["db.password"].ID).Items[0].History

	if history == nil || !slices.Equal(history.RevisionNumbers, []int64{3, 1}) || history.RevisionCount != 2 ||
		history.DraftCount != 3 || history.ReleaseCount != 2 {
		t.Fatalf("the history is %+v", history)
	}
}

func (f *fixture) release(t *testing.T, application, environment uuid.UUID) {
	t.Helper()

	controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": application, "environmentId": environment})
}

func TestDraftRecordsOnlyTheIntention(t *testing.T) {
	f := newFixture(t)
	held := f.secret(t, f.app, nil, "db.password", planted)

	f.publish(t, f.root,
		variable(f.app, "db.password", sealed(held)),
		variable(f.app, "plain", literal("nothing special")),
		template(f.app, "a.conf", "${db.password}"),
	)

	entries := f.entries(t, f.app)
	id := entries["db.password"].ID
	draft := f.draft(t, f.root)
	holder := object{"draftId": draft[strings.LastIndex(draft, "/")+1:]}

	refuse(t, f.root, "confirmation_required", post, f.conversions(), merge(conversionTo("plaintext", id), holder))
	controltest.Expect[any](t, f.root, 201, post, f.conversions(), merge(conversionTo("secret", entries["plain"].ID), holder))

	result := controltest.Expect[generated.Conversion](t, f.root, 201, post, f.conversions(),
		f.confirm(t, f.root, merge(conversionTo("plaintext", id), holder)))

	if result.DraftID == nil || result.Revision != nil {
		t.Fatalf("the result is %+v", result)
	}

	if found := failedEntries(t, refuse(t, f.root, "already_drafted", post, f.conversions(),
		merge(conversionTo("secret", entries["plain"].ID), holder))); found["plain"] != "already_drafted" {
		t.Fatalf("the refusal names %v", found)
	}

	changes := map[string]generated.Change{}

	for _, change := range read[generated.ChangePage](t, f.root, draft+"/changes").Items {
		changes[change.Path] = change
	}

	exposure, protection := changes["db.password"], changes["plain"]

	if exposure.Conversion == nil || *exposure.Conversion != generated.ConversionPlaintext ||
		*exposure.Variable.Secret.Version != 1 || protection.Variable != nil {
		t.Fatalf("the changes are %+v", changes)
	}

	query := "?applicationId=" + f.app.String() + "&environmentId=" + f.production.String()
	diff := read[generated.Diff](t, f.root, draft+"/diff"+query)

	if len(diff.Variables) != 2 || diff.Variables[0].Conversion == nil || len(diff.Files) != 0 {
		t.Fatalf("the comparison is %+v", diff)
	}

	read[generated.Effective](t, f.root, f.effectivePath(f.app, f.production)+"&draftId="+holder["draftId"].(string))

	if preview := read[generated.Preview](t, f.root, draft+"/preview"); len(preview.Items) != 2 || len(preview.Violations) != 0 {
		t.Fatalf("the preview is %+v", preview)
	}

	if f.count(t, "SELECT count(*) FROM secrets WHERE name = 'plain'") != 0 {
		t.Fatal("a draft created a secret")
	}

	// Whoever publishes needs the same permission as whoever recorded the intention.
	publisher := f.member(t, "publisher", "operator", f.base, nil)

	refuse(t, publisher, "forbidden", post, draft+"/publish", object{})

	// Reaching this line without a leak is part of the contract: the value has appeared nowhere so far.
	f.control.Disclose(t, planted)
	publish(t, f.root, draft)

	published := f.entries(t, f.app)

	if value := published["db.password"].Variable.Literal; value == nil || *value != planted {
		t.Fatal("the value was not published")
	}

	if published["plain"].Variable.Secret == nil {
		t.Fatal("the other variable was not protected")
	}

	if f.count(t, "SELECT count(*) FROM draft_changes WHERE literal = $1", planted) != 0 {
		t.Fatal("the draft holds the value")
	}
}

func TestRotationInvalidatesADraftedExposure(t *testing.T) {
	f := newFixture(t)
	held := f.secret(t, f.app, nil, "token", planted)

	f.publish(t, f.root, variable(f.app, "token", sealed(held)), variable(f.app, "plain", literal("nothing special")))

	entries := f.entries(t, f.app)
	draft := f.draft(t, f.root)
	holder := object{"draftId": draft[strings.LastIndex(draft, "/")+1:]}

	controltest.Expect[any](t, f.root, 201, post, f.conversions(),
		f.confirm(t, f.root, merge(conversionTo("plaintext", entries["token"].ID), holder)))
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/secrets/"+held.String()+"/versions", object{"value": planted + "-2"})
	refuse(t, f.root, "conversion_stale", post, draft+"/publish", object{})

	if violations := read[generated.Preview](t, f.root, draft+"/preview").Violations; len(violations) != 1 ||
		violations[0].Code != "conversion_stale" || !violations[0].Introduced {
		t.Fatalf("the preview lists %+v", violations)
	}

	// An unrelated secret can take the name while a draft waits.
	draft = f.draft(t, f.root)
	holder = object{"draftId": draft[strings.LastIndex(draft, "/")+1:]}

	controltest.Expect[any](t, f.root, 201, post, f.conversions(), merge(conversionTo("secret", entries["plain"].ID), holder))
	f.secret(t, f.app, nil, "plain", "something unrelated")
	refuse(t, f.root, "secret_exists", post, draft+"/publish", object{})

	// An ordinary edit replaces the intention.
	controltest.Expect[any](t, f.root, 200, put, draft+"/changes", variable(f.app, "plain", literal("edited")))

	if publish(t, f.root, draft); *f.entries(t, f.app)["plain"].Variable.Literal != "edited" {
		t.Fatal("the edit was not published")
	}

	// The entry has changed since this draft was started.
	draft = f.draft(t, f.root)
	holder = object{"draftId": draft[strings.LastIndex(draft, "/")+1:]}

	f.publish(t, f.root, variable(f.app, "plain", literal("edited again")))
	refuse(t, f.root, "conflict", post, f.conversions(), merge(conversionTo("secret", entries["plain"].ID), holder))
}

func TestConcurrentConversionsAndEdits(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root, variable(f.app, "token", literal("the original")), template(f.app, "a.conf", "${token}"))

	id := f.entries(t, f.app)["token"].ID
	edits := f.draft(t, f.root, variable(f.app, "token", literal("the edit")))
	statuses := make([]int, 5)

	var requests sync.WaitGroup

	for index := range 4 {
		requests.Go(func() {
			statuses[index] = f.root.Send(t, post, f.conversions(), conversionTo("secret", id)).Status
		})
	}

	requests.Go(func() {
		statuses[4] = f.root.Send(t, post, edits+"/publish", object{}).Status
	})

	requests.Wait()

	converted := 0

	for _, status := range statuses[:4] {
		if status == 201 {
			converted++
		} else if status != 422 {
			t.Errorf("a conversion returned %d", status)
		}
	}

	// The edit wins, is refused as a conflict, or is converted after it won. A second secret never appears.
	if converted != 1 || f.count(t, "SELECT count(*) FROM secret_versions") != 1 {
		t.Fatalf("%d conversions succeeded, and the edit returned %d", converted, statuses[4])
	}
}
