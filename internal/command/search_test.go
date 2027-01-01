package command_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestFileSearchSaysWhatItLeftOut(test *testing.T) {
	stub := newFake(test, func(call) reply {
		return reply{body: map[string]any{
			"path": "", "matches": []any{}, "truncated": true, "skipped": 3, "scanned": 1200, "scannedBytes": 4096,
			"partialFiles": 1, "limitedBy": []string{"fileBytes", "results", "unknown"},
			"skips": map[string]any{"protected": 1, "secret": 2, "link": 0, "special": 0, "unreadable": 0},
			"limits": map[string]any{
				"entries": 5000, "fileBytes": 1024, "totalBytes": 2048, "results": 7, "fileMatches": 3, "seconds": 10,
			},
		}}
	})

	result := stub.session(test).exec(
		"file", "search", firstID, "--name", `\.log$`, "--name-regex", "--content", "^a b", "--content-regex",
		"--case-sensitive", "--entries", "5000", "--file-bytes", "1024", "--total-bytes", "2048", "--limit", "7",
		"--file-matches", "3", "--seconds", "10",
	)

	if result.code != 0 {
		test.Fatalf("search: %d %s", result.code, result.errors)
	}

	for _, text := range []string{
		"Skipped 3: 1 protected, 2 may contain secrets.", "only the first 1024 bytes", "more than 7 matches",
		"did not name", "The search is incomplete",
	} {
		if !strings.Contains(result.errors, text) {
			test.Errorf("%q is missing from %q", text, result.errors)
		}
	}

	query, err := url.ParseQuery(stub.recorded()[0].query)

	if err != nil {
		test.Fatal(err)
	}

	for name, value := range map[string]string{
		"name": `\.log$`, "nameRegex": "true", "content": "^a b", "contentRegex": "true", "caseSensitive": "true",
		"entries": "5000", "fileBytes": "1024", "totalBytes": "2048", "limit": "7", "fileMatches": "3", "seconds": "10",
	} {
		if query.Get(name) != value {
			test.Errorf("%s = %q, want %q", name, query.Get(name), value)
		}
	}
}
