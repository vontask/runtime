package patch

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func mustPatch(t *testing.T, operations string) Patch {
	t.Helper()

	patch, err := ParsePatch([]byte(`{"operations":[` + operations + `]}`))

	if err != nil {
		t.Fatalf("parse patch: %v", err)
	}

	return patch
}

func codeOf(err error) Code {
	var failure *Error

	if errors.As(err, &failure) {
		return failure.Code
	}

	return ""
}

func TestApplyPatchKeepsUntouchedText(t *testing.T) {
	cases := map[string]struct {
		format     Format
		base       string
		operations string
		want       string
	}{
		"yaml value keeps comments, order, and quoting": {
			FormatYAML,
			"# header\n\nname: 'lobby' # inline\nlimits:\n    # most players\n    players: 20\n    word: \"yes\"\n# footer\n",
			`{"op":"set","path":["limits","players"],"value":50}`,
			"# header\n\nname: 'lobby' # inline\nlimits:\n    # most players\n    players: 50\n    word: \"yes\"\n# footer\n",
		},
		"yaml quotes text that would read as another type": {
			FormatYAML, "a: 1\n",
			`{"op":"set","path":["b"],"value":"yes"},{"op":"set","path":["c"],"value":"1"},` +
				`{"op":"set","path":["d"],"value":"1:30"},{"op":"set","path":["e"],"value":"2020-01-01"}`,
			"a: 1\nb: \"yes\"\nc: \"1\"\nd: \"1:30\"\ne: \"2020-01-01\"\n",
		},
		"yaml keeps list indentation and matches an item": {
			FormatYAML, "servers:\n- name: lobby # main\n  port: 1\n- name: ffa\n  port: 2\n",
			`{"op":"set","path":["servers",{"match":{"name":"lobby"}},"port"],"value":9}`,
			"servers:\n- name: lobby # main\n  port: 9\n- name: ffa\n  port: 2\n",
		},
		"yaml keeps the comment above a removed key": {
			FormatYAML, "a: 1\n# about b\nb: 2\nc: 3\n",
			`{"op":"remove","path":["b"]}`,
			"a: 1\n# about b\nc: 3\n",
		},
		"yaml keeps comments when the last key goes": {
			FormatYAML, "a:\n  x: 1\n  # about b\n  b: 2\nz: 1\n",
			`{"op":"remove","path":["a","b"]}`,
			"a:\n  x: 1\n  # about b\nz: 1\n",
		},
		"yaml adds to a comment-only file": {
			FormatYAML, "# nothing yet\n",
			`{"op":"set","path":["a","b"],"value":true}`,
			"# nothing yet\na:\n  b: true\n",
		},
		"yaml writes an integer key like its siblings": {
			FormatYAML, "slots:\n  1: a\n  2: b\n",
			`{"op":"set","path":["slots","3"],"value":"c"}`,
			"slots:\n  1: a\n  2: b\n  3: c\n",
		},
		"yaml keeps the document marker and line endings": {
			FormatYAML, "---\r\na: 1\r\n",
			`{"op":"set","path":["a"],"value":2}`,
			"---\r\na: 2\r\n",
		},
		"yaml leaves an uncrossed anchor alone": {
			FormatYAML, "base: &x {a: 1}\nuse: *x\nother: 1\n",
			`{"op":"set","path":["other"],"value":2}`,
			"base: &x {a: 1}\nuse: *x\nother: 2\n",
		},
		"json keeps order, indentation, and number spelling": {
			FormatJSON, "{\n\t\"z\": 1.50,\n\t\"a\": [1],\n\t\"h\": \"<b>\"\n}\n",
			`{"op":"append","path":["a"],"value":2}`,
			"{\n\t\"z\": 1.50,\n\t\"a\": [\n\t\t1,\n\t\t2\n\t],\n\t\"h\": \"<b>\"\n}\n",
		},
		"json stays compact": {
			FormatJSON, `{"a":1}`, `{"op":"set","path":["b"],"value":{"c":null}}`, `{"a":1,"b":{"c":null}}`,
		},
		"toml edits only the changed value": {
			FormatTOML, "# top\ntitle   =  'x' # keep\n\n[a.b]\nn = 0x10 # hex\n\n# next\n[c]\nk = 1\n",
			`{"op":"set","path":["c","k"],"value":2}`,
			"# top\ntitle   =  'x' # keep\n\n[a.b]\nn = 0x10 # hex\n\n# next\n[c]\nk = 2\n",
		},
		"toml inserts into the right section": {
			FormatTOML, "a = 1\n\n[t]\nx = 1\n\n# about u\n[u]\ny = 1\n",
			`{"op":"set","path":["b"],"value":"s"},{"op":"set","path":["t","z"],"value":true}`,
			"a = 1\nb = \"s\"\n\n[t]\nx = 1\nz = true\n\n# about u\n[u]\ny = 1\n",
		},
		"toml inserts a root key above the first header and its comment": {
			FormatTOML, "# about t\n[t]\nx = 1\n",
			`{"op":"set","path":["b"],"value":1}`,
			"b = 1\n\n# about t\n[t]\nx = 1\n",
		},
		"toml creates missing tables": {
			FormatTOML, "a = 1",
			`{"op":"set","path":["t","dotted.key","n"],"value":1}`,
			"a = 1\n\n[t.\"dotted.key\"]\nn = 1\n",
		},
		"toml extends a dotted table in place": {
			FormatTOML, "a.b = 1\nc = 2\n",
			`{"op":"set","path":["a","d"],"value":3}`,
			"a.b = 1\na.d = 3\nc = 2\n",
		},
		"toml defines an implicit table that gains a value": {
			FormatTOML, "[a.b]\nx = 1\n[c]\n",
			`{"op":"set","path":["a","y"],"value":3}`,
			"[a.b]\nx = 1\n\n[a]\ny = 3\n\n[c]\n",
		},
		"toml keeps an emptied parent table": {
			FormatTOML, "[a.b]\nx = 1\n",
			`{"op":"remove","path":["a","b"]}`,
			"[a]\n",
		},
		"toml edits one array table item": {
			FormatTOML, "[[s]]\nname = \"a\"\n[s.opt]\nx = 1\n\n[[s]]\nname = \"b\"\n",
			`{"op":"set","path":["s",{"match":{"name":"a"}},"more","y"],"value":1},{"op":"append","path":["s"],"value":{"name":"c"}}`,
			"[[s]]\nname = \"a\"\n[s.opt]\nx = 1\n\n[s.more]\ny = 1\n\n[[s]]\nname = \"b\"\n\n[[s]]\nname = \"c\"\n",
		},
		"toml keeps an empty list when the last array table goes": {
			FormatTOML, "[[s]]\nname = \"a\"\n",
			`{"op":"remove","path":["s",{"match":{"name":"a"}}]}`,
			"s = []\n",
		},
		"toml keeps comments inside a list": {
			FormatTOML, "l = [\n  1, # one\n  # about two\n  2, # two\n  3 # three\n]\n",
			`{"op":"append","path":["l"],"value":4}`,
			"l = [\n  1, # one\n  # about two\n  2, # two\n  3, # three\n  4,\n]\n",
		},
		"toml edits an inline table": {
			FormatTOML, "p = {x = 1, 'y' = 0b11}\n",
			`{"op":"set","path":["p","x"],"value":2}`,
			"p = { x = 2, 'y' = 0b11 }\n",
		},
		"properties edits only the changed value": {
			FormatProperties, "! note\nmotd : hello\\\n   world\nport=1\n# end\n",
			`{"op":"set","path":["port"],"value":"2"},{"op":"set","path":["a b"],"value":" x§"}`,
			"! note\nmotd : hello\\\n   world\nport=2\n# end\na\\ b=\\ x\\u00a7\n",
		},
		"properties keeps dots in a key and removes a continued line": {
			FormatProperties, "a.b=1\nc=x\\\n y\nd=1",
			`{"op":"remove","path":["c"]},{"op":"set","path":["a.b"],"value":"2"},{"op":"set","path":["e"],"value":"3"}`,
			"a.b=2\nd=1\ne=3\n",
		},
		"a changed document loses its byte order mark": {
			FormatJSON, "\ufeff{\"a\":1}", `{"op":"set","path":["a"],"value":2}`, `{"a":2}`,
		},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := ApplyPatch(test.format, []byte(test.base), mustPatch(t, test.operations))

			if err != nil {
				t.Fatal(err)
			}

			if string(got) != test.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, test.want)
			}
		})
	}
}

func TestApplyPatchReturnsOriginalBytesWithoutChange(t *testing.T) {
	cases := map[string]struct {
		format     Format
		base       string
		operations string
	}{
		"yaml":            {FormatYAML, "\ufeffa:   1.0\n\n\nb: [ 1,2 ]", `{"op":"set","path":["a"],"value":1},{"op":"append","path":["b"],"value":2.0}`},
		"json":            {FormatJSON, "{ \"a\" : [ ] }", `{"op":"remove","path":["b","c"]}`},
		"toml":            {FormatTOML, "a=1\r\n", `{"op":"set","path":["b"],"value":1},{"op":"remove","path":["b"]}`},
		"properties":      {FormatProperties, "a   1", `{"op":"set","path":["a"],"value":"1","expect":"1"}`},
		"empty yaml":      {FormatYAML, "", ``},
		"mapping order":   {FormatJSON, `{"a":{"x":1,"y":2}}`, `{"op":"set","path":["a"],"value":{"y":2,"x":1}}`},
		"removed and set": {FormatJSON, `{"a":1,"b":2}`, `{"op":"remove","path":["a"]},{"op":"set","path":["a"],"value":1}`},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := ApplyPatch(test.format, []byte(test.base), mustPatch(t, test.operations))

			if err != nil || string(got) != test.base {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestApplyPatchRejects(t *testing.T) {
	cases := map[string]struct {
		format     Format
		base       string
		operations string
		code       Code
		path       string
	}{
		"changed expectation":    {FormatYAML, "a: {b: 2}", `{"op":"set","path":["a","b"],"value":3,"expect":1}`, CodeConflict, "a.b"},
		"absent expectation":     {FormatYAML, "a: {}", `{"op":"remove","path":["a","b"],"expect":null}`, CodeConflict, "a.b"},
		"number is not text":     {FormatYAML, "a: 1", `{"op":"set","path":["a"],"value":3,"expect":"1"}`, CodeConflict, "a"},
		"number is not boolean":  {FormatYAML, "a: true", `{"op":"set","path":["a"],"value":3,"expect":1}`, CodeConflict, "a"},
		"value already exists":   {FormatJSON, `{"a":null}`, `{"op":"set","path":["a"],"value":3,"expectAbsent":true}`, CodeConflict, "a"},
		"through a scalar":       {FormatJSON, `{"a":1}`, `{"op":"set","path":["a","b"],"value":3}`, CodeConflict, "a.b"},
		"through null":           {FormatYAML, "a:\n", `{"op":"remove","path":["a","b"]}`, CodeConflict, "a.b"},
		"key into a list":        {FormatJSON, `{"a":[]}`, `{"op":"set","path":["a","0"],"value":3}`, CodeConflict, "a.0"},
		"match nothing":          {FormatJSON, `{"a":[{"n":1}]}`, `{"op":"remove","path":["a",{"match":{"n":"1"}}]}`, CodeConflict, "a[n]"},
		"match several":          {FormatJSON, `{"a":[{"n":1},{"n":1.0}]}`, `{"op":"remove","path":["a",{"match":{"n":1}}]}`, CodeConflict, "a[n]"},
		"match in missing list":  {FormatJSON, `{}`, `{"op":"set","path":["a",{"match":{"n":1}},"x"],"value":1}`, CodeConflict, "a[n]"},
		"append to a scalar":     {FormatJSON, `{"a":1}`, `{"op":"append","path":["a"],"value":1}`, CodeConflict, "a"},
		"alias crossed":          {FormatYAML, "a: &x {b: 1}\nc: *x", `{"op":"set","path":["c","b"],"value":1}`, CodeDocument, "c"},
		"anchor crossed":         {FormatYAML, "a: &x {b: 1}\nc: *x", `{"op":"set","path":["a","b"],"value":2}`, CodeDocument, "a"},
		"anchor beneath":         {FormatYAML, "a: {d: &x 1}\nc: *x", `{"op":"remove","path":["a"]}`, CodeDocument, "a"},
		"merge key crossed":      {FormatYAML, "a: &x {b: 1}\nc: {<<: *x}", `{"op":"set","path":["c","b"],"value":2}`, CodeDocument, "c"},
		"duplicate yaml key":     {FormatYAML, "a: 1\na: 2", ``, CodeDocument, ""},
		"duplicate typed key":    {FormatYAML, "1: 1\n'1': 2", ``, CodeDocument, ""},
		"duplicate json key":     {FormatJSON, `{"a":1,"a":2}`, ``, CodeDocument, ""},
		"duplicate toml key":     {FormatTOML, "a=1\na=2", ``, CodeDocument, ""},
		"duplicate property":     {FormatProperties, "a=1\n\\u0061=2", ``, CodeDocument, ""},
		"two yaml documents":     {FormatYAML, "a: 1\n---\nb: 1", ``, CodeDocument, ""},
		"trailing json":          {FormatJSON, `{} {}`, ``, CodeDocument, ""},
		"invalid utf-8":          {FormatProperties, "a=\xff", ``, CodeDocument, ""},
		"yaml directive":         {FormatYAML, "%YAML 1.1\n---\na: 1", ``, CodeDocument, ""},
		"null in toml":           {FormatTOML, "", `{"op":"set","path":["a"],"value":[null]}`, CodeValue, "a[]"},
		"large integer in toml":  {FormatTOML, "", `{"op":"set","path":["a"],"value":9223372036854775808}`, CodeValue, "a"},
		"number in properties":   {FormatProperties, "", `{"op":"set","path":["a"],"value":1}`, CodeValue, "a"},
		"nested in properties":   {FormatProperties, "", `{"op":"set","path":["a","b"],"value":"1"}`, CodeValue, "a"},
		"later operation fails":  {FormatJSON, `{"a":1}`, `{"op":"set","path":["b"],"value":1},{"op":"set","path":["a","b"],"value":1}`, CodeConflict, "a.b"},
		"toml half surrogate":    {FormatTOML, `a = "\ud800"`, ``, CodeDocument, ""},
		"property half of pair":  {FormatProperties, `a=\ud800`, ``, CodeDocument, ""},
		"deep json":              {FormatJSON, strings.Repeat("[", 200) + strings.Repeat("]", 200), ``, CodeSize, ""},
		"deep toml":              {FormatTOML, "a = " + strings.Repeat("[", 500000), ``, CodeSize, ""},
		"deep yaml":              {FormatYAML, strings.Repeat("[", 200) + strings.Repeat("]", 200), ``, CodeSize, ""},
		"unknown format":         {Format("ini"), "a", ``, CodeFormat, ""},
		"oversized document":     {FormatProperties, strings.Repeat("#", MaxSize+1), ``, CodeSize, ""},
		"oversized result":       {FormatProperties, "#" + strings.Repeat("a", MaxSize-10), `{"op":"set","path":["a"],"value":"0123456789"}`, CodeSize, ""},
		"replace matched absent": {FormatYAML, "a: [1]", `{"op":"set","path":["a",{"match":{"x":1}}],"value":1}`, CodeConflict, "a[x]"},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := ApplyPatch(test.format, []byte(test.base), mustPatch(t, test.operations))

			var failure *Error

			if !errors.As(err, &failure) || got != nil {
				t.Fatalf("got %.80q, %v", got, err)
			}

			if failure.Code != test.code || failure.Path != test.path {
				t.Errorf("got %v", failure)
			}
		})
	}
}

func TestErrorsNeverContainValues(t *testing.T) {
	documents := map[Format][]string{
		FormatYAML:       {"a: hunter2: x", "a: *hunter2", "a: !!int hunter2", "a: [hunter2", "k: \"hunter2"},
		FormatJSON:       {`{"a":hunter2}`, `{"a":"hunter2"`, `{"a":"hunter2\q"}`},
		FormatTOML:       {"a = hunter2", "a = \"hunter2", "a = \"hunter2\\q\"", "a = 1hunter2"},
		FormatProperties: {`a=hunter2\u00`, `a=hunter2\uzzzz`},
	}

	for format, sources := range documents {
		for _, source := range sources {
			_, err := ApplyPatch(format, []byte(source), Patch{})

			if err == nil || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%s %q: %v", format, source, err)
			}
		}
	}

	patch := mustPatch(t, `{"op":"set","path":["a",{"match":{"n":"hunter2"}},"b"],"value":"hunter2","expect":"hunter2"}`)

	for _, base := range []string{`{}`, `{"a":[{"n":"hunter2"}]}`, `{"a":"hunter2"}`} {
		_, err := ApplyPatch(FormatJSON, []byte(base), patch)

		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", base, err)
		}
	}
}

func TestParsePatchIsStrict(t *testing.T) {
	invalid := []string{
		``, `null`, `[]`, `{}`, `{"operations":null}`, `{"operations":[],"x":1}`, `{"operations":[]} 1`,
		`{"operations":[{"op":"move","path":["a"]}]}`,
		`{"operations":[{"op":"set","path":["a"]}]}`,
		`{"operations":[{"op":"remove","path":["a"],"value":1}]}`,
		`{"operations":[{"op":"remove","path":[]}]}`,
		`{"operations":[{"op":"set","path":"a","value":1}]}`,
		`{"operations":[{"op":"set","path":[0],"value":1}]}`,
		`{"operations":[{"op":"set","path":[{"match":{}}],"value":1}]}`,
		`{"operations":[{"op":"set","path":[{"match":{"a":1},"x":1}],"value":1}]}`,
		`{"operations":[{"op":"set","path":["a"],"value":1,"Expect":1}]}`,
		`{"operations":[{"op":"set","path":["a"],"value":1,"value":2}]}`,
		`{"operations":[{"op":"set","path":["a"],"value":1,"expect":1,"expectAbsent":true}]}`,
		`{"operations":[{"op":"set","path":["a"],"value":1,"expectAbsent":1}]}`,
	}

	for _, content := range invalid {
		if _, err := ParsePatch([]byte(content)); codeOf(err) != CodePatch {
			t.Errorf("%s: %v", content, err)
		}
	}
}

func TestPatchRoundTripsThroughJSON(t *testing.T) {
	patch := mustPatch(t, `{"op":"set","path":["a.b",{"match":{"n":1}}],"value":null,"expect":null},{"op":"remove","path":["x"],"expectAbsent":true}`)
	encoded, err := json.Marshal(patch)

	if err != nil {
		t.Fatal(err)
	}

	var decoded Patch

	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}

	again, _ := json.Marshal(decoded)

	if !bytes.Equal(encoded, again) || string(decoded.Operations[0].Expect) != "null" || !decoded.Operations[1].Absent {
		t.Errorf("%s became %s", encoded, again)
	}
}

func TestDerivePatchIsMinimal(t *testing.T) {
	patch, err := DerivePatch(FormatYAML,
		[]byte("a: {x: 1, y: 2}\nl: [1]\nold: s\nsame: 1.0\n"),
		[]byte("same: 1\nl: [1, 2]\na: {x: 1, y: 3}\nnew: {k: 0x10}\n"))

	if err != nil {
		t.Fatal(err)
	}

	encoded, _ := json.Marshal(patch)
	want := `{"operations":[{"op":"set","path":["a","y"],"value":3,"expect":2},` +
		`{"op":"set","path":["l"],"value":[1,2],"expect":[1]},{"op":"remove","path":["old"],"expect":"s"},` +
		`{"op":"set","path":["new"],"value":{"k":16},"expectAbsent":true}]}`

	if string(encoded) != want {
		t.Errorf("got  %s\nwant %s", encoded, want)
	}
}

func TestDerivePatchRejectsInexpressibleValues(t *testing.T) {
	cases := []struct {
		format        Format
		before, after string
	}{
		{FormatTOML, "", "a = 2020-01-01"},
		{FormatYAML, "a: 1", "a: .nan"},
		{FormatYAML, "a: 1", "a: !secret x"},
		{FormatYAML, "a: &x 1\nb: *x", "a: &x 2\nb: *x"},
	}

	for _, test := range cases {
		if _, err := DerivePatch(test.format, []byte(test.before), []byte(test.after)); codeOf(err) != CodeDocument {
			t.Errorf("%q: %v", test.after, err)
		}
	}

	if _, err := DerivePatch(FormatTOML, []byte("a = 2020-01-01"), []byte("a = 1")); err != nil {
		t.Errorf("replacing a date: %v", err)
	}
}

func TestMergeDocuments(t *testing.T) {
	cases := map[string]struct {
		format            Format
		base, left, right string
		want              string
		conflicts         []string
	}{
		"separate paths": {
			FormatYAML, "a: 1 # one\nb: 2\nc: 3\n", "a: 9 # one\nb: 2\nc: 3\n", "a: 1 # one\nc: 3\nd: 4\n",
			"a: 9 # one\nc: 3\nd: 4\n", nil,
		},
		"identical changes":        {FormatJSON, `{"a":1}`, `{"a":2}`, `{"a":2.0}`, `{"a":2}`, nil},
		"both add one mapping":     {FormatJSON, `{}`, `{"a":{"x":1}}`, `{"a":{"y":1}}`, `{"a":{"x":1,"y":1}}`, nil},
		"both remove":              {FormatJSON, `{"a":1,"b":1}`, `{"b":1}`, `{"b":1}`, `{"b":1}`, nil},
		"different values":         {FormatJSON, `{"a":{"b":1}}`, `{"a":{"b":2}}`, `{"a":{"b":3}}`, "", []string{"a/b"}},
		"change beneath a removal": {FormatJSON, `{"a":{"b":1}}`, `{}`, `{"a":{"b":3}}`, "", []string{"a"}},
		"change beneath a replacement": {
			FormatJSON, `{"a":{"b":1},"c":1}`, `{"a":1,"c":2}`, `{"a":{"b":3},"c":3}`, "", []string{"a", "c"},
		},
		"lists are whole values": {FormatJSON, `{"a":[1]}`, `{"a":[1,2]}`, `{"a":[0,1]}`, "", []string{"a"}},
		"toml keeps dates":       {FormatTOML, "a = 1\n", "a = 2\n", "a = 1\nd = 2020-01-01\n", "a = 2\nd = 2020-01-01\n", nil},
	}

	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			content, conflicts, err := MergeDocuments(test.format, []byte(test.base), []byte(test.left), []byte(test.right))

			if err != nil {
				t.Fatal(err)
			}

			var paths []string

			for _, conflict := range conflicts {
				paths = append(paths, strings.Join(conflict.Path, "/"))
			}

			if string(content) != test.want || strings.Join(paths, " ") != strings.Join(test.conflicts, " ") {
				t.Errorf("got %q with conflicts %q", content, paths)
			}
		})
	}
}

func TestDetectFormat(t *testing.T) {
	for name, want := range map[string]Format{
		"a/config.YML": FormatYAML, "b.yaml": FormatYAML, "c.json": FormatJSON, "d.toml": FormatTOML, "server.properties": FormatProperties,
	} {
		if got, err := DetectFormat(name); got != want || err != nil {
			t.Errorf("%s: %s, %v", name, got, err)
		}
	}

	if _, err := DetectFormat("yaml"); codeOf(err) != CodeFormat {
		t.Errorf("got %v", err)
	}
}

func TestTOMLRejectsConflictingStatements(t *testing.T) {
	sources := map[string]int{
		"a = 1\na.b = 2": 2, "[a]\n[a]": 2, "a.b = 1\n[a]": 2, "[a.b]\n[a]\nb.c = 1": 3, "a = []\n[[a]]": 2, "[[a]]\n[a]": 2,
		"a = {}\n[a.b]": 2, "a = {b = 1, b = 2}": 1, "a = 1 b = 2": 1, "x = 1\na = 01": 2, "\n\na = 2020-13-01": 3, "= 1": 1, "a =": 1,
		"[a": 1, "[]": 1, "a = \"\n\"": 1, "a = 1\n\x01": 2, "a = [1": 1,
	}

	for source, line := range sources {
		_, err := ApplyPatch(FormatTOML, []byte(source), Patch{})

		var failure *Error

		if !errors.As(err, &failure) || failure.Code != CodeDocument || failure.Line != line {
			t.Errorf("%q: %v, want line %d", source, err, line)
		}
	}

	if _, err := ApplyPatch(FormatTOML, []byte("[a.b]\n[a]\nc.d = 1\n[a.c.e]\n"), Patch{}); err != nil {
		t.Errorf("valid table order: %v", err)
	}
}
