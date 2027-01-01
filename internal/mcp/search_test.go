package mcp_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestFileSearchPassesItsOptions(t *testing.T) {
	var query url.Values

	arguments := object{
		"instance": someInstance, "content": "^took", "contentRegex": true, "caseSensitive": true, "entries": 90,
		"seconds": 4,
	}

	content, failed := ask(t, "search_files", arguments, func(request *http.Request) any {
		query = request.URL.Query()

		return object{
			"path": "", "truncated": true, "skipped": 1, "scanned": 90, "limitedBy": []string{"entries"},
			"limits": object{
				"entries": 90, "fileBytes": 1, "totalBytes": 1, "results": 50, "fileMatches": 3, "seconds": 4,
			},
			"skips":   object{"protected": 1, "secret": 0, "link": 0, "special": 0, "unreadable": 0},
			"matches": []object{{"path": "a.txt", "entry": entry(false), "lines": []object{{"number": 2, "text": "took"}}}},
		}
	})

	if failed || query.Get("contentRegex") != "true" || query.Get("caseSensitive") != "true" ||
		query.Get("entries") != "90" || query.Get("seconds") != "4" || query.Get("rendered") != "false" ||
		query.Has("nameRegex") || query.Has("limit") {
		t.Errorf("failed = %v, query = %v, answer = %v", failed, query, content)
	}

	next, _ := content["nextStep"].(string)

	if !strings.Contains(next, "incomplete") || content["record"].(object)["matchesTotal"] != 1.0 {
		t.Errorf("answer = %v", content)
	}
}
