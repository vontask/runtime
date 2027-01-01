package mcp_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestUpdatesAreReadWithTheirAgents(t *testing.T) {
	answer := func(request *http.Request) any {
		switch {
		case strings.HasSuffix(request.URL.Path, "/agents"):
			return object{"items": []object{{"agentId": someApp, "state": "failed"}}, "nextCursor": "more"}
		case strings.Contains(request.URL.Path, "/runs/"):
			return object{"id": someInstance, "state": "stopped"}
		default:
			return object{"version": "1.2.3"}
		}
	}

	content, failed := ask(t, "read_updates", object{}, answer)

	if failed || content["record"].(object)["version"] != "1.2.3" {
		t.Fatalf("overview: %v", content)
	}

	content, failed = ask(t, "read_updates", object{"run": someInstance, "limit": 1}, answer)

	if failed {
		t.Fatalf("run: %v", content)
	}

	record := content["record"].(object)

	if record["run"].(object)["state"] != "stopped" || len(record["agents"].([]any)) != 1 || record["nextCursor"] != "more" {
		t.Fatalf("run: %v", record)
	}
}
