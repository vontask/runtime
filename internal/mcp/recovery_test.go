package mcp_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestBackupsOfRuntimeAreReadWithTheirHistory(t *testing.T) {
	content, failed := ask(t, "read_recovery", object{"limit": 1}, func(request *http.Request) any {
		if strings.HasSuffix(request.URL.Path, "/backups") {
			return object{"items": []object{{"id": someApp, "state": "failed"}}, "nextCursor": "more"}
		}

		return object{"overdue": true}
	})

	if failed {
		t.Fatalf("recovery: %v", content)
	}

	record := content["record"].(object)

	if record["recovery"].(object)["overdue"] != true || len(record["runs"].([]any)) != 1 || record["nextCursor"] != "more" {
		t.Fatalf("recovery: %v", record)
	}
}
