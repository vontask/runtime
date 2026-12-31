package patch

import (
	"slices"
	"strings"
	"testing"
)

func TestRevertValuesUndoesOnlyWhatIsSelected(t *testing.T) {
	before := "database:\n  host: a\n  password: ${old}\nservers:\n  - id: x\n    port: 1\n"
	after := "database:\n  host: b\n  password: ${new}\nservers:\n  - id: x\n    port: 2\n    key: ${new}\n" +
		"cache:\n  host: c\n  pass: ${new}\n"
	selected := func(text string) bool { return strings.Contains(text, "${new}") }
	content, reverted, err := RevertValues(FormatYAML, []byte(before), []byte(after), selected)

	if err != nil {
		t.Fatal(err)
	}

	wanted := "database:\n  host: b\n  password: ${old}\nservers:\n  - id: x\n    port: 2\ncache:\n  host: c\n"

	if same, err := EqualDocuments(FormatYAML, content, []byte(wanted)); err != nil || !same {
		t.Errorf("content %s, error %v", content, err)
	}

	names := []string{}

	for _, place := range reverted {
		names = append(names, place.String())
	}

	if !slices.Equal(names, []string{"database.password", "servers[id].key", "cache.pass"}) &&
		!slices.Equal(names, []string{"database.password", "servers.[id].key", "cache.pass"}) {
		t.Errorf("names %q", names)
	}
}

func TestRevertValuesKeepsUnrelatedEdits(t *testing.T) {
	after := []byte("a: 1 # kept\n")
	content, reverted, err := RevertValues(FormatYAML, []byte("a: 0\n"), after, func(string) bool { return false })

	if err != nil || len(reverted) > 0 || string(content) != string(after) {
		t.Errorf("content %q, reverted %v, error %v", content, reverted, err)
	}
}
