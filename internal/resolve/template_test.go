package resolve

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/template"
)

const sample = `{
	"workload": {"image": "one", "mount": "/data", "resources": {"memoryBytes": 268435456},
		"environment": {"LEVEL": "${level}", "TOKEN": "${token}", "MEMORY": "${runtime.memory.limit}"},
		"settings": [{"path": "server.properties", "patch": {"operations": [{"op": "set", "path": ["level"], "value": "${level}"}]}}]},
	"files": [{"path": "motd.txt", "text": "level ${level}", "template": true}],
	"variables": [
		{"name": "level", "type": "integer", "default": "3", "minimum": 1, "maximum": 9},
		{"name": "token", "type": "secret", "required": true},
		{"name": "note", "type": "text"}
	]}`

func pinned(t *testing.T, definition string, entries ...Entry) Input {
	t.Helper()
	parsed, err := template.Parse([]byte(definition))
	if err != nil {
		t.Fatal(err)
	}
	pin := Entry{ID: "pin", Kind: KindWorkload, Path: WorkloadPath, Content: []byte(`{"template":{"id":"t","version":2},"image":"two"}`)}
	return Input{
		Chain: []string{"root", "app"},
		Layers: []Layer{
			{ScopeID: "root", Entries: []Entry{{ID: "base", Kind: KindWorkload, Path: WorkloadPath, Content: []byte(`{"stopSeconds":7}`)}}},
			{ScopeID: "app", Entries: append(entries, pin)},
		},
		Templates: map[template.Reference]template.Definition{{ID: "t", Version: 2}: parsed},
	}
}

func given(name, value string) Entry {
	return Entry{ID: name, Kind: KindVariable, Path: name, Literal: &value}
}

func outline(violations []Violation) string {
	found := []string{}
	for _, violation := range violations {
		found = append(found, violation.Code+" "+violation.Path)
	}
	return strings.Join(found, ", ")
}

func TestTemplateLiesBeneathEveryLayer(t *testing.T) {
	secret := Entry{ID: "s", Kind: KindVariable, Path: "token", Secret: &release.Secret{ID: "vault", Version: 1}}
	result, violations := Resolve(pinned(t, sample, secret, given("level", "5")))
	workload := result.Manifest.Workload
	if len(violations) != 0 || workload.Image != "two" || workload.StopSeconds != 7 || workload.Mount != "/data" {
		t.Fatalf("%s: %+v", outline(violations), workload)
	}
	if len(result.Manifest.Files) != 1 || result.Files["motd.txt"][0].EntryID != "pin" || result.Manifest.Format != release.FormatOperating {
		t.Errorf("%+v", result.Manifest)
	}
	if *result.Variables["level"].Literal != "5" || len(result.Manifest.Variables) != 2 {
		t.Errorf("variables: %+v", result.Manifest.Variables)
	}
	for name, test := range map[string]struct {
		entries []Entry
		want    string
	}{
		"missing secret": {nil, "variable_required token"},
		"literal secret": {[]Entry{given("token", "hunter")}, "variable_invalid token"},
		"out of range":   {[]Entry{secret, given("level", "12345")}, "variable_invalid level"},
		"not a number":   {[]Entry{secret, given("level", "hunter")}, "variable_invalid level"},
		"secret in a file": {[]Entry{secret, {ID: "l", Kind: KindVariable, Path: "level", Secret: &release.Secret{ID: "vault", Version: 1}}},
			"secret_in_setting level"},
		"managed setting": {[]Entry{secret, {ID: "f", Kind: KindFile, Path: "Server.properties"}}, "path_conflict server.properties"},
	} {
		_, violations := Resolve(pinned(t, sample, test.entries...))
		if outline(violations) != test.want {
			t.Errorf("%s: %s", name, outline(violations))
		}
		if strings.Contains(fmt.Sprint(violations), "hunter") || strings.Contains(fmt.Sprint(violations), "12345") {
			t.Errorf("%s: a value is shown: %v", name, violations)
		}
	}
	input := pinned(t, sample, secret)
	input.Templates = nil
	if _, violations := Resolve(input); !strings.Contains(outline(violations), "template_unavailable workload") {
		t.Errorf("unknown version: %s", outline(violations))
	}
}

func TestTemplateDefinitionsAreChecked(t *testing.T) {
	for definition, want := range map[string]string{
		sample: "",
		`{"workload":{"template":{"id":"x","version":1}}}`:                                                                     "template_unavailable workload",
		`{"workload":{"imagine":1}}`:                                                                                           "invalid_workload workload",
		`{"files":[{"path":"../a","text":""}]}`:                                                                                "invalid_path ../a",
		`{"files":[{"path":"a","text":""},{"path":"a","text":""}]}`:                                                            "duplicate_entry a",
		`{"variables":[{"name":"runtime.x","type":"text"}]}`:                                                                   "variable_reserved runtime.x",
		`{"workload":{"environment":{"A":"${missing}"}}}`:                                                                      "variable_undefined missing",
		`{"workload":{"environment":{"A":"${runtime.memory.limit}"}}}`:                                                         "variable_undefined runtime.memory.limit",
		`{"workload":{"settings":[{"path":"a.cfg","patch":{"operations":[]}}]}}`:                                               "invalid_workload workload, invalid_workload workload",
		`{"workload":{"settings":[{"path":"a.yml","patch":{"operations":[{"op":"set","path":["a"],"value":1,"expect":2}]}}]}}`: "invalid_workload workload",
	} {
		parsed, err := template.Parse([]byte(definition))
		if err != nil {
			t.Fatal(err)
		}
		if got := outline(CheckTemplate(parsed)); got != want {
			t.Errorf("%s: %s", definition, got)
		}
	}
	for content, valid := range map[string]bool{
		`{"template":{"id":"a","version":1}}`: true, `{"template":null}`: true, `{}`: true,
		`{"template":{"version":1}}`: false, `{"template":{"id":"a"}}`: false, `{"template":"a"}`: false, `{"template":{"id":"a","version":1,"x":1}}`: false,
	} {
		if _, err := ReadTemplate([]byte(content)); (err == nil) != valid {
			t.Errorf("%s: %v", content, err)
		}
	}
	if names := ReservedVariableNames(); slices.Contains(names, MemoryLimit) {
		t.Error("the memory limit is not available to every workload")
	}
}
