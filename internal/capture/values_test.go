package capture

import (
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/protocol"
)

func transcribe(t testing.TB, source Source, live string, volatile ...protocol.Volatile) Result {
	t.Helper()
	result, err := Transcribe(source, []byte(live), volatile)
	if err != nil {
		t.Fatal(err)
	}
	checkSecrets(t, result)

	return result
}

func TestWholeFileKeepsReferences(t *testing.T) {
	source := prepare(t, "a.json", "{\n  \"port\": ${port},\n  \"password\": \"${password}\",\n  \"log\": \"info\"\n}\n")
	live := strings.Replace(string(source.Rendered), "info", "${debug}", 1)
	want := "{\n  \"port\": ${port},\n  \"password\": \"${password}\",\n  \"log\": \"$${debug}\"\n}\n"
	if result := compare(t, source, live); result.Form != protocol.FormWithheld || result.Withheld[0].Reason != Unsupported {
		t.Fatalf("%+v", result)
	}
	result := transcribe(t, source, live)
	if result.Form != protocol.FormContent || string(result.Content) != want || !result.Template {
		t.Fatalf("%s %s %v", result.Form, result.Content, result.Withheld)
	}

	// Neither a withheld nor a volatile key travels with the rest.
	live = strings.NewReplacer("hunter2-Z", "other", "25565", "9").Replace(live)
	result = transcribe(t, source, live, protocol.Volatile{Key: []string{"port"}})
	if result.Form != protocol.FormContent || string(result.Content) != want || len(result.Withheld) != 1 || result.Withheld[0].Key[0] != "password" {
		t.Fatalf("%s %s %v", result.Form, result.Content, result.Withheld)
	}
}

func TestChangeWithoutAPatchIsWithheld(t *testing.T) {
	for name, test := range map[string][4]string{
		"anchor":           {"a.yml", "a: &x 1\nb: *x\nc: 1\n", "a: &x 2\nb: *x\nc: 1\n", Unsupported},
		"anchor elsewhere": {"a.yml", "a: &x 1\nb: *x\nc: 1\n", "a: &x 1\nb: *x\nc: 2\n", ""},
		"tag":              {"a.yml", "a: !t 1\n", "a: !t 2\n", Unsupported},
		"duplicate":        {"a.yml", "a: 1\n", "a: 1\na: 2\n", Unsupported},
		"json duplicate":   {"a.json", `{"a":1}`, `{"a":1,"a":2}`, Unsupported},
		"date":             {"a.toml", "a = 2001-01-01\n", "a = 2001-01-02\n", Unsupported},
		"documents":        {"a.yml", "a: 1\n---\nb: 1\n", "a: 1\n---\nb: 2\n", Unsupported},
		"invalid json":     {"a.json", `{"a":1}`, `{"a":1`, Malformed},
		"invalid toml":     {"a.toml", "a = 1\n", "a = \n", Malformed},
	} {
		t.Run(name, func(t *testing.T) {
			source := Source{Path: test[0], Template: []byte(test[1]), Rendered: []byte(test[1])}
			result := compare(t, source, test[2])
			if test[3] == "" {
				if result.Form != protocol.FormPatch {
					t.Fatalf("%+v", result)
				}
			} else if result.Form != protocol.FormWithheld || result.Withheld[0].Reason != test[3] {
				t.Fatalf("%+v", result)
			}
		})
	}
}

func TestListsKeepInheriting(t *testing.T) {
	template := "plugins: [a, \"${host}\"]\nservers:\n- name: ${host}\n  port: ${port}\n- name: lobby\n  password: ${password}\n  port: 1\n"
	live := "plugins: [a, db.example]\nservers:\n- name: db.example\n  port: 25565\n- name: lobby\n  password: hunter2-Z\n  port: 1\n"
	for name, test := range map[string]struct {
		live, patch string
		withheld    []string
	}{
		"added value":           {strings.Replace(live, "db.example]", "db.example, \"${x}\"]", 1), `[{"op":"append","path":["plugins"],"value":"$${x}"}]`, nil},
		"field beside a secret": {strings.Replace(live, "port: 1\n", "port: 2\n", 1), `[{"op":"set","path":["servers",{"match":{"name":"lobby"}},"port"],"value":2,"expect":1}]`, nil},
		"identity by reference": {strings.Replace(live, "25565", "7", 1), `[{"op":"set","path":["servers",{"match":{"name":"${host}"}},"port"],"value":7,"expect":"${port}"}]`, nil},
		"added item":            {live + "- name: new\n", `[{"op":"append","path":["servers"],"value":{"name":"new"}}]`, nil},
		"secret in an item":     {strings.Replace(live, "hunter2-Z", "x", 1), "", []string{"servers", "lobby", "password"}},
		"item with a secret":    {strings.Split(live, "- name: lobby")[0], "", []string{"servers", "lobby"}},
		"order":                 {strings.Replace(live, "[a, db.example]", "[db.example, a]", 1), `[{"op":"set","path":["plugins"],"value":["db.example","a"],"expect":["a","${host}"]}]`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			source := prepare(t, "a.yml", template)
			result := compare(t, source, test.live)
			if test.withheld != nil {
				if result.Form != protocol.FormWithheld || result.Withheld[0].Reason != SecretChanged || !slices.Equal(result.Withheld[0].Key, test.withheld) {
					t.Fatalf("%+v", result)
				}

				return
			}
			if got := string(result.Patch); got != `{"operations":`+test.patch+"}" {
				t.Fatalf("%s %v", got, result.Withheld)
			}
			if !same(t, "a.yml", replay(t, source, result), test.live) {
				t.Fatal("the live content is not reproduced")
			}
		})
	}
}

func TestAbsentNullAndEmptyStayDistinct(t *testing.T) {
	texts := []string{"{}", `{"a":null}`, `{"a":""}`, `{"a":{}}`, `{"a":[]}`}
	for _, before := range texts {
		for _, after := range texts {
			source := Source{Path: "a.json", Template: []byte(before), Rendered: []byte(before)}
			result := compare(t, source, after)
			if (result.Form == "") != (before == after) || !same(t, "a.json", replay(t, source, result), after) {
				t.Errorf("%s to %s: %s", before, after, result.Patch)
			}
		}
	}
}
