package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func sheet(t *testing.T, count, size int) []byte {
	t.Helper()

	items := make([]map[string]any, count)

	for index := range items {
		items[index] = map[string]any{"index": index, "text": strings.Repeat("x", size)}
	}

	content, err := json.Marshal(map[string]any{"items": items, "nextCursor": "after"})

	if err != nil {
		t.Fatal(err)
	}

	return content
}

func TestAnswersFitWithoutLosingItems(t *testing.T) {
	for _, test := range []struct {
		name        string
		content     []byte
		items       int
		cursor, cut bool
	}{
		{"small", sheet(t, 3, 10), 3, true, false},
		{"long text", sheet(t, 3, textLimit+1), 3, true, true},
		{"too many", sheet(t, 100, 4000), 0, false, true},
	} {
		record, remark, err := condense(test.content, true)

		if err != nil {
			t.Fatal(err)
		}

		encoded, _ := json.Marshal(record)
		found := record.(map[string]any)
		items := found["items"].([]any)

		if len(encoded) > answerLimit || (remark != "") != test.cut || (found["nextCursor"] != nil) != test.cursor {
			t.Errorf("%s: %d bytes, %q, cursor %v", test.name, len(encoded), remark, found["nextCursor"])
		}

		if test.items > 0 && len(items) != test.items {
			t.Errorf("%s: %d items", test.name, len(items))
		}

		if test.items == 0 && (len(items) < 2 || !strings.Contains(remark, "Repeat the call with limit")) {
			t.Errorf("%s: %d items, %q", test.name, len(items), remark)
		}
	}
}

func TestOneHugeValueIsCutUntilItFits(t *testing.T) {
	nested := map[string]any{}

	for index := range 300 {
		nested[strings.Repeat("k", index+1)] = []any{strings.Repeat("v", 5000), strings.Repeat("w", 5000)}
	}

	for name, value := range map[string]any{
		"wide": nested, "page": map[string]any{"items": []any{nested, "second"}, "nextCursor": "after"},
	} {
		content, _ := json.Marshal(value)
		record, remark, err := condense(content, name == "page")

		if err != nil || remark == "" {
			t.Fatalf("%s: %q, %v", name, remark, err)
		}

		if encoded, _ := json.Marshal(record); len(encoded) > answerLimit {
			t.Errorf("%s: %d bytes", name, len(encoded))
		}

		if name == "page" && !strings.Contains(remark, "limit 1 ") {
			t.Errorf("the second item was lost silently: %q", remark)
		}
	}
}
