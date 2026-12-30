package patch

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

var formats = []Format{FormatYAML, FormatJSON, FormatTOML, FormatProperties}

var words = []string{
	"a", "b", "c", "server.port", "", "yes", "null", "1", "0x10", "1e5", "~", "- x", "# x", "a: b", "=", "<<", "é", "😀",
	" lead", "trail ", "two\nlines\n", "\nstart", "tab\t", "\r\n", "'", "\"", "\\", "\x7f", "\u0085", "[", "${x}", "'''", `"""`,
	"2020-01-01", "12:30:45", " ", "\ufeff", ".inf", "a#b", "a #b", "!t", "&x", "*x", "%d", "@", "`", "|", "\\u0041",
}

var numbers = []string{"0", "1", "-1", "1.0", "1.50", "-0.0", "1e5", "2E-3", "9007199254740993", "0.1", "1e300"}

func randomValue(random *rand.Rand, format Format, depth int) *node {
	choice := random.IntN(8)

	if depth == 0 || depth < 4 && choice < 3 {
		mapping := newMapping()

		for range random.IntN(5) {
			mapping.assign(words[random.IntN(len(words))], randomValue(random, format, depth+1))
		}

		if format == FormatProperties {
			for _, field := range mapping.fields {
				field.value = newString(words[random.IntN(len(words))])
			}
		}

		return mapping
	}

	switch {
	case depth < 4 && choice == 3:
		list := &node{kind: kindList}

		for range random.IntN(4) {
			list.items = append(list.items, randomValue(random, format, depth+1))
		}

		return list
	case choice == 4:
		return newNumber(numbers[random.IntN(len(numbers))])
	case choice == 5:
		return &node{kind: kindBool, text: []string{"true", "false"}[random.IntN(2)]}
	case choice == 6 && format != FormatTOML:
		return &node{kind: kindNull}
	}

	return newString(words[random.IntN(len(words))])
}

// mutateValue changes part of a tree so that pairs of documents share structure.
func mutateValue(random *rand.Rand, format Format, value *node, depth int) *node {
	copied := value.clone()

	if copied.kind == kindMapping && (depth == 0 || random.IntN(3) > 0) {
		for _, field := range copied.present() {
			switch random.IntN(5) {
			case 0:
				copied.discard(field.name)
			case 1:
				if format == FormatProperties {
					field.value = newString(words[random.IntN(len(words))])
				} else {
					field.value = mutateValue(random, format, field.value, depth+1)
				}
			}
		}

		if random.IntN(2) == 0 {
			added := randomValue(random, format, max(depth+1, 1))

			if format == FormatProperties {
				added = newString("new")
			}

			copied.assign(words[random.IntN(len(words))], added)
		}

		return copied
	}

	if copied.kind == kindList && random.IntN(3) > 0 {
		if len(copied.items) > 0 && random.IntN(2) == 0 {
			position := random.IntN(len(copied.items))

			copied.items[position] = mutateValue(random, format, copied.items[position], depth+1)
		}

		position := random.IntN(len(copied.items) + 1)

		copied.items = slices.Insert(copied.items, position, randomValue(random, format, depth+1))

		return copied
	}

	return randomValue(random, format, max(depth, 1))
}

// renderValue writes a tree as a document. TOML alternates between inline values and sections.
func renderValue(t *testing.T, random *rand.Rand, format Format, value *node) []byte {
	t.Helper()

	empty := ""

	if format == FormatJSON {
		empty = "{\n  \"\": 1\n}\n"
	}

	if format == FormatTOML && random.IntN(2) == 0 {
		var output strings.Builder

		renderDotted(&output, nil, value)

		return []byte(output.String())
	}

	source, err := parseDocument(format, []byte(empty))

	if err != nil {
		t.Fatal(err)
	}

	content, err := renderDocument(format, []byte(empty), source, value)

	if err != nil {
		t.Fatalf("render %s: %v", readRaw(value), err)
	}

	return content
}

func renderDotted(output *strings.Builder, path []string, value *node) {
	for _, field := range value.present() {
		nested := append(slices.Clone(path), field.name)

		if field.value.kind == kindMapping && len(field.value.index) > 0 {
			renderDotted(output, nested, field.value)

			continue
		}

		output.WriteString(joinKeys(nested) + " = " + strings.ReplaceAll(renderInline(field.value), ", ", ", # note\n  "))
		output.WriteString(" # end\n")
	}
}

func checkDerivation(t *testing.T, format Format, before []byte, after []byte) {
	t.Helper()

	patch, err := DerivePatch(format, before, after)

	if err != nil {
		t.Fatalf("derive %s from\n%s\nto\n%s\n%v", format, before, after, err)
	}

	result, err := ApplyPatch(format, before, patch)

	if err != nil {
		t.Fatalf("apply %s to\n%s\n%v", format, before, err)
	}

	written, _ := parseDocument(format, result)
	wanted, _ := parseDocument(format, after)

	if !equalNodes(written.tree(), wanted.tree()) {
		t.Fatalf("%s\n%s\nbecame\n%s\nnot\n%s", format, before, result, after)
	}
}

func TestDerivedPatchReproducesRandomDocuments(t *testing.T) {
	for _, format := range formats {
		t.Run(string(format), func(t *testing.T) {
			for seed := range uint64(4000) {
				random := rand.New(rand.NewPCG(seed, 1))
				value := randomValue(random, format, 0)
				before := renderValue(t, random, format, value)
				after := renderValue(t, random, format, mutateValue(random, format, value, 0))

				checkDerivation(t, format, before, after)
			}
		})
	}
}

func TestMergeIsSymmetric(t *testing.T) {
	for _, format := range formats {
		t.Run(string(format), func(t *testing.T) {
			merged := 0

			for seed := range uint64(3000) {
				random := rand.New(rand.NewPCG(seed, 2))
				value := randomValue(random, format, 0)
				base := renderValue(t, random, format, value)
				left := renderValue(t, random, format, mutateValue(random, format, value, 0))
				right := renderValue(t, random, format, mutateValue(random, format, value, 0))

				first, firstConflicts, firstErr := MergeDocuments(format, base, left, right)
				second, secondConflicts, secondErr := MergeDocuments(format, base, right, left)

				if firstErr != nil || secondErr != nil {
					t.Fatalf("%v, %v\nbase\n%s\nleft\n%s\nright\n%s", firstErr, secondErr, base, left, right)
				}

				if fmt.Sprint(firstConflicts) != fmt.Sprint(secondConflicts) {
					t.Fatalf("conflicts differ: %v and %v", firstConflicts, secondConflicts)
				}

				if len(firstConflicts) > 0 {
					continue
				}

				merged++

				one, _ := parseDocument(format, first)
				two, _ := parseDocument(format, second)

				if !equalNodes(one.tree(), two.tree()) {
					t.Fatalf("merges differ:\n%s\n%s", first, second)
				}
			}

			if merged < 100 {
				t.Errorf("only %d of the merges had no conflict", merged)
			}
		})
	}
}

// writeComments writes a random YAML document with a numbered comment in every place that allows one.
func writeComments(random *rand.Rand, output *strings.Builder, indent string, depth int, count *int) {
	whole := func(chance float64) {
		if random.Float64() < chance {
			*count++

			fmt.Fprintf(output, "%s# c%d;\n", indent, *count)
		}
	}

	inline := func() string {
		if random.Float64() >= 0.3 {
			return ""
		}

		*count++

		return fmt.Sprintf(" # c%d;", *count)
	}

	list := depth > 0 && random.IntN(3) == 0

	for index := range 1 + random.IntN(3) {
		whole(0.3)

		if random.IntN(5) == 0 {
			output.WriteByte('\n')
		}

		whole(0.2)

		if list {
			fmt.Fprintf(output, "%s- k: v%s\n%s  j: 2%s\n", indent, inline(), indent, inline())

			continue
		}

		switch choice := random.IntN(5); {
		case choice < 2 && depth < 4:
			fmt.Fprintf(output, "%sk%d:%s\n", indent, index, inline())
			writeComments(random, output, indent+"  ", depth+1, count)
		case choice == 2:
			fmt.Fprintf(output, "%sk%d: |%s\n%s  text\n%s  # text\n", indent, index, inline(), indent, indent)
		case choice == 3:
			fmt.Fprintf(output, "%sk%d: [a, b]%s\n", indent, index, inline())
		default:
			fmt.Fprintf(output, "%sk%d:%s\n", indent, index, inline())
		}
	}

	whole(0.2)
}

func TestYAMLCommentsSurviveAnEdit(t *testing.T) {
	patch := mustPatch(t, `{"op":"set","path":["zz"],"value":1}`)
	refused := 0

	for seed := range uint64(5000) {
		var source strings.Builder

		count := 0

		writeComments(rand.New(rand.NewPCG(seed, 3)), &source, "", 0, &count)

		content, err := ApplyPatch(FormatYAML, []byte(source.String()), patch)

		if codeOf(err) == CodeDocument {
			refused++

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		for index := range count {
			if marker := fmt.Sprintf("# c%d;", index+1); strings.Count(string(content), marker) != 1 {
				t.Fatalf("%s is missing or repeated:\n%s\n----\n%s", marker, source.String(), content)
			}
		}
	}

	if refused > 50 {
		t.Errorf("%d documents were refused", refused)
	}
}

func FuzzDerivePatch(f *testing.F) {
	seeds := []string{
		"a: 1\nb:\n  - x: 1\n", "a: &x 1\nb: *x\n", `{"a":[1,{"b":null}]}`, "[a]\nb.c = 1\n[[d]]\ne = {f = 1}\n", "a=1\nb\\\n c", "",
		"a = [1, # x\n2,\n]\n", "a: |\n  x\n\n\n", "? a\n: - b\n", "a = '''\nx'''''\n",
	}

	for index := range formats {
		for _, first := range seeds {
			for _, second := range seeds {
				f.Add(uint8(index), []byte(first), []byte(second))
			}
		}
	}

	f.Fuzz(func(t *testing.T, choice uint8, before []byte, after []byte) {
		format := formats[int(choice)%len(formats)]
		source, err := parseDocument(format, before)

		if err != nil {
			return
		}

		if format == FormatTOML {
			var values map[string]any

			if err := toml.Unmarshal(before, &values); err != nil {
				t.Fatalf("accepted invalid TOML %q: %v", before, err)
			}
		}

		if same, err := ApplyPatch(format, before, Patch{}); err != nil || !bytes.Equal(same, before) {
			t.Fatalf("an empty patch changed the document: %v", err)
		}

		target, err := parseDocument(format, after)

		if err != nil {
			return
		}

		if source.tree().binds() || target.tree().binds() || target.tree().marked() || source.tree().marked() {
			_, _ = DerivePatch(format, before, after)

			return
		}

		_, err = DerivePatch(format, before, after)

		var failure *Error

		if errors.As(err, &failure) && failure.Reason == "the change would lose a comment" {
			return
		}

		if err != nil {
			t.Fatalf("%s\n%q\n%q\n%v", format, before, after, err)
		}
	})
}

func FuzzParsePatch(f *testing.F) {
	f.Add([]byte(`{"operations":[{"op":"set","path":["a",{"match":{"b":1}}],"value":1,"expect":null}]}`), []byte(`{"a":[{"b":1}]}`))

	f.Fuzz(func(t *testing.T, content []byte, base []byte) {
		patch, err := ParsePatch(content)

		if err != nil {
			return
		}

		for _, format := range formats {
			_, _ = ApplyPatch(format, base, patch)
		}
	})
}
