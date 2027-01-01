package configuration_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const entered = "Vx7mQp2LzR9tKw4n"

func deciding(action string) object {
	return object{"credentials": object{"all": action}}
}

func choosing(decisions map[string]string) object {
	findings := []object{}

	for id, action := range decisions {
		findings = append(findings, object{"id": id, "action": action})
	}

	return object{"credentials": object{"findings": findings}}
}

// detected sends content that has to be refused and returns what was found.
func detected(t *testing.T, caller *controltest.Caller, method, path string, body any) []generated.CredentialFinding {
	t.Helper()

	encoded, err := json.Marshal(refuse(t, caller, "credentials_detected", method, path, body).Details)

	if err != nil {
		t.Fatal(err)
	}

	var details struct{ Findings []generated.CredentialFinding }

	if err := json.Unmarshal(encoded, &details); err != nil {
		t.Fatal(err)
	}

	if len(details.Findings) == 0 {
		t.Fatal("the refusal lists no findings")
	}

	return details.Findings
}

func (f *fixture) reveal(t *testing.T, secret uuid.UUID) string {
	t.Helper()

	return controltest.Expect[struct{ Value string }](
		t, f.root, 200, post, f.prefix+"/secrets/"+secret.String()+"/versions/1/reveal", object{},
	).Value
}

func put200(t *testing.T, caller *controltest.Caller, draft string, change object) generated.Change {
	t.Helper()

	return controltest.Expect[generated.Change](t, caller, 200, put, draft+"/changes", change)
}

func TestCredentialsAreExtractedFromEveryKind(t *testing.T) {
	f := newFixture(t)
	f.control.Seeds().Add(entered)

	workload := object{"image": "example/app:1", "environment": object{"DB_PASSWORD": entered, "MODE": "live"}}
	changes := map[string]object{
		"yaml": file(f.app, "config.yml", "# keep\ndatabase:\n  host: db\n  password: "+entered+"\ntext: ${plain}\n"),
		"patch": {
			"scopeId": f.app, "kind": "patch", "path": "server.yml", "patch": object{"operations": []object{
				{"op": "set", "path": []string{"rcon", "password"}, "value": entered},
				{"op": "set", "path": []string{"motd"}, "value": "new"},
			}},
		},
		"workload": {"scopeId": f.app, "kind": "workload", "path": "workload", "workload": workload},
		"variable": variable(f.app, "smtp.password", literal(entered)),
		"whole":    file(f.app, ".netrc", "machine example.com login a password "+entered+"\n"),
	}

	f.publish(t, f.root, file(f.left, "server.yml", "motd: old\nnote: ${plain}\n"))

	draft := f.draft(t, f.root)

	for name, change := range changes {
		findings := detected(t, f.root, put, draft+"/changes", change)

		if !findings[0].Extractable {
			t.Errorf("%s: the finding is %+v", name, findings[0])
		}

		written := put200(t, f.root, draft, merge(change, deciding("extract")))

		if len(written.Credentials.Extracted) != 1 || written.Credentials.Extracted[0].ID != findings[0].ID {
			t.Errorf("%s: the report is %+v", name, written.Credentials)
		}
	}

	publish(t, f.root, draft)

	read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview))

	for path, wanted := range map[string]string{
		"config.yml": "# keep\ndatabase:\n  host: db\n  password: ${", "server.yml": "motd: new",
	} {
		content := f.content(t, f.root, f.app, f.preview, path)

		if !strings.Contains(content, wanted) {
			t.Errorf("%s holds %q", path, content)
		}
	}

	for _, entry := range f.entries(t, f.app) {
		if entry.Kind == "variable" && (entry.Variable.Secret == nil || f.reveal(t, entry.Variable.Secret.ID) == "") {
			t.Errorf("the variable is %+v", entry)
		}
	}
}

func TestDecisionsApplyToSingleFindings(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root)
	kept := "Bq8sNd3XvT6yHc1m"
	change := file(f.app, "config.yml", "first:\n  password: "+entered+"\nsecond:\n  password: "+kept+"\n")

	findings := detected(t, f.root, put, draft+"/changes", change)

	if len(findings) != 2 || findings[0].ID == findings[1].ID {
		t.Fatalf("the findings are %+v", findings)
	}

	left := detected(t, f.root, put, draft+"/changes", merge(change, choosing(map[string]string{findings[0].ID: "extract"})))

	if len(left) != 1 || left[0].ID != findings[1].ID {
		t.Fatalf("still undecided are %+v", left)
	}

	written := put200(t, f.root, draft, merge(change, choosing(map[string]string{
		findings[0].ID: "extract", findings[1].ID: "allow",
	})))

	if len(written.Credentials.Extracted) != 1 {
		t.Fatalf("the report is %+v", written.Credentials)
	}

	f.control.Seeds().Add(entered)
	publish(t, f.root, draft)

	content := f.content(t, f.root, f.app, f.preview, "config.yml")

	if !strings.Contains(content, kept) || strings.Contains(content, entered) {
		t.Errorf("the file holds %q", content)
	}

	// The same value at the same key stays allowed, while a new one needs a decision.
	next := f.draft(t, f.root)
	allowed := "# moved\nsecond:\n  password: " + kept + "\n"

	put200(t, f.root, next, file(f.app, "config.yml", allowed))
	detected(t, f.root, put, next+"/changes", file(f.app, "config.yml", strings.ReplaceAll(allowed, kept, "Zt5gWk9PfJ2rLb7x")))
	detected(t, f.root, put, next+"/changes", file(f.app, "config.yml", strings.ReplaceAll(allowed, "second", "third")))
}

func TestWhatCannotBeExtractedCanOnlyBeAllowed(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root)
	change := object{"scopeId": f.app, "kind": "workload", "path": "workload", "workload": object{
		"image": "example/app:1", "command": []string{"serve", "--password=" + entered},
	}}
	findings := detected(t, f.root, put, draft+"/changes", change)

	if findings[0].Extractable || findings[0].Reference != nil {
		t.Fatalf("the finding is %+v", findings[0])
	}

	refuse(t, f.root, "credential_inseparable", put, draft+"/changes",
		merge(change, choosing(map[string]string{findings[0].ID: "extract"})))
	detected(t, f.root, put, draft+"/changes", merge(change, deciding("extract")))
	put200(t, f.root, draft, merge(change, deciding("allow")))
	publish(t, f.root, draft)
}

func TestDecisionsNeedTheirPermissions(t *testing.T) {
	f := newFixture(t)
	editor := f.member(t, "editor", "developer", f.app, nil)
	draft := f.draft(t, editor)
	change := variable(f.app, "db.password", literal(entered))

	f.control.Seeds().Add(entered)
	detected(t, editor, put, draft+"/changes", change)
	refuse(t, editor, "forbidden", put, draft+"/changes", merge(change, deciding("extract")))
	refuse(t, editor, "forbidden", put, draft+"/changes", merge(change, deciding("allow")))

	if page := read[generated.ChangePage](t, editor, draft+"/changes"); len(page.Items) != 0 {
		t.Errorf("a refused change was stored: %+v", page.Items)
	}
}

func TestExtractionTakesOverNoName(t *testing.T) {
	f := newFixture(t)
	change := file(f.left, "config.yml", "database:\n  password: "+entered+"\n")
	draft := f.draft(t, f.root)
	reference := *detected(t, f.root, put, draft+"/changes", change)[0].Reference

	f.publish(t, f.root, variable(f.app, reference, literal("unrelated"), deciding("allow")))
	f.secret(t, f.left, nil, reference, "another-value-in-use")
	f.control.Seeds().Add(entered)

	written := put200(t, f.root, draft, merge(change, deciding("extract")))
	name := written.Credentials.Extracted[0].Name

	if name == reference || !strings.HasPrefix(name, reference) {
		t.Fatalf("the secret is named %q", name)
	}

	publish(t, f.root, draft)

	if content := f.content(t, f.root, f.app, f.preview, "config.yml"); !strings.Contains(content, name) {
		t.Errorf("the file holds %q", content)
	}

	// An operator may store secrets, but only an administrator may keep a credential readable.
	operator := f.member(t, "operator", "operator", f.app, nil)

	put200(t, operator, f.draft(t, operator), variable(f.app, "db.password", literal(entered), deciding("extract")))
	refuse(t, operator, "forbidden", put, f.draft(t, operator)+"/changes",
		variable(f.app, "db.password", literal(entered), deciding("allow")))
}

func TestEnteringContentAgainCreatesNoSecondSecret(t *testing.T) {
	f := newFixture(t)
	change := file(f.app, "config.yml", "database:\n  password: "+entered+"\n", deciding("extract"))

	f.control.Seeds().Add(entered)
	f.publish(t, f.root, change)

	first := put200(t, f.root, f.draft(t, f.root), change)
	page := read[generated.SecretPage](t, f.root, f.prefix+"/secrets")

	if len(page.Items) != 1 || first.Credentials.Extracted[0].SecretID != page.Items[0].ID {
		t.Fatalf("the report is %+v, and there are %d secrets", first.Credentials, len(page.Items))
	}

	// Somebody who may not read the value must not learn from the answer that the guess was right.
	operator := f.member(t, "operator", "operator", f.app, nil)
	second := put200(t, operator, f.draft(t, operator), change)

	if second.Credentials.Extracted[0].SecretID == page.Items[0].ID {
		t.Error("the answer confirms the value of a secret")
	}
}

func (f *fixture) detects(t *testing.T, detection object) {
	t.Helper()

	controltest.Expect[generated.Policy](t, f.root, 201, post, f.prefix+"/policies", object{
		"kind": "detection", "scopeId": f.app, "settings": object{
			"mandatory": false, "approvals": 0, "separateAuthors": false, "separatePublisher": false,
			"detection": detection,
		},
	})
}

func TestPublishingExaminesDraftsAgain(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root, file(f.app, "notes.txt", "greeting=hello-everyone\n"), file(f.app, "b.txt", "b"))

	f.detects(t, object{"rules": []object{{"pattern": "notes.txt", "treatment": "secret", "reason": "Because"}}})

	preview := read[generated.Preview](t, f.root, draft+"/preview")
	position := slices.IndexFunc(preview.Violations, func(violation generated.Violation) bool {
		return violation.Code == "credentials_detected"
	})

	if position < 0 || preview.Violations[position].ChangeID == nil {
		t.Fatalf("the preview is %+v", preview.Violations)
	}

	change := draft + "/changes/" + preview.Violations[position].ChangeID.String() + "/credentials"
	findings := detected(t, f.root, post, draft+"/publish", object{})

	if len(findings) != 1 || findings[0].ChangeID == nil {
		t.Fatalf("the findings are %+v", findings)
	}

	detected(t, f.root, put, change, object{})
	controltest.Expect[generated.Change](t, f.root, 200, put, change, object{"all": "extract"})
	publish(t, f.root, draft)

	if content := f.content(t, f.root, f.app, f.preview, "notes.txt"); strings.Contains(content, "hello-everyone") {
		t.Errorf("the file holds %q", content)
	}
}

func TestPolicyTurnsFindingsIntoWarnings(t *testing.T) {
	f := newFixture(t)

	f.detects(t, object{"intake": "warn"})

	change := file(f.app, "config.yml", "password: "+entered+"\n")
	draft := f.draft(t, f.root)
	written := put200(t, f.root, draft, change)

	if len(written.Credentials.Warnings) != 1 || len(written.Credentials.Extracted) != 0 {
		t.Fatalf("the report is %+v", written.Credentials)
	}

	publish(t, f.root, draft)
	detected(t, f.root, put, f.draft(t, f.root)+"/changes", file(f.other, "config.yml", "password: "+entered+"\n"))
}

func TestPatchesMayReferToVariables(t *testing.T) {
	f := newFixture(t)
	secret := f.secret(t, f.app, nil, "motd", "never-shown-anywhere")
	change := object{
		"scopeId": f.app, "kind": "patch", "path": "server.yml", "template": true,
		"patch": object{"operations": []object{{"op": "set", "path": []string{"motd"}, "value": "${motd}"}}},
	}

	f.publish(t, f.root,
		file(f.left, "server.yml", "motd: old\ncost: ${price}\n"), variable(f.app, "motd", sealed(secret)), change,
	)

	// Other text of the file must not turn into a reference to a variable that does not exist.
	read[generated.Effective](t, f.root, f.effectivePath(f.app, f.preview))

	delete(change, "template")

	if inherited := put200(t, f.root, f.draft(t, f.root), change); inherited.Template == nil || !*inherited.Template {
		t.Errorf("the patch lost its setting: %+v", inherited)
	}
}

func TestAmbiguousPatchesAreNotExtracted(t *testing.T) {
	f := newFixture(t)
	draft := f.draft(t, f.root)
	change := object{"scopeId": f.app, "kind": "patch", "path": "server.yml", "patch": object{"operations": []object{
		{"op": "set", "path": []string{"rcon", "password"}, "value": entered},
		{"op": "set", "path": []string{"motd"}, "value": "${greeting}"},
	}}}

	if found := detected(t, f.root, put, draft+"/changes", change); found[0].Extractable {
		t.Errorf("the finding is %+v", found[0])
	}

	change["template"] = true

	if found := detected(t, f.root, put, draft+"/changes", change); !found[0].Extractable {
		t.Errorf("the finding is %+v", found[0])
	}
}
