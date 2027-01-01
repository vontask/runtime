package templates_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

const entered = "Vx7mQp2LzR9tKw4n"

func leaking() object {
	return object{
		"workload":  object{"image": "example/app:1", "environment": object{"DB_PASSWORD": entered}},
		"files":     []object{{"path": "config.yml", "text": "note: ${plain}\nrcon:\n  password: " + entered + "\n"}},
		"variables": []object{{"name": "smtp.password", "type": "text", "default": entered, "maxLength": 40}},
	}
}

func findings(t *testing.T, failure generated.ErrorDetail) []generated.CredentialFinding {
	var details struct{ Findings []generated.CredentialFinding }

	if err := json.Unmarshal(must(json.Marshal(failure.Details)), &details); err != nil {
		t.Fatal(err)
	}

	return details.Findings
}

func TestTemplatesHoldNoUndecidedCredentials(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates"
	body := object{"scopeId": f.group, "name": "Shop", "definition": leaking()}
	found := findings(t, controltest.Refuse(t, f.root, "credentials_detected", post, path, body))

	if len(found) != 3 {
		t.Fatalf("the findings are %+v", found)
	}

	developer, operator := f.member(t, "developer", "developer", f.group), f.member(t, "operator", "operator", f.group)

	body["credentials"] = object{"all": "extract"}
	controltest.Refuse(t, developer, "forbidden", post, path, body)
	f.control.Seeds().Add(entered)

	made := controltest.Expect[generated.Template](t, operator, 201, post, path, body)

	if made.Credentials == nil || len(made.Credentials.Extracted) != 3 {
		t.Fatalf("the report is %+v", made.Credentials)
	}

	own := path + "/" + made.ID.String()
	version := controltest.Expect[generated.TemplateVersion](t, f.root, 200, get, own+"/versions/1", nil)
	content := string(must(json.Marshal(version)))

	if strings.Count(content, `"type":"secret"`) != 3 || strings.Contains(content, "maxLength") {
		t.Fatalf("the definition is %s", content)
	}

	// The template can be used with the secrets that hold what was extracted.
	values := []object{}

	for index, extraction := range made.Credentials.Extracted {
		name := extraction.Name

		if found[index].Path == "variable" {
			name = "smtp.password"
		}

		values = append(values, object{"name": name, "source": object{"secret": object{"id": extraction.SecretID}}})
	}

	draft := f.apply(t, object{"scopeId": f.app, "templateId": made.ID, "variables": values})
	controltest.Expect[generated.Revision](t, f.root, 201, post, draft+"/publish", object{})

	response := f.root.Send(t, get, f.prefix+"/applications/"+f.app.String()+"/effective/content?environmentId="+
		f.environment.String()+"&path=config.yml", nil)

	if response.Status != 200 || !strings.Contains(string(response.Body), "password: ${") {
		t.Fatalf("the file is %d: %s", response.Status, response.Body)
	}
}

func TestAllowedTemplateValuesStayAllowed(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates"
	body := object{"scopeId": f.group, "name": "Shop", "definition": leaking(), "credentials": object{"all": "allow"}}

	controltest.Refuse(t, f.member(t, "operator", "operator", f.group), "forbidden", post, path, body)

	made := controltest.Expect[generated.Template](t, f.root, 201, post, path, body)
	own := path + "/" + made.ID.String() + "/versions"
	next := leaking()

	next["workload"].(object)["image"] = "example/app:2"
	controltest.Expect[generated.TemplateVersion](t, f.root, 201, post, own, object{"definition": next})

	next["workload"].(object)["environment"] = object{"DB_PASSWORD": "Zt5gWk9PfJ2rLb7x"}

	if found := findings(t, controltest.Refuse(
		t, f.root, "credentials_detected", post, own, object{"definition": next},
	)); len(found) != 1 || found[0].Path != "workload" {
		t.Fatalf("the findings are %+v", found)
	}
}

func TestImportedEggsAreExamined(t *testing.T) {
	f := newFixture(t)
	path := f.prefix + "/templates/import"
	egg := string(must(json.Marshal(object{
		"meta": object{"version": "PTDL_v2"}, "name": "Bot", "author": "someone@example.com",
		"docker_images": object{"Go": "example/bot:1"}, "startup": "./bot",
		"config":  object{"files": "{}", "startup": "{}", "logs": "{}", "stop": "stop"},
		"scripts": object{"installation": object{"script": "", "container": "a", "entrypoint": "sh"}},
		"variables": []object{{
			"name": "Database", "description": "", "env_variable": "DATABASE_URL",
			"default_value": "postgres://app:" + entered + "@db.example.com/app",
			"user_viewable": true, "user_editable": true, "rules": "required|string",
		}},
	})))
	body := object{"scopeId": f.group, "content": egg, "preview": true}
	preview := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, path, body)

	if preview.Credentials == nil || len(preview.Credentials.Warnings) != 1 {
		t.Fatalf("the preview reports %+v", preview.Credentials)
	}

	delete(body, "preview")
	controltest.Refuse(t, f.root, "credentials_detected", post, path, body)

	body["credentials"] = object{"all": "extract"}
	stored := controltest.Expect[generated.TemplateConversion](t, f.root, 200, post, path, body)

	if len(stored.Credentials.Extracted) != 1 || strings.Contains(string(must(json.Marshal(stored.Definition))), entered) {
		t.Fatalf("the import returned %+v", stored)
	}
}
