package templates_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete
)

type object = map[string]any

type fixture struct {
	control *controltest.Control
	root    *controltest.Caller
	prefix  string

	base, group, app, other, environment uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	control := controltest.Start(t)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")
	f := &fixture{control: control, root: root, prefix: prefix, base: workspace.RootScopeID}

	f.group = f.scope(t, f.base, "group", "games")
	f.app = f.scope(t, f.group, "application", "lobby")
	f.other = f.scope(t, f.base, "application", "bot")
	f.environment = controltest.Expect[generated.Environment](t, root, 201, post, prefix+"/environments",
		object{"slug": "live", "name": "live"}).ID

	return f
}

func (f *fixture) scope(t *testing.T, parent uuid.UUID, kind, slug string) uuid.UUID {
	return controltest.Expect[generated.Scope](t, f.root, 201, post, f.prefix+"/scopes",
		object{"parentId": parent, "kind": kind, "slug": slug, "name": slug}).ID
}

func (f *fixture) member(t *testing.T, name, role string, scope uuid.UUID) *controltest.Caller {
	email := name + "@example.com"
	created := controltest.Expect[generated.Member](t, f.root, 201, post, f.prefix+"/members",
		object{"email": email, "name": name, "password": controltest.Password})

	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants",
		object{"subjectId": created.UserID, "subjectKind": "user", "role": role, "scopeId": scope})

	return f.control.Enter(t, email)
}

func (f *fixture) draft(t *testing.T) string {
	return f.prefix + "/drafts/" + controltest.Expect[generated.Draft](
		t, f.root, 201, post, f.prefix+"/drafts", object{"title": "Draft"}).ID.String()
}

func (f *fixture) apply(t *testing.T, body object) string {
	draft := f.draft(t)
	controltest.Expect[generated.ChangeList](t, f.root, 200, put, draft+"/template", body)

	return draft
}

func (f *fixture) diff(t *testing.T, draft string) generated.Diff {
	return controltest.Expect[generated.Diff](t, f.root, 200, get,
		draft+"/diff?applicationId="+f.app.String()+"&environmentId="+f.environment.String(), nil)
}

func definition(image string) object {
	return object{
		"workload": object{"image": image, "environment": object{"SIZE": "${size}"}},
		"files":    []object{{"path": "server.yml", "text": "motd: ${motd}\n", "template": true}},
		"variables": []object{
			{"name": "motd", "type": "text", "required": true, "maxLength": 10},
			{"name": "size", "type": "integer", "default": "5", "minimum": 1},
			{"name": "token", "type": "secret"},
		},
	}
}

func literal(name, value string) object {
	return object{"name": name, "source": object{"literal": value}}
}

func TestApplicationsPinTemplateVersions(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates"
	made := controltest.Expect[generated.Template](t, f.root, 201, post, path,
		object{"scopeId": f.group, "name": "Paper", "definition": definition("example/paper:1")})
	own := path + "/" + made.ID.String()

	if made.LatestVersion != 1 {
		t.Fatalf("created %+v", made)
	}
	controltest.Refuse(t, f.root, "name_taken", post, path,
		object{"scopeId": f.group, "name": "Paper", "definition": object{}})
	controltest.Refuse(t, f.root, "template_invalid", post, path,
		object{"scopeId": f.group, "name": "Bad", "definition": object{"workload": object{"image": "a", "wrong": 1}}})
	controltest.Refuse(t, f.root, "template_invalid", post, path, object{"scopeId": f.group, "name": "Bad",
		"definition": object{"variables": []object{{"name": "token", "type": "secret", "default": "value"}}}})

	// Each requirement of the template is enforced where the configuration is published.
	pin := object{"scopeId": f.app, "templateId": made.ID}
	draft := f.apply(t, pin)
	controltest.Refuse(t, f.root, "variable_required", post, draft+"/publish", object{})
	pin["variables"] = []object{literal("motd", "far too long for this")}
	controltest.Refuse(t, f.root, "variable_invalid", post, f.apply(t, pin)+"/publish", object{})
	pin["variables"] = []object{literal("motd", "hello"), literal("token", "plain")}
	controltest.Refuse(t, f.root, "variable_invalid", post, f.apply(t, pin)+"/publish", object{})

	pin["variables"] = []object{literal("motd", "hello")}
	controltest.Expect[generated.Revision](t, f.root, 201, post, f.apply(t, pin)+"/publish", object{})

	// A new version reaches nobody until a published draft pins it.
	next := definition("example/paper:2")
	second := controltest.Expect[generated.TemplateVersion](t, f.root, 201, post, own+"/versions",
		object{"definition": next, "note": "Newer"})
	again := controltest.Expect[generated.TemplateVersion](t, f.root, 201, post, own+"/versions", object{"definition": next})
	if second.Version != 2 || again.Version != 2 {
		t.Fatalf("versions %d and %d", second.Version, again.Version)
	}
	release := func() string {
		built := controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
			object{"applicationId": f.app, "environmentId": f.environment})
		response := f.root.Send(t, get, f.prefix+"/releases/"+built.ID.String()+"/manifest", nil)
		if strings.Contains(string(response.Body), `"template":{`) {
			t.Fatalf("the pin reached the manifest: %s", response.Body)
		}
		return string(response.Body)
	}
	if manifest := release(); !strings.Contains(manifest, "example/paper:1") {
		t.Fatalf("manifest %s", manifest)
	}

	// The effect of an upgrade shows before it is published, and what the application says for itself is kept.
	controltest.Expect[any](t, f.root, 200, put, f.draft(t)+"/changes", object{"scopeId": f.app, "kind": "workload",
		"path": "workload", "workload": object{"template": object{"id": made.ID, "version": 1}, "command": []string{"run"}}})
	upgrade := f.apply(t, object{"scopeId": f.app, "templateId": made.ID})
	if diff := f.diff(t, upgrade); !diff.WorkloadChanged || len(diff.Files) != 0 || len(diff.Variables) != 0 {
		t.Fatalf("difference %+v", diff)
	}
	controltest.Expect[generated.Revision](t, f.root, 201, post, upgrade+"/publish", object{})
	if manifest := release(); !strings.Contains(manifest, "example/paper:2") {
		t.Fatalf("manifest %s", manifest)
	}
	uses := controltest.Expect[generated.TemplateUsePage](t, f.root, 200, get, own+"/uses", nil).Items
	if len(uses) != 1 || uses[0].Version != 2 || uses[0].ScopeID != f.app {
		t.Fatalf("uses %+v", uses)
	}

	// The template belongs to one group, so an application outside it cannot use it.
	controltest.Refuse(t, f.root, "template_unavailable", put, f.draft(t)+"/template",
		object{"scopeId": f.other, "templateId": made.ID})
	controltest.Refuse(t, f.root, "template_unavailable", put, f.draft(t)+"/template",
		object{"scopeId": f.app, "templateId": made.ID, "version": 9})

	// An archived template keeps working where it is used and starts nowhere else.
	controltest.Expect[any](t, f.root, 204, remove, own, nil)
	controltest.Expect[any](t, f.root, 204, remove, own, nil)
	f.apply(t, pin)
	pin["scopeId"] = f.scope(t, f.group, "application", "arena")
	controltest.Refuse(t, f.root, "template_unavailable", put, f.draft(t)+"/template", pin)
	controltest.Refuse(t, f.root, "template_archived", post, own+"/versions", object{"definition": object{}})
	if manifest := release(); !strings.Contains(manifest, "example/paper:2") {
		t.Fatalf("manifest %s", manifest)
	}
	if page := controltest.Expect[generated.TemplatePage](t, f.root, 200, get, path, nil); len(page.Items) != 0 {
		t.Fatalf("listed %+v", page.Items)
	}

	restored := controltest.Expect[generated.Template](t, f.root, 200, post, own+"/restore", nil)

	if restored.ArchivedAt != nil || restored.LatestVersion != 2 {
		t.Fatalf("restored %+v", restored)
	}

	audit := string(f.root.Send(t, get, f.prefix+"/audit?outcome=succeeded&resourceId="+made.ID.String(), nil).Body)
	for _, action := range []string{"template.created", "template.version_created", "template.archived", "template.restored"} {
		if strings.Count(audit, `"`+action+`"`) != 1 {
			t.Errorf("%s: %s", action, audit)
		}
	}
}

func TestTemplateProceduresKeepCommandUserAndCPU(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates"
	definition := object{
		"workload": object{
			"image": "example/app:1", "mount": "/data",
			"install": object{
				"image": "example/tools:1", "command": []string{"/bin/bash", "-e"}, "script": "make",
				"user": "1000:1001", "limits": object{"cpuMillis": 250, "memoryBytes": 64 << 20},
			},
		},
	}
	made := controltest.Expect[generated.Template](t, f.root, 201, post, path,
		object{"scopeId": f.group, "name": "Builder", "definition": definition})
	draft := f.apply(t, object{"scopeId": f.app, "templateId": made.ID})
	controltest.Expect[generated.Revision](t, f.root, 201, post, draft+"/publish", object{})
	built := controltest.Expect[generated.Release](t, f.root, 201, post, f.prefix+"/releases",
		object{"applicationId": f.app, "environmentId": f.environment})
	response := f.root.Send(t, get, f.prefix+"/releases/"+built.ID.String()+"/manifest", nil)

	var manifest generated.Manifest
	if err := json.Unmarshal(response.Body, &manifest); err != nil {
		t.Fatal(err)
	}
	install := manifest.Workload.Install
	if install == nil || install.Command == nil || len(*install.Command) != 2 || (*install.Command)[0] != "/bin/bash" ||
		install.User == nil || *install.User != "1000:1001" || install.Limits == nil || install.Limits.CPUMillis == nil ||
		*install.Limits.CPUMillis != 250 || install.Limits.MemoryBytes == nil || *install.Limits.MemoryBytes != 64<<20 {
		t.Fatalf("install: %+v", install)
	}

	for name, broken := range map[string]object{
		"user": {"workload": object{"image": "example/app:1", "install": object{"script": "make", "user": "root"}}},
		"cpu":  {"workload": object{"image": "example/app:1", "install": object{"script": "make", "limits": object{"cpuMillis": 5}}}},
	} {
		controltest.Refuse(t, f.root, "template_invalid", post, path,
			object{"scopeId": f.group, "name": "Broken " + name, "definition": broken})
	}
}

func TestTemplatesRespectScopes(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates"
	made := controltest.Expect[generated.Template](t, f.root, 201, post, path,
		object{"scopeId": f.group, "name": "Paper", "definition": definition("example/paper:1")})
	own := path + "/" + made.ID.String()

	// A developer of the application meets the template but does not own it.
	inside, outside := f.member(t, "inside", "developer", f.app), f.member(t, "outside", "admin", f.other)
	controltest.Expect[generated.Template](t, inside, 200, get, own, nil)
	controltest.Expect[generated.TemplateVersion](t, inside, 200, get, own+"/versions/1", nil)
	controltest.Refuse(t, inside, "forbidden", patch, own, object{"name": "Mine"})
	controltest.Refuse(t, inside, "forbidden", post, own+"/versions", object{"definition": object{}})
	controltest.Refuse(t, inside, "forbidden", remove, own, nil)

	draft := controltest.Expect[generated.Draft](t, inside, 201, post, f.prefix+"/drafts", object{"title": "Mine"}).ID.String()
	controltest.Expect[generated.ChangeList](t, inside, 200, put, f.prefix+"/drafts/"+draft+"/template",
		object{"scopeId": f.app, "templateId": made.ID})

	for _, suffix := range []string{"", "/versions", "/versions/1", "/uses"} {
		controltest.Refuse(t, outside, "not_found", get, own+suffix, nil)
	}
	controltest.Refuse(t, outside, "not_found", patch, own, object{"name": "Mine"})
	if page := controltest.Expect[generated.TemplatePage](t, outside, 200, get, path, nil); len(page.Items) != 0 {
		t.Fatalf("listed %+v", page.Items)
	}

	renamed := controltest.Expect[generated.Template](t, f.root, 200, patch, own, object{"name": "Purpur"})
	if renamed.Name != "Purpur" || renamed.LatestVersion != 1 {
		t.Fatalf("renamed %+v", renamed)
	}
}

func TestImportConvertsAnEgg(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates"

	for _, name := range []string{
		"ptdl_v1.json", "ptdl_v2.json", "plcn_v1.json", "plcn_v2.json", "plcn_v3.yaml", "ptdl_v2_semantic.json",
	} {
		content, err := os.ReadFile("../../egg/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		body := object{"scopeId": f.group, "content": string(content), "name": name, "preview": true}
		preview := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, path+"/import", body)
		if preview.Template != nil || len(preview.Report) == 0 {
			t.Fatalf("%s: %+v", name, preview)
		}
		if page := controltest.Expect[generated.TemplatePage](t, f.root, 200, get, path+"?limit=200", nil); strings.Contains(string(must(json.Marshal(page))), name) {
			t.Fatalf("%s: a preview stored a template", name)
		}

		delete(body, "preview")
		body["description"] = "Imported " + name
		body["note"] = "from " + name
		stored := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, path+"/import", body)
		version := controltest.Expect[generated.TemplateVersion](t, f.root, 200, get,
			path+"/"+stored.Template.ID.String()+"/versions/1", nil)
		if version.Origin == nil || *version.Origin != preview.Origin || version.Report == nil || len(*version.Report) != len(preview.Report) {
			t.Fatalf("%s: stored %+v", name, version)
		}

		if version.Note == nil || *version.Note != "from "+name || stored.Template.Description != "Imported "+name {
			t.Fatalf("%s: import overrides %+v %+v", name, version, stored.Template)
		}

		// The same Egg again changes nothing, and another one becomes the next version.
		body["templateId"] = stored.Template.ID
		again := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, path+"/import", body)
		body["port"] = 7777
		moved := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, path+"/import", body)
		if again.Template.LatestVersion != 1 || moved.Template.LatestVersion != 2 {
			t.Fatalf("%s: versions %d and %d", name, again.Template.LatestVersion, moved.Template.LatestVersion)
		}
	}

	controltest.Refuse(t, f.root, "egg_invalid", post, path+"/import", object{"scopeId": f.group, "content": "{}"})
	controltest.Refuse(t, f.member(t, "reader", "viewer", f.base), "forbidden", post, path+"/import",
		object{"scopeId": f.group, "content": "{}", "preview": true})
	if audit := string(f.root.Send(t, get, f.prefix+"/audit?action=template.imported", nil).Body); !strings.Contains(audit, "PTDL_v1") {
		t.Fatalf("audit %s", audit)
	}
}

func TestImportReportsWildcardTargetsAndUnsupportedFormats(t *testing.T) {
	f := newFixture(t)
	content, err := os.ReadFile("../../egg/testdata/ptdl_v2_semantic.json")

	if err != nil {
		t.Fatal(err)
	}

	preview := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, f.prefix+"/templates/import",
		object{"scopeId": f.group, "content": string(content), "preview": true})
	found := map[string]generated.TemplateFinding{}

	for _, finding := range preview.Report {
		found[finding.Field] = finding
	}

	for field, outcome := range map[string]generated.TemplateFindingOutcome{
		"config.files.server.toml":                generated.TemplateFindingOutcomeConverted,
		"config.files.config/*.properties":        generated.TemplateFindingOutcomeConverted,
		"config.files.*.yml":                      generated.TemplateFindingOutcomeConverted,
		"config.files.plugins/*/settings.json":    generated.TemplateFindingOutcomeConverted,
		"config.files.../escape/*.toml":           generated.TemplateFindingOutcomeConverted,
		"config.files.../escape/*.toml.path":      generated.TemplateFindingOutcomeChanged,
		"config.files.notes.txt":                  generated.TemplateFindingOutcomeUnsupported,
		"config.files.mystery.conf":               generated.TemplateFindingOutcomeUnsupported,
		"config.files.unparsed.yml":               generated.TemplateFindingOutcomeUnsupported,
		"config.files.**/*.json":                  generated.TemplateFindingOutcomeUnsupported,
		"config.files.overlap.yml":                generated.TemplateFindingOutcomeUnsupported,
		"config.files.core.cfg.servers.*.address": generated.TemplateFindingOutcomeUnsupported,
		"config.files.core.cfg.listed[0].name":    generated.TemplateFindingOutcomeUnsupported,
	} {
		if finding, ok := found[field]; !ok || finding.Outcome != outcome {
			t.Errorf("%s: got %+v, want outcome %s", field, finding, outcome)
		}
	}

	if reason := found["config.files.notes.txt"].Message; !strings.Contains(reason, "no semantic patch") ||
		!strings.Contains(reason, "whole file") {
		t.Errorf("unsupported reason: %s", reason)
	}

	definition, err := json.Marshal(preview.Definition)

	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		`"server.toml"`, `"config/*.properties"`, `"*.yml"`, `"plugins/*/settings.json"`, `"escape/*.toml"`,
	} {
		if !strings.Contains(string(definition), path) {
			t.Errorf("definition lacks setting %s: %s", path, definition)
		}
	}

	if strings.Contains(string(definition), "notes.txt") || strings.Contains(string(definition), "overlap.yml") {
		t.Errorf("an unsupported setting reached the definition: %s", definition)
	}
}

func must(content []byte, err error) []byte {
	if err != nil {
		panic(err)
	}

	return content
}
