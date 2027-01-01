package resolve

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

var chain = []string{"root", "group", "app"}

// layer names its scope as "scope" or "scope/env".
func layer(scope string, entries ...Entry) Layer {
	id, _, environment := strings.Cut(scope, "/")

	return Layer{ScopeID: id, ScopePath: id, Environment: environment, Entries: entries}
}

func document(path string, content string) Entry {
	return Entry{ID: path + "=" + content, Kind: KindFile, Path: path, Content: []byte(content)}
}

func templated(path string, content string) Entry {
	entry := document(path, content)
	entry.Template = true

	return entry
}

func change(path string, operations string) Entry {
	return Entry{ID: "patch " + path, Kind: KindPatch, Path: path, Content: []byte(`{"operations":[` + operations + `]}`)}
}

func exclusion(path string) Entry {
	return Entry{ID: "exclude " + path, Kind: KindExclusion, Path: path}
}

func literal(name string, value string) Entry {
	return Entry{ID: name + "=" + value, Kind: KindVariable, Path: name, Literal: &value}
}

func workload(content string) Entry {
	return Entry{ID: "workload", Kind: KindWorkload, Path: WorkloadPath, Content: []byte(content)}
}

func mandatory(entry Entry) Entry {
	entry.Mandatory = true

	return entry
}

func only(entry Entry, scopes ...string) Entry {
	entry.Include = scopes

	return entry
}

func except(entry Entry, scopes ...string) Entry {
	entry.Exclude = scopes

	return entry
}

// summarise lists files as path=content.
func summarise(result Result) string {
	var parts []string

	for _, file := range result.Manifest.Files {
		parts = append(parts, file.Path+"="+string(result.Content[file.Digest]))
	}

	return strings.Join(parts, " ")
}

func codes(violations []Violation) string {
	var parts []string

	for _, violation := range violations {
		parts = append(parts, violation.Code+":"+violation.Path)
	}

	return strings.Join(parts, " ")
}

func TestResolveFiles(t *testing.T) {
	cases := map[string]struct {
		layers     []Layer
		files      string
		violations string
	}{
		"later layers win": {
			[]Layer{
				layer("root", document("a", "1"), document("b", "1"), document("c", "1"), document("d", "1")),
				layer("root/env", document("b", "2"), document("c", "2"), document("d", "2")),
				layer("group", document("c", "3"), document("d", "3")),
				layer("app/env", document("d", "4")),
			},
			"a=1 b=2 c=3 d=4", "",
		},
		"an environment entry above is weaker than a general entry below": {
			[]Layer{layer("root/env", document("a", "env")), layer("group", document("a", "general"))}, "a=general", "",
		},
		"an exclusion removes a file and a later layer restores the path": {
			[]Layer{
				layer("root", document("a", "1"), document("b", "1")),
				layer("group", exclusion("a"), exclusion("b"), exclusion("never-there")),
				layer("app", document("b", "2")),
			},
			"b=2", "",
		},
		"patches stack and a file discards them": {
			[]Layer{
				layer("root", document("a.json", `{"x":1}`), document("b.json", `{"x":1}`)),
				layer("root/env", change("a.json", `{"op":"set","path":["y"],"value":2}`), change("b.json", `{"op":"set","path":["y"],"value":2}`)),
				layer("app", change("a.json", `{"op":"set","path":["x"],"value":3,"expect":1}`), document("b.json", `{}`)),
			},
			`a.json={"x":3,"y":2} b.json={}`, "",
		},
		"a patch without a base fails, also after an exclusion": {
			[]Layer{
				layer("root", document("b.json", `{}`), change("a.json", `{"op":"remove","path":["x"]}`)),
				layer("group", exclusion("b.json")),
				layer("app", change("b.json", `{"op":"remove","path":["x"]}`)),
			},
			"", "patch_without_base:a.json patch_without_base:b.json",
		},
		"a failed patch is reported once": {
			[]Layer{
				layer("root", document("a.json", `{"x":1}`), document("b.bin", "x")),
				layer("group", change("a.json", `{"op":"set","path":["x"],"value":2,"expect":9}`), change("b.bin", ``)),
				layer("app", change("a.json", `{"op":"set","path":["x","y"],"value":2}`)),
			},
			`a.json={"x":1} b.bin=x`, "patch_conflict:a.json unsupported_format:b.bin",
		},
		"an unselected entry hides nothing beneath it": {
			[]Layer{
				layer("root", document("a", "root"), document("b", "root")),
				layer("group", except(document("a", "group"), "app"), only(exclusion("b"), "elsewhere")),
			},
			"a=root b=root", "",
		},
		"a selector covers a subtree": {
			[]Layer{layer("root", only(document("a", "1"), "elsewhere", "group"), except(document("b", "1"), "group"), except(document("c", "1"), "x"))},
			"a=1 c=1", "",
		},
		"selectors do not mix": {
			[]Layer{layer("root", except(only(document("a", "1"), "group"), "elsewhere"))}, "", "invalid_entry:a",
		},
		"a mandatory entry rejects every kind of override": {
			[]Layer{
				layer("root", mandatory(document("a.json", `{}`)), mandatory(document("b", "1")), mandatory(document("c", "1")), mandatory(exclusion("d"))),
				layer("group", change("a.json", `{"op":"set","path":["x"],"value":1}`), exclusion("b")),
				layer("app", document("C", "2"), document("d", "2")),
			},
			"a.json={} b=1 c=1",
			"mandatory_override:C mandatory_override:a.json mandatory_override:b mandatory_override:d",
		},
		"a mandatory entry's own scope may vary it, and stays protected": {
			[]Layer{
				layer("root", mandatory(document("a", "1"))),
				layer("root/env", document("a", "2")),
				layer("app", document("a", "3")),
			},
			"a=2", "mandatory_override:a",
		},
		"a mandatory entry that is not selected protects nothing": {
			[]Layer{layer("root", except(mandatory(document("a", "1")), "app")), layer("app", document("a", "2"))}, "a=2", "",
		},
		"case and directory collisions": {
			[]Layer{
				layer("root", document("Config.yml", ""), document("data", ""), document("Lang/en", "")),
				layer("app", document("config.yml", ""), document("DATA/x", ""), document("lang/fr", ""), document("lang/nl", "")),
			},
			"Config.yml= DATA/x= Lang/en= config.yml= data= lang/fr= lang/nl=",
			"path_conflict:DATA/x path_conflict:config.yml path_conflict:lang",
		},
		"a collision disappears with the file that caused it": {
			[]Layer{layer("root", document("data", "")), layer("app", exclusion("data"), document("data/x", ""))}, "data/x=", "",
		},
		"invalid paths": {
			[]Layer{layer("root", document("../a", ""), document(".Runtime/a", ""), exclusion("a\\b"), change("C:/a.json", ""), document("a//b", ""))},
			"", "invalid_path:../a invalid_path:.Runtime/a invalid_path:C:/a.json invalid_path:a//b invalid_path:a\\b",
		},
		"two entries for one path in a layer": {
			[]Layer{layer("root", document("a", "1"), exclusion("a"))}, "", "duplicate_entry:a",
		},
		"layers out of order": {
			[]Layer{layer("app", document("a", "1")), layer("root", document("a", "2")), layer("other", document("a", "3")), layer("app", document("a", "4"))},
			"a=1", "invalid_input:app invalid_input:other invalid_input:root",
		},
		"a byte order mark is removed only from structured text": {
			[]Layer{layer("root", document("a.yml", "\ufeffa: 1"), document("b.bin", "\ufeffx"))}, "a.yml=a: 1 b.bin=\ufeffx", "",
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			result, violations := Resolve(Input{Chain: chain, Layers: test.layers})

			if got := summarise(result); got != test.files {
				t.Errorf("files:\n got %q\nwant %q", got, test.files)
			}

			if got := codes(violations); got != test.violations {
				t.Errorf("violations:\n got %q\nwant %q", got, test.violations)
			}
		})
	}
}

func TestResolveRejectsContentThatDoesNotMatchItsDigest(t *testing.T) {
	entry := document("a", "1")
	entry.Digest = release.HashContent([]byte("2"))

	if _, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("root", entry)}}); codes(violations) != "invalid_entry:a" {
		t.Errorf("got %v", violations)
	}
}

func TestResolveKeepsVerifiedDigestsExact(t *testing.T) {
	verified := func(entry Entry) Entry {
		entry.Verified = release.HashContent(entry.Content)

		return entry
	}

	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer(
			"root",
			verified(document("plain.txt", "x")),
			verified(document("marked.yml", "\ufeffa: 1")),
			verified(document("patched.yml", "a: 1")),
		),
		layer("app", change("patched.yml", `{"op":"set","path":["a"],"value":2}`)),
	}})

	if len(violations) != 0 || len(result.Manifest.Files) != 3 {
		t.Fatalf("got %d files and violations %v", len(result.Manifest.Files), violations)
	}

	for _, file := range result.Manifest.Files {
		if file.Digest != release.HashContent(result.Content[file.Digest]) {
			t.Errorf("the digest of %s does not match its content", file.Path)
		}
	}
}

func TestResolveVariables(t *testing.T) {
	secret := Entry{ID: "secret", Kind: KindVariable, Path: "database.password", Secret: &release.Secret{ID: "s", Version: 3}}
	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer("root",
			literal("database.password", "plain"), literal("motd", "${nested}"), literal("unused", "x"), literal("port", "00123"),
			templated("a.conf", "${database.password} $${motd} ${HOME} ${runtime.instance.id}"), document("b.conf", "${ignored}"),
		),
		layer("app", secret, workload(`{"environment":{"MOTD":"${motd}","NAME":"${runtime.instance.name}","PORT":"${port}"}}`)),
	}})

	if len(violations) > 0 {
		t.Fatal(violations)
	}

	var names []string

	for _, variable := range result.Manifest.Variables {
		names = append(names, variable.Name)
	}

	if !slices.Equal(names, []string{"database.password", "motd", "port"}) {
		t.Errorf("manifest lists %v", names)
	}

	password := result.Manifest.Variables[0]

	if password.Literal != nil || *password.Secret != (release.Secret{ID: "s", Version: 3}) {
		t.Errorf("the most specific definition must replace the whole source: %+v", password)
	}

	if *result.Manifest.Variables[2].Literal != "00123" {
		t.Error("a literal must stay exact text")
	}

	if result.Variables["database.password"].Origin.ScopeID != "app" || result.Variables["unused"].Origin.EntryID != "unused=x" {
		t.Errorf("wrong origins: %+v", result.Variables)
	}
}

func TestResolveReportsVariableProblems(t *testing.T) {
	both := literal("both", "x")
	both.Secret = &release.Secret{ID: "s", Version: 1}
	floating := Entry{Kind: KindVariable, Path: "floating", Secret: &release.Secret{ID: "s"}}
	_, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer("root",
			both, floating, literal("Upper", "x"), literal("runtime.instance.id", "x"), Entry{Kind: KindVariable, Path: "neither"},
			mandatory(literal("fixed", "1")),
			templated("b", "${missing} ${missing}"), templated("a", "${missing} ${runtime.instance.port}"),
			workload(`{"environment":{"X":"${missing}"}}`),
		),
		layer("app", literal("fixed", "2")),
	}})

	want := "invalid_entry:Upper invalid_entry:both mandatory_override:fixed invalid_entry:floating variable_undefined:missing " +
		"invalid_entry:neither variable_reserved:runtime.instance.id variable_undefined:runtime.instance.port"

	if got := codes(violations); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	for _, violation := range violations {
		if violation.Path == "missing" && !slices.Equal(violation.Paths, []string{"a", "b", "workload:environment.X"}) {
			t.Errorf("missing lists %v", violation.Paths)
		}
	}
}

func TestResolveMergesWorkloads(t *testing.T) {
	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer("root", workload(`{"image":"a","environment":{"A":"1","B":"2"},"command":["x","y"],"resources":{"memoryBytes":9007199254740993},"stopSeconds":null}`)),
		layer("app", workload(`{"environment":{"A":null,"C":"3"},"command":["z"],"ports":[{"name":"web","container":80}],"readiness":{"kind":"http","port":"web","path":"/up"}}`)),
	}})

	if len(violations) > 0 {
		t.Fatal(violations)
	}

	want := release.Workload{
		Image:       "a",
		Command:     []string{"z"},
		Environment: map[string]string{"B": "2", "C": "3"},
		Ports:       []release.Port{{Name: "web", Container: 80}},
		Resources:   release.Resources{MemoryBytes: 9007199254740993},
		Readiness:   release.Readiness{Kind: "http", Port: "web", Path: "/up"},
	}

	if !reflect.DeepEqual(result.Manifest.Workload, want) || len(result.Workload) != 2 {
		t.Errorf("got %+v from %d entries", result.Manifest.Workload, len(result.Workload))
	}
}

func TestResolveValidatesWorkloads(t *testing.T) {
	cases := map[string]struct {
		content string
		want    []string
	}{
		"every unknown and mistyped field": {
			`{"Image":"x","imagee":"y","ports":[{"name":"a","container":"80"},{"name":"b","container":1,"extra":1}],"live":1}`,
			[]string{"Image is not", "imagee is not", "live has the wrong type", "ports.0.container has the wrong type", "ports.1.extra is not"},
		},
		"ports": {
			`{"ports":[{"name":"a","container":1},{"name":"a","container":1,"protocol":"tcp"},{"container":70000,"host":-1,"protocol":"icmp"},{"name":"d","container":1,"protocol":"udp","host":5}]}`,
			[]string{"ports.1 repeats the name", "ports.1 repeats the container", "ports.2 needs a name", "ports.2 must use", "ports.2 needs a container", "ports.2 needs a host"},
		},
		"port address": {
			`{"ports":[{"name":"a","container":1,"address":"203.0.113.7"},{"name":"b","container":2,"address":"0.0.0.0"},{"name":"c","container":3,"address":"fd00::1"},{"name":"d","container":4,"address":"host"},{"name":"e","container":5,"address":"224.0.0.1"}]}`,
			[]string{"ports.1 needs an IPv4 address", "ports.2 needs an IPv4 address", "ports.3 needs an IPv4 address", "ports.4 needs an IPv4 address"},
		},
		"mount":               {`{"mount":"/data/../etc"}`, []string{"mount must"}},
		"relative mount":      {`{"mount":"data"}`, []string{"mount must"}},
		"root mount":          {`{"mount":"/"}`, []string{"mount must"}},
		"unknown readiness":   {`{"readiness":{"kind":"exec"}}`, []string{"readiness.kind"}},
		"readiness port":      {`{"readiness":{"kind":"tcp","port":"x"}}`, []string{"readiness.port must name one"}},
		"udp readiness":       {`{"ports":[{"name":"x","container":1,"protocol":"udp"}],"readiness":{"kind":"tcp","port":"x"}}`, []string{"tcp port"}},
		"path without http":   {`{"readiness":{"path":"/x"}}`, []string{"need the kind"}},
		"relative http path":  {`{"ports":[{"name":"x","container":1}],"readiness":{"kind":"http","port":"x","path":"x"}}`, []string{"readiness.path"}},
		"negative numbers":    {`{"resources":{"cpuMillis":-1},"stopSeconds":-1,"readiness":{"timeoutSeconds":-1}}`, []string{"resources", "stopSeconds", "readiness.timeoutSeconds"}},
		"environment names":   {`{"environment":{"A=B":"","":""}}`, []string{`name ""`, `name "A=B"`}},
		"null in a list":      {`{"command":["a",null]}`, []string{"null"}},
		"empty program":       {`{"command":[""]}`, []string{"command must"}},
		"image with spaces":   {`{"image":"a b"}`, []string{"image must"}},
		"not an object":       {`[]`, []string{"must be a JSON object"}},
		"null":                {`null`, []string{"must be a JSON object"}},
		"duplicate name":      {`{"image":"a","image":"b"}`, []string{"must be a JSON object"}},
		"nested duplicate":    {`{"environment":{"A":"a","A":"b"}}`, []string{"must be a JSON object"}},
		"excessive nesting":   {strings.Repeat(`{"a":`, 9000) + "1" + strings.Repeat("}", 9000), []string{"must be a JSON object"}},
		"limits":              {`{"resources":{"memoryBytes":9000000,"cpuMillis":50},"limits":{"memoryBytes":8000000,"cpuMillis":40,"ioWeight":5,"processes":9000000}}`, []string{"limits.memoryBytes", "limits.cpuMillis", "limits.processes", "limits.ioWeight"}},
		"swap alone":          {`{"limits":{"swapBytes":1}}`, []string{"limits.swapBytes needs"}},
		"negative limits":     {`{"limits":{"diskBytes":-1}}`, []string{"limits must not"}},
		"volumes":             {`{"mount":"/data/files","volumes":[{"name":"a","mount":"/a"},{"name":"a","mount":"/a/b"},{"name":"../x","mount":"data"},{"name":"c","mount":"/data","sizeBytes":-1}]}`, []string{"volumes.1 repeats", "volumes.1 must not be mounted inside", "volumes.2 needs a name", "volumes.2 needs an absolute", "volumes.3 must not be mounted around", "volumes.3 must not have"}},
		"crash policy":        {`{"crash":{"restarts":-1,"periodSeconds":90000}}`, []string{"crash.restarts", "crash.periodSeconds"}},
		"nothing after value": {`{} {}`, []string{"must be a JSON object"}},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			_, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("app", workload(test.content))}})

			var messages []string

			for _, violation := range violations {
				if violation.Code != CodeWorkload {
					t.Errorf("unexpected code %s", violation.Code)
				}

				messages = append(messages, violation.Message)
			}

			slices.Sort(messages)

			joined := strings.Join(messages, "\n")

			for _, want := range test.want {
				if !strings.Contains(joined, want) {
					t.Errorf("no message contains %q", want)
				}
			}

			if len(messages) != len(test.want) {
				t.Errorf("got:\n%s", joined)
			}
		})
	}
}

func TestResolveRecordsProvenance(t *testing.T) {
	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer("root", document("a.json", `{"x":0}`)),
		layer("root/env", document("a.json", `{"x":1}`)),
		layer("group", change("a.json", `{"op":"set","path":["x"],"value":2}`)),
		layer("app/env", change("a.json", `{"op":"set","path":["x"],"value":3}`)),
	}})

	var got []string

	for _, origin := range result.Files["a.json"] {
		got = append(got, fmt.Sprintf("%s %s %t", origin.Kind, origin.ScopeID, origin.Environment))
	}

	if want := []string{"file root true", "patch group false", "patch app true"}; !slices.Equal(got, want) || len(violations) > 0 {
		t.Errorf("got %v, %v", got, violations)
	}
}

func TestResolveIgnoresEntryOrder(t *testing.T) {
	build := func() Input {
		return Input{Chain: chain, Layers: []Layer{
			layer("root",
				document("a.yml", "a: 1\n"), templated("b", "${x} ${y} ${gone}"), document("B", ""), literal("x", "1"), literal("y", "2"),
				workload(`{"environment":{"P":"${x}","Q":"${gone}"},"bad":1}`), document("../x", ""), document("dup", "1"), exclusion("dup"),
				mandatory(document("m", "1")),
			),
			layer("app",
				change("a.yml", `{"op":"set","path":["b"],"value":{"d":1,"c":2}}`), literal("x", "3"), document("c/d", ""), document("m", "2"),
				document("C/e", ""), exclusion("nothing"),
			),
		}}
	}

	first, firstViolations := Resolve(build())
	_, digest, err := release.EncodeManifest(first.Manifest)

	if err != nil {
		t.Fatal(err)
	}

	for seed := range uint64(200) {
		random := rand.New(rand.NewPCG(seed, 1))
		input := build()

		for _, layer := range input.Layers {
			random.Shuffle(len(layer.Entries), func(left int, right int) {
				layer.Entries[left], layer.Entries[right] = layer.Entries[right], layer.Entries[left]
			})
		}

		result, violations := Resolve(input)
		_, again, _ := release.EncodeManifest(result.Manifest)

		if again != digest || !reflect.DeepEqual(result, first) || !reflect.DeepEqual(violations, firstViolations) {
			t.Fatalf("seed %d changed the result:\n%v\n%v", seed, violations, firstViolations)
		}
	}
}

func TestResolveEmptyInput(t *testing.T) {
	result, violations := Resolve(Input{Chain: chain})
	content, _, _ := release.EncodeManifest(result.Manifest)

	if string(content) != `{"format":1,"files":[],"variables":[],"workload":{}}` || len(violations) > 0 {
		t.Errorf("got %s, %v", content, violations)
	}
}

func TestSubstitute(t *testing.T) {
	values := map[string]string{"a": "1", "b.c-d": `x&y|z\end`, "empty": "", "again": "${a}", "e": "$", "0": "zero"}
	cases := map[string]string{
		"":                         "",
		"plain $ {a} $a":           "plain $ {a} $a",
		"${a}${b.c-d}:${empty}:":   `1x&y|z\end::`,
		"${again}":                 "${a}",
		"${e}{a}":                  "${a}",
		"$${a} $${HOME}":           "${a} ${HOME}",
		"$$${a}":                   "$${a}",
		"$$$${a}":                  "$$${a}",
		"${HOME} ${a:-b} ${a.} $}": "${HOME} ${a:-b} ${a.} $}",
		"${.a} ${a..b} ${} ${ a}":  "${.a} ${a..b} ${} ${ a}",
		"${a":                      "${a",
		"${${a}}":                  "${1}",
		"${0}":                     "zero",
		"$":                        "$",
	}

	for source, want := range cases {
		if got, err := Substitute([]byte(source), values); string(got) != want || err != nil {
			t.Errorf("%q: got %q, %v, want %q", source, got, err, want)
		}
	}
}

func TestSubstituteFailures(t *testing.T) {
	content, err := Substitute([]byte("${a} ${z} ${b} ${z}"), map[string]string{"a": "hunter2"})

	if !errors.Is(err, ErrUndefined) || content != nil || !strings.HasSuffix(err.Error(), ": b, z") {
		t.Errorf("got %q, %v", content, err)
	}

	source := bytes.Repeat([]byte("${a}"), 1000)

	if _, err := Substitute(source, map[string]string{"a": strings.Repeat("x", Limit/999)}); !errors.Is(err, ErrLimit) {
		t.Errorf("got %v", err)
	}
}

func FuzzScan(f *testing.F) {
	for _, seed := range []string{"", "${a}", "$${a}", "$$${a.b}", "${a.}", "${", "${a", "$"} {
		f.Add([]byte(seed), "value")
	}

	f.Fuzz(func(t *testing.T, content []byte, value string) {
		values := map[string]string{}
		previous := 0

		for _, reference := range Scan(content) {
			if reference.Start < previous || !ValidVariableName(reference.Name) {
				t.Fatalf("invalid reference %+v", reference)
			}

			if string(content[reference.Start:reference.End]) != "${"+reference.Name+"}" {
				t.Fatalf("reference %+v has the wrong bounds", reference)
			}

			previous = reference.End
			values[reference.Name] = value
		}

		if _, err := Substitute(content, values); err != nil && !errors.Is(err, ErrLimit) {
			t.Fatalf("every reference has a value: %v", err)
		}

		if len(values) > 0 {
			if _, err := Substitute(content, nil); !errors.Is(err, ErrUndefined) {
				t.Fatalf("missing values must fail: %v", err)
			}
		}
	})
}

func FuzzWorkload(f *testing.F) {
	f.Add([]byte(`{"ports":[{"name":"a","container":1}],"x":{"y":null}}`), []byte(`{"ports":null,"command":[null]}`))

	f.Fuzz(func(t *testing.T, first []byte, second []byte) {
		input := Input{Chain: chain, Layers: []Layer{layer("root", workload(string(first))), layer("app", workload(string(second)))}}
		result, violations := Resolve(input)

		if len(violations) > 0 {
			return
		}

		if _, _, err := release.EncodeManifest(result.Manifest); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzEscape(f *testing.F) {
	for _, text := range []string{"${a}", "$${a}", "$$$${a.b}", "${HOME}", "$${", "$", "${a", "${${a}}"} {
		f.Add([]byte(text))
	}
	f.Fuzz(func(t *testing.T, text []byte) {
		content, err := Substitute(Escape(text), nil)
		if err != nil || string(content) != string(text) {
			t.Fatalf("%q became %q: %v", text, content, err)
		}
	})
}
