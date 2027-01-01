package configuration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// recorder is a gate that remembers what it was shown.
type recorder struct {
	refusal error

	seen configuration.Publication
}

func (gate *recorder) AdmitPublication(
	_ context.Context,
	_ pgx.Tx,
	publication configuration.Publication,
) ([]map[string]any, error) {
	gate.seen = publication

	return nil, gate.refusal
}

func (f *fixture) rootContext(t *testing.T) context.Context {
	t.Helper()

	principal := access.Principal{Kind: access.KindUser, Name: "Root"}

	err := f.control.Pool.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'root@example.com'").
		Scan(&principal.ID)

	if err != nil {
		t.Fatal(err)
	}

	return access.Attach(t.Context(), principal)
}

func (f *fixture) request(t *testing.T, draft string) configuration.Request {
	t.Helper()

	id := uuid.MustParse(draft[strings.LastIndex(draft, "/")+1:])

	return configuration.Request{Workspace: f.workspace.ID, Draft: id, Origin: configuration.OriginLoop}
}

// review returns what a gate sees for a draft without publishing it.
func (f *fixture) review(t *testing.T, draft string) configuration.Publication {
	t.Helper()

	gate := &recorder{refusal: errors.New("only reviewing")}
	_, err := configuration.NewHandler(f.control.Pool, gate, nil, nil).Publish(f.rootContext(t), f.request(t, draft))

	if !errors.Is(err, gate.refusal) {
		t.Fatalf("the gate's refusal became %v", err)
	}

	return gate.seen
}

func (f *fixture) count(t *testing.T, query string, arguments ...any) int {
	t.Helper()

	var count int

	if err := f.control.Pool.QueryRow(t.Context(), query, arguments...).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func TestRefusingGateLeavesNoRevision(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root, file(f.app, "a.txt", "a"))
	gate := &recorder{refusal: fault.Conflict("approval_required", "Approval is required.")}

	_, err := configuration.NewHandler(f.control.Pool, gate, nil, nil).Publish(f.rootContext(t), f.request(t, draft))

	if !errors.Is(err, gate.refusal) {
		t.Fatalf("publication returned %v", err)
	}

	for _, query := range []string{
		"SELECT count(*) FROM revisions",
		"SELECT count(*) FROM entries",
		"SELECT count(*) FROM entry_versions",
		"SELECT count(*) FROM audits WHERE action = 'revision.published'",
		"SELECT revision FROM workspaces",
	} {
		if found := f.count(t, query); found != 0 {
			t.Errorf("%s returned %d", query, found)
		}
	}

	if state := read[generated.Draft](t, f.root, draft).State; state != generated.Open {
		t.Fatalf("the draft is %s", state)
	}

	gate.refusal = nil

	revision, err := configuration.NewHandler(f.control.Pool, gate, nil, nil).Publish(f.rootContext(t), f.request(t, draft))

	if err != nil || revision.Number != 1 {
		t.Fatalf("an admitted publication returned %+v, %v", revision, err)
	}

	if f.count(t, "SELECT count(*) FROM revisions WHERE origin = 'loop'") != 1 {
		t.Fatal("the origin was not stored")
	}

	const audited = "SELECT count(*) FROM audits WHERE action = 'revision.published' AND details->>'origin' = 'loop'"

	if f.count(t, audited) != 1 {
		t.Fatal("the origin was not audited")
	}
}

func TestGateRunsOnlyForValidPublications(t *testing.T) {
	f := newFixture(t)
	gate := &recorder{}
	handler := configuration.NewHandler(f.control.Pool, gate, nil, nil)

	invalid := f.draft(t, f.root, template(f.app, "a.txt", "${missing}"))

	if _, err := handler.Publish(f.rootContext(t), f.request(t, invalid)); err == nil || gate.seen.Content != "" {
		t.Fatalf("an invalid draft reached the gate: %v", err)
	}

	// The system principal holds no grants, and an origin does not replace them.
	request := f.request(t, f.draft(t, f.root, file(f.app, "b.txt", "b")))
	request.Origin = configuration.OriginSystem

	if _, err := handler.Publish(t.Context(), request); err == nil || gate.seen.Content != "" {
		t.Fatalf("an unauthorised publication reached the gate: %v", err)
	}
}

func TestOnlyOnePlaceCreatesRevisions(t *testing.T) {
	insertion := regexp.MustCompile(
		`(?i)(INSERT\s+INTO|COPY)\s+(revisions|entry_versions)\b|"(revisions|entry_versions)"`,
	)
	found := []string{}

	inspect := func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		content, err := os.ReadFile(path)

		for range insertion.FindAll(content, -1) {
			found = append(found, filepath.ToSlash(path))
		}

		return err
	}

	// Only source directories. Others hold copies and files that builds remove while this runs.
	for _, root := range []string{"../../../cmd", "../../../internal"} {
		if err := filepath.WalkDir(root, inspect); err != nil {
			t.Fatal(err)
		}
	}

	const owner = "../../../internal/control/configuration/publish.go"

	if !slices.Equal(found, []string{owner, owner}) {
		t.Fatalf("revisions are created in %v", found)
	}
}

func TestDigestsFollowTheReviewedOutcome(t *testing.T) {
	f := newFixture(t)

	f.publish(t, f.root,
		file(f.base, "server.yml", "name: base\nlimit: 1\n"),
		variable(f.base, "region", object{"literal": "everywhere"}),
		template(f.base, "motd.txt", "Welcome to ${region}"),
	)

	patch := object{"scopeId": f.app, "kind": "patch", "path": "server.yml", "patch": object{
		"operations": []object{{"op": "set", "path": []string{"limit"}, "value": 2}},
	}}

	draft := f.draft(t, f.root, patch, template(f.app, "greeting.txt", "Hello ${region}"))
	first := f.review(t, draft)

	if len(first.Places) != 2 || len(first.Outcomes) != 4 {
		t.Fatalf("unexpected places %+v and outcomes %+v", first.Places, first.Outcomes)
	}

	same := func(name string, content, impact bool) configuration.Publication {
		t.Helper()

		current := f.review(t, draft)

		if (current.Content == first.Content) != content || (current.Impact == first.Impact) != impact {
			t.Fatalf("after %s the digests are %s and %s", name, current.Content, current.Impact)
		}

		return current
	}

	f.publish(t, f.root,
		file(f.far, "server.yml", "name: far\n"),
		file(f.base, "other.txt", "other"),
		file(f.app, "own.txt", "own"),
		variable(f.app, "unused", object{"literal": "x"}),
	)
	same("an unrelated publication", true, true)

	f.publish(t, f.root, file(f.base, "server.yml", "name: changed\nlimit: 1\n"))
	first = same("an ancestor publication that changes the patched file", true, false)

	f.publish(t, f.root, variable(f.left, "region", object{"literal": "here"}))
	first = same("an ancestor publication that changes a used variable", true, false)

	controltest.Expect[generated.Change](t, f.root, 200, put, draft+"/changes", merge(patch, object{"mandatory": true}))
	same("adding a flag", false, true)
}

func TestVariableChangeAffectsItsTemplatesAndWorkload(t *testing.T) {
	f := newFixture(t)

	secret := f.secret(t, f.base, nil, "token", "first")

	f.publish(t, f.root,
		template(f.app, "motd.txt", "${name}"),
		file(f.app, "plain.txt", "${name}"),
		variable(f.app, "name", object{"literal": "before"}),
		object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{
			"image": "example/app:1", "environment": object{"NAME": "${name}"},
		}},
	)

	draft := f.draft(t, f.root, variable(f.app, "name", object{"secret": object{"id": secret}},
		object{"environmentId": f.preview}))
	first := f.review(t, draft)
	paths := []string{}

	for _, outcome := range first.Outcomes {
		if outcome.Application != f.app || outcome.Environment != f.preview || outcome.Digest == "" {
			t.Errorf("unexpected outcome %+v", outcome)
		}

		paths = append(paths, outcome.Family+":"+outcome.Path)
	}

	slices.Sort(paths)

	if !slices.Equal(paths, []string{"content:motd.txt", "variable:name", "workload:workload"}) {
		t.Fatalf("the variable affects %v", paths)
	}

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/secrets/"+secret.String()+"/versions",
		object{"value": "second"})

	if current := f.review(t, draft); current.Impact != first.Impact || current.Content != first.Content {
		t.Fatal("rotating a secret that the entry follows changed a digest")
	}
}

func TestContributorsSurviveReplacedChanges(t *testing.T) {
	f := newFixture(t)
	member := f.member(t, "writer", "developer", f.app, nil)
	draft := f.draft(t, member, file(f.app, "a.txt", "a"))
	change := read[generated.ChangePage](t, member, draft+"/changes").Items[0]

	refuse(t, f.root, "forbidden", put, draft+"/changes", file(f.app, "a.txt", "b"))

	const names = "SELECT count(*) FROM draft_contributors WHERE name = $1"

	if f.count(t, names, "writer") != 1 || f.count(t, names, "Root") != 0 {
		t.Fatal("contributors do not match who edited the draft")
	}

	controltest.Expect[any](t, member, 204, remove, draft+"/changes/"+change.ID.String(), nil)

	if f.count(t, names, "writer") != 1 {
		t.Fatal("removing the change removed its contributor")
	}

	const audited = "SELECT count(*) FROM audits WHERE action = 'draft.updated' AND outcome = 'succeeded'"

	if edits := f.count(t, audited); edits != 2 {
		t.Fatalf("%d edits were audited", edits)
	}
}

func TestSubmittedDraftCannotBeEdited(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root, file(f.app, "a.txt", "a"))
	change := read[generated.ChangePage](t, f.root, draft+"/changes").Items[0]

	if _, err := f.control.Pool.Exec(t.Context(), "UPDATE drafts SET state = 'submitted'"); err != nil {
		t.Fatal(err)
	}

	refuse(t, f.root, "draft_closed", put, draft+"/changes", file(f.app, "a.txt", "b"))
	refuse(t, f.root, "draft_closed", remove, draft+"/changes/"+change.ID.String(), nil)
	refuse(t, f.root, "draft_closed", post, draft+"/publish", object{})
	refuse(t, f.root, "draft_closed", remove, draft, nil)
}
