package capture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/patch"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/resolve"
)

var (
	values = map[string]string{
		"port": "25565", "host": "db.example", "empty": "", "block": "first\nsecond\n", "none": "",
		"password": "hunter2-Z", "quoted": `p"a\s's`, "key": "-----BEGIN KEY-----\nabcdefghij\n-----END KEY-----\n",
	}
	secrets = map[string]bool{"password": true, "quoted": true, "key": true, "none": true}
)

func prepare(t testing.TB, path, template string) Source {
	t.Helper()
	rendered, err := resolve.Substitute([]byte(template), values)
	if err != nil {
		t.Fatal(err)
	}
	source := Source{Path: path, Template: []byte(template), Rendered: rendered, Spans: Locate([]byte(template), values, secrets), Expanded: true}
	for name := range secrets {
		source.Secrets = append(source.Secrets, []byte(values[name]))
	}
	if err := source.Check(); err != nil {
		t.Fatal(err)
	}

	return source
}

func compare(t testing.TB, source Source, live string, volatile ...protocol.Volatile) Result {
	t.Helper()
	result, err := Compare(source, []byte(live), volatile)
	if err != nil {
		t.Fatalf("%v\ntemplate %q\nlive %q", err, source.Template, live)
	}
	checkSecrets(t, result)

	return result
}

// checkSecrets decodes a patch, so that the search does not depend on the code under test.
func checkSecrets(t testing.TB, result Result) {
	t.Helper()
	var texts []string
	var collect func(any)
	collect = func(value any) {
		switch value := value.(type) {
		case string:
			texts = append(texts, value)
		case []any:
			for _, item := range value {
				collect(item)
			}
		case map[string]any:
			for name, item := range value {
				texts = append(texts, name)
				collect(item)
			}
		}
	}
	if result.Patch != nil {
		var decoded any
		if err := json.Unmarshal(result.Patch, &decoded); err != nil {
			t.Fatal(err)
		}
		collect(decoded)
	}
	texts = append(texts, string(result.Content), fmt.Sprintf("%q", result.Withheld))
	for name := range secrets {
		for _, text := range texts {
			if values[name] != "" && strings.Contains(text, values[name]) {
				t.Fatalf("%s is in %q", name, text)
			}
		}
	}
}

// replay applies a result to the template and renders it, as the control plane and the next deployment do.
func replay(t testing.TB, source Source, result Result) string {
	t.Helper()
	content := source.Template
	switch result.Form {
	case protocol.FormContent:
		content = result.Content
	case protocol.FormPatch:
		format, _ := patch.DetectFormat(source.Path)
		operations, err := patch.ParsePatch(result.Patch)
		if err != nil {
			t.Fatal(err)
		}
		content, err = patch.ApplyPatch(format, content, operations)
		if err != nil {
			t.Fatalf("%v\n%s\n%s", err, result.Patch, source.Template)
		}
	}
	if !result.Template && result.Form != "" {
		return string(content)
	}
	written, err := resolve.Substitute(content, values)
	if err != nil {
		t.Fatal(err)
	}

	return string(written)
}

func same(t testing.TB, path, first, second string) bool {
	t.Helper()
	format, _ := patch.DetectFormat(path)
	left, err := patch.ReadDocument(format, []byte(first))
	if err != nil {
		t.Fatalf("%v in %q", err, first)
	}
	right, err := patch.ReadDocument(format, []byte(second))
	if err != nil {
		t.Fatalf("%v in %q", err, second)
	}

	return left.Equals(right)
}

func TestValues(t *testing.T) {
	yaml := "# ${password}\nport: ${port}\nurl: \"http://${host}/\"\nauth:\n  user: root\n  password: ${password}\nlist: [1, 2]\nlog: info\n"
	live := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(yaml, "${port}", "25565"), "${host}", "db.example"), "${password}", "hunter2-Z")
	for name, test := range map[string]struct {
		path, template, live string
		patch                string
		withheld             []protocol.Withholding
	}{
		"reformatted":        {"a.yml", yaml, "log: 'info'\nlist:\n- 1\n- 2\n" + strings.Split(live, "list")[0], "", nil},
		"plain value":        {"a.yml", yaml, strings.Replace(live, "info", "debug", 1), `[{"op":"set","path":["log"],"value":"debug","expect":"info"}]`, nil},
		"public reference":   {"a.yml", yaml, strings.Replace(live, "port: 25565", "port: 1", 1), `[{"op":"set","path":["port"],"value":1,"expect":"${port}"}]`, nil},
		"escaped reference":  {"a.yml", yaml, live + "x: ${port} $${HOME} ${HOME}\n", `[{"op":"set","path":["x"],"value":"$${port} $$${HOME} ${HOME}","expectAbsent":true}]`, nil},
		"secret and another": {"a.yml", yaml, strings.NewReplacer("password: hunter2-Z", "password: new", "info", "debug").Replace(live), `[{"op":"set","path":["log"],"value":"debug","expect":"info"}]`, []protocol.Withholding{{Reason: SecretChanged, Key: []string{"auth", "password"}}}},
		"secret removed":     {"a.yml", yaml, strings.Replace(live, "  password: hunter2-Z\n", "", 1), "", []protocol.Withholding{{Reason: SecretChanged, Key: []string{"auth", "password"}}}},
		"parent removed":     {"a.yml", yaml, strings.Replace(live, "auth:\n  user: root\n  password: hunter2-Z\n", "", 1), "", []protocol.Withholding{{Reason: SecretChanged, Key: []string{"auth"}}}},
		"copied, nested":     {"a.yml", yaml, live + "z:\n  - a: \"x hunter2\\x2dZ\"\n", "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{"z"}}}},
		"copied to a key":    {"a.yml", yaml, live + "z:\n  b:\n    1: 2\n  hunter2-Z: 1\n", "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{"z"}}}},
		"copied, top key":    {"a.yml", yaml, live + "hunter2-Z: 1\n", "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{}}}},
		"only a comment":     {"a.yml", yaml, live + "# hunter2-Z\n", "", nil},
		"malformed":          {"a.yml", yaml, live + "x: [\n", "", []protocol.Withholding{{Reason: Malformed}}},
		"json escape":        {"a.json", `{"a":"${port}","b":1}`, `{"a":"25565","b":"p\"a\\s\u0027s"}`, "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{"b"}}}},
		"properties escape":  {"a.properties", "a=${port}\nb=1\n", "a=25565\nb=hunter2\\u002dZ\n", "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{"b"}}}},
		"toml literal":       {"a.toml", "a = \"${port}\"\nb = 1\n", "a = \"25565\"\nb = '''\np\"a\\s's'''\n", "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{"b"}}}},
		"wrapped key":        {"a.yml", yaml, live + "k: |\n    -----BEGIN KEY-----\n    abcdefghij\n    -----END KEY-----\n", "", []protocol.Withholding{{Reason: SecretPresent, Key: []string{"k"}}}},
		"empty secret":       {"a.yml", "a: \"${none}\"\n", "a: chosen\n", "", []protocol.Withholding{{Reason: SecretChanged, Key: []string{"a"}}}},
		"public number":      {"a.toml", "a = 1\n[b]\nc = 2\n", "a = 1\n[b]\nc = 3\n", `[{"op":"set","path":["b","c"],"value":3,"expect":2}]`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			result := compare(t, prepare(t, test.path, test.template), test.live)
			got := ""
			if result.Patch != nil {
				got = strings.TrimSuffix(strings.TrimPrefix(string(result.Patch), `{"operations":`), "}")
			}
			if got != test.patch || !slices.EqualFunc(result.Withheld, test.withheld, func(a, b protocol.Withholding) bool {
				return a.Reason == b.Reason && slices.Equal(a.Key, b.Key)
			}) {
				t.Fatalf("got %s, %v, %v, %s", result.Form, got, result.Withheld, result.Content)
			}
			if want := (map[bool]protocol.ChangeForm{true: protocol.FormPatch, false: ""})[test.patch != ""]; result.Form != want && (len(test.withheld) == 0 || test.patch != "" || result.Form != protocol.FormWithheld) {
				t.Fatalf("form is %q", result.Form)
			}
		})
	}
}

func TestSecretThatChangesTheStructure(t *testing.T) {
	template := "auth:\n  ${pair}\nlog: info\n"
	rendered := "auth:\n  user: root\n  pass: x9\nlog: info\n"
	mapped := map[string]string{"pair": "user: root\n  pass: x9"}
	source := Source{
		Path: "a.yml", Template: []byte(template), Rendered: []byte(rendered), Expanded: true,
		Spans: Locate([]byte(template), mapped, map[string]bool{"pair": true}), Secrets: [][]byte{[]byte(mapped["pair"])},
	}
	result, err := Compare(source, []byte("auth:\n  user: root\n  pass: changed\nlog: info\n"), nil)
	if err != nil || result.Form != protocol.FormWithheld || result.Withheld[0].Reason != SecretChanged {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestTemplateThatIsOnlyValidOnceRendered(t *testing.T) {
	source := prepare(t, "a.json", "{\n  \"port\": ${port},\n  \"password\": \"${password}\",\n  \"log\": \"info\"\n}\n")
	live := strings.Replace(string(source.Rendered), "info", "${debug}", 1)
	result := compare(t, source, live)
	want := "{\n  \"port\": ${port},\n  \"password\": \"${password}\",\n  \"log\": \"$${debug}\"\n}\n"
	if result.Form != protocol.FormContent || string(result.Content) != want || !result.Template {
		t.Fatalf("%s %s %v", result.Form, result.Content, result.Withheld)
	}
	result = compare(t, source, strings.Replace(live, "hunter2-Z", "other", 1))
	if result.Form != protocol.FormContent || string(result.Content) != want || len(result.Withheld) != 1 || result.Withheld[0].Key[0] != "password" {
		t.Fatalf("%s %s %v", result.Form, result.Content, result.Withheld)
	}
}

func TestVolatile(t *testing.T) {
	source := prepare(t, "plugins/a.yml", "worlds:\n  one:\n    seen: 1\n    size: 2\n  two:\n    seen: 1\nstamp: 1\nport: ${port}\n")
	rules := []protocol.Volatile{
		{Pattern: "**/*.yml", Key: []string{"worlds", "*", "seen"}},
		{Pattern: "plugins/*", Key: []string{"stamp"}},
		{Pattern: "plugins/*", Key: []string{"gone", "x"}},
		{Pattern: "other/*", Key: []string{"port"}},
	}
	result := compare(t, source, "worlds:\n  one:\n    seen: 5\n    size: 2\n  three:\n    seen: 9\nport: 25565\n", rules...)
	if result.Form != "" || len(result.Unmatched) != 1 || result.Unmatched[0].Key[0] != "gone" {
		t.Fatalf("%+v", result)
	}
	result = compare(t, source, "worlds:\n  one:\n    seen: 5\n    size: 3\n  two:\n    seen: 1\nstamp: 7\nport: 25565\n", rules...)
	if got, want := string(result.Patch), `{"operations":[{"op":"set","path":["worlds","one","size"],"value":3,"expect":2}]}`; got != want {
		t.Fatalf("%s", got)
	}
}

func TestLines(t *testing.T) {
	template := "\ufeffhost=${host}\r\nsecret ${password}\r\n${block}tail ${empty}\r\n$${kept} $5\r\nlast"
	for name, test := range map[string]struct {
		change       func(string) string
		want, reason string
	}{
		"unchanged":            {func(live string) string { return live }, "", ""},
		"other line":           {func(live string) string { return strings.Replace(live, "last", "new ${port}\n${HOME}", 1) }, strings.Replace(template, "last", "new $${port}\n${HOME}", 1), ""},
		"final line ending":    {func(live string) string { return live + "\n" }, template + "\n", ""},
		"byte order mark":      {func(live string) string { return strings.TrimPrefix(live, "\ufeff") }, strings.Replace(strings.TrimPrefix(template, "\ufeff"), "${host}", "db.example", 1), ""},
		"public reference":     {func(live string) string { return strings.Replace(live, "db.example", "x", 1) }, strings.Replace(template, "${host}", "x", 1), ""},
		"part of a value":      {func(live string) string { return strings.Replace(live, "second", "2nd", 1) }, strings.Replace(strings.Replace(template, "${block}", "first\n2nd\n", 1), "${empty}", "${empty}", 1), ""},
		"line within a value":  {func(live string) string { return strings.Replace(live, "second", "x\nsecond", 1) }, strings.Replace(template, "${block}", "first\nx\nsecond\n", 1), ""},
		"secret line":          {func(live string) string { return strings.Replace(live, "secret ", "secret: ", 1) }, "", SecretChanged},
		"secret line ending":   {func(live string) string { return strings.Replace(live, "Z\r\n", "Z\n", 1) }, "", SecretChanged},
		"secret line deleted":  {func(live string) string { return strings.Replace(live, "secret hunter2-Z\r\n", "", 1) }, "", SecretChanged},
		"secret copied":        {func(live string) string { return live + "\nhunter2-Z" }, "", SecretPresent},
		"secret copied, coded": {func(live string) string { return live + "\n<a b=\"p&quot;a\\s&#39;s\"/>" }, "", SecretPresent},
		"part of a key":        {func(live string) string { return live + "\n> abcdefghij" }, "", SecretPresent},
		"binary":               {func(live string) string { return live + "\x00" }, "", Binary},
		"not UTF-8":            {func(live string) string { return live + "\xff" }, "", Binary},
		"too large":            {func(live string) string { return live + strings.Repeat("x\n", Limit/2) }, "", TooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			source := prepare(t, "a.conf", template)
			live := test.change(string(source.Rendered))
			result := compare(t, source, live)
			if test.reason != "" {
				if result.Form != protocol.FormWithheld || result.Withheld[0].Reason != test.reason || result.Content != nil {
					t.Fatalf("%+v", result)
				}

				return
			}
			if string(result.Content) != test.want {
				t.Fatalf("\n got %q\nwant %q", result.Content, test.want)
			}
			if test.want != "" && replay(t, source, result) != live {
				t.Fatal("the live content is not reproduced")
			}
		})
	}
}

func TestSecretOverSeveralLines(t *testing.T) {
	source := prepare(t, "key.pem", "a\n${key}b\n")
	if result := compare(t, source, strings.Replace(string(source.Rendered), "b\n", "c\n", 1)); string(result.Content) != "a\n${key}c\n" {
		t.Fatalf("%+v", result)
	}
	if result := compare(t, source, strings.Replace(string(source.Rendered), "abcdefghij\n", "", 1)); result.Form != protocol.FormWithheld {
		t.Fatalf("%+v", result)
	}
}

func TestPlainFileIsNotEscaped(t *testing.T) {
	for _, path := range []string{"a.txt", "a.yml"} {
		source := Source{Path: path, Template: []byte("a: 1\n"), Rendered: []byte("a: 1\n")}
		live := "a: ${b.c} $${d}\n"
		result := compare(t, source, live)
		if result.Template || replay(t, source, result) != live {
			t.Fatalf("%+v", result)
		}
	}
}

func TestSourceThatDoesNotMatchIsRefused(t *testing.T) {
	source := prepare(t, "a.txt", "a ${port} ${password}")
	for name, damage := range map[string]func(*Source){
		"range":    func(source *Source) { source.Spans[1].End = 999 },
		"order":    func(source *Source) { slices.Reverse(source.Spans) },
		"missing":  func(source *Source) { source.Spans = source.Spans[:1] },
		"template": func(source *Source) { source.Template = []byte("b ${port} ${password}") },
		"plain":    func(source *Source) { source.Spans, source.Expanded = nil, false },
	} {
		broken := source
		broken.Spans = slices.Clone(source.Spans)
		damage(&broken)
		if _, err := Compare(broken, []byte("x"), nil); err == nil || strings.Contains(err.Error(), values["password"]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, reason := range []string{Asset, TooLarge} {
		if result, err := Compare(Source{Withheld: reason}, []byte("x"), nil); err != nil || result.Withheld[0].Reason != reason {
			t.Errorf("%+v %v", result, err)
		}
	}
}

func TestLargeFilesStayFast(t *testing.T) {
	source := prepare(t, "a.txt", strings.Repeat("a\nb\n", Limit/8)+"${password}\n")
	live := strings.Repeat("b\na\na\n", Limit/12) + values["password"] + "\n"
	begun := time.Now()
	result := compare(t, source, live)
	var peeled, nested strings.Builder
	for index := range 20000 {
		fmt.Fprintf(&peeled, "%d\n", index)
		fmt.Fprintf(&nested, "%d\n", 20000-index)
	}
	compare(t, prepare(t, "b.txt", peeled.String()), nested.String())
	if result.Form != protocol.FormContent || time.Since(begun) > 20*time.Second {
		t.Fatalf("%s after %v", result.Form, time.Since(begun))
	}
}

var pieces = []string{
	"${port}", "${host}", "${password}", "${quoted}", "${empty}", "${none}", "$${x}", "${HOME}", "$", "{", "a", "b: c", " ", "é", "7",
}

func randomText(random *rand.Rand, count int) string {
	text := ""
	for range random.IntN(count) {
		text += pieces[random.IntN(len(pieces))]
	}

	return text
}

// randomEdit also inserts references, escapes, and copies of secrets.
func randomEdit(random *rand.Rand, text string) string {
	for range 1 + random.IntN(3) {
		lines := strings.SplitAfter(text, "\n")
		position := random.IntN(len(lines))
		added := []string{"new\n", "${port}\n", "$${a}$\n", values["password"] + "\n", "x\r\n", "", "end"}[random.IntN(7)]
		switch random.IntN(5) {
		case 0:
			lines[position] = added
		case 1:
			lines = slices.Insert(lines, position, added)
		case 2:
			lines = slices.Delete(lines, position, position+1)
		case 3:
			lines[position] = strings.ToUpper(lines[position])
		case 4:
			other := random.IntN(len(lines))
			lines[position], lines[other] = lines[other], lines[position]
		}
		text = strings.Join(lines, "")
	}

	return text
}

func TestRandomLinesAreReproduced(t *testing.T) {
	forms := map[protocol.ChangeForm]int{}
	for seed := range uint64(30000) {
		random := rand.New(rand.NewPCG(seed, 1))
		template := ""
		for range random.IntN(8) {
			template += randomText(random, 5) + []string{"\n", "\r\n", "${block}", "${key}", "\n\n", ""}[random.IntN(6)]
		}
		source := prepare(t, "a.conf", template)
		live := randomEdit(random, string(source.Rendered))
		result := compare(t, source, live)
		forms[result.Form]++
		if result.Form != protocol.FormWithheld && replay(t, source, result) != live {
			t.Fatalf("seed %d: template %q\nlive %q\ngave %q", seed, template, live, result.Content)
		}
	}
	if forms[protocol.FormContent] < 3000 || forms[protocol.FormWithheld] < 3000 {
		t.Fatalf("the edits are one-sided: %v", forms)
	}
}

// randomTree fills a tree with text whose references are still in place.
func randomTree(random *rand.Rand, depth int) map[string]any {
	tree := map[string]any{}
	for range 1 + random.IntN(4) {
		name := []string{"a", "b", "c.d", "e f", "g", "${host}", "$${x}"}[random.IntN(7)]
		switch choice := random.IntN(6); {
		case choice == 0 && depth < 3:
			tree[name] = randomTree(random, depth+1)
		case choice == 1 && depth < 3:
			tree[name] = []any{strings.ReplaceAll(randomText(random, 3), "${quoted}", ""), float64(random.IntN(9))}
		case choice == 2:
			tree[name] = float64(random.IntN(100))
		default:
			tree[name] = strings.ReplaceAll(randomText(random, 4), "${quoted}", "")
		}
	}

	return tree
}

func mutateTree(random *rand.Rand, tree map[string]any) {
	names := make([]string, 0, len(tree))
	for name := range tree {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		switch random.IntN(6) {
		case 0:
			delete(tree, name)
		case 1:
			tree[name] = []any{"new", "${port}", values["password"], "$${b}", 4.0, true}[random.IntN(6)]
		case 2:
			if inner, nested := tree[name].(map[string]any); nested {
				mutateTree(random, inner)
			}
		case 3:
			tree["${new}"] = map[string]any{"x": "${HOME}"}
		}
	}
}

func TestRandomValuesAreReproduced(t *testing.T) {
	for _, path := range []string{"a.json", "a.yml", "a.toml", "a.properties"} {
		t.Run(path, func(t *testing.T) {
			format, _ := patch.DetectFormat(path)
			forms := map[protocol.ChangeForm]int{}
			partial := 0
			for seed := range uint64(4000) {
				random := rand.New(rand.NewPCG(seed, 2))
				write := func(tree map[string]any) []byte {
					operations := patch.Patch{}
					for name, value := range tree {
						if format == patch.FormatProperties {
							value = fmt.Sprint(value)
						}
						encoded, _ := json.Marshal(value)
						operations.Operations = append(operations.Operations, patch.Operation{Action: patch.ActionSet, Path: []patch.Segment{{Key: name}}, Value: encoded})
					}
					slices.SortFunc(operations.Operations, func(a, b patch.Operation) int { return strings.Compare(a.Path[0].Key, b.Path[0].Key) })
					content, err := patch.ApplyPatch(format, []byte(map[bool]string{true: "{\n}\n"}[format == patch.FormatJSON]), operations)
					if err != nil {
						t.Fatal(err)
					}

					return content
				}
				source := prepare(t, path, string(write(randomTree(random, 0))))
				reading, err := patch.ReadDocument(format, source.Rendered)
				if err != nil {
					continue
				}
				var tree map[string]any
				if err := json.Unmarshal(reading.Encode(), &tree); err != nil {
					t.Fatal(err)
				}
				mutateTree(random, tree)
				live := string(write(tree))
				result := compare(t, source, live)
				forms[result.Form]++
				if len(result.Withheld) > 0 {
					if result.Form == protocol.FormPatch {
						partial++
						replay(t, source, result)
					}

					continue
				}
				if !same(t, path, replay(t, source, result), live) {
					t.Fatalf("seed %d: %s\ntemplate\n%s\nlive\n%s\n%s%s", seed, result.Form, source.Template, live, result.Patch, result.Content)
				}
			}
			if forms[protocol.FormPatch] < 500 || partial < 50 {
				t.Fatalf("the edits are one-sided: %v, %d partial", forms, partial)
			}
		})
	}
}

func FuzzCompare(f *testing.F) {
	for _, path := range []string{"a.json", "a.yml", "a.toml", "a.properties", "a.txt"} {
		f.Add(path, "a: ${password}\nb: ${port}\n", "a: hunter2-Z\nb: 3\n")
		f.Add(path, "{\"a\":\"${port}\",\"b\":1}", "{\"a\":\"${port}\"}")
		f.Add(path, "a = \"${host}\"\n[b]\nc = 1", "a = \"$${host}\"\n[b]\nc = 2")
		f.Add(path, "a: &x ${port}\nb: *x\n", "a: &x 1\nb: *x\nc: 2001-01-01")
	}
	f.Fuzz(func(t *testing.T, path, template, live string) {
		rendered, err := resolve.Substitute([]byte(template), values)
		if err != nil || bytes.Contains([]byte(path), []byte("/")) {
			return
		}
		source := prepare(t, path, template)
		result := compare(t, source, live)
		if len(result.Withheld) > 0 || result.Form == "" {
			return
		}
		written := replay(t, source, result)
		if _, err := patch.DetectFormat(path); err != nil && written != live {
			t.Fatalf("%q became %q instead of %q", rendered, written, live)
		} else if err == nil && written != live && !same(t, path, written, live) {
			t.Fatalf("%q became %q instead of %q", rendered, written, live)
		}
	})
}
