package command_test

import (
	"net/http"
	"strings"
	"testing"
)

func bulk(state string, failed int) map[string]any {
	return map[string]any{
		"id": firstID, "action": "restart", "state": state, "batchSize": 25, "parallel": 5, "failureLimit": 3,
		"incomplete": false, "createdAt": "2026-12-31T00:00:00Z",
		"author":    map[string]any{"kind": "user", "id": otherID, "name": "Ada"},
		"selection": map[string]any{"names": []string{"Asia"}, "instances": 0},
		"counts": map[string]any{
			"total": 2, "succeeded": 2 - failed, "failed": failed, "refused": 0, "skipped": 0, "cancelled": 0,
			"pending": 0, "running": 0,
		},
	}
}

func TestBulkActsOnlyOnConfirmedTargets(test *testing.T) {
	failed := 0

	stub := newFake(test, func(received call) reply {
		switch {
		case strings.HasSuffix(received.path, "/preview"):
			return reply{body: map[string]any{
				"digest": "sha", "total": 2, "refused": 1, "incomplete": true, "applications": []any{}, "items": []any{},
			}}
		case received.method == http.MethodPost:
			return reply{status: http.StatusCreated, body: bulk("running", 0)}
		default:
			return reply{body: bulk("finished", failed)}
		}
	})

	run := stub.session(test)

	result := run.exec("bulk", "restart", "--scope", firstID)

	if result.code != 2 || !strings.Contains(result.errors, "--digest sha") ||
		!strings.Contains(result.errors, "1 of them would be refused") || !strings.Contains(result.errors, "cannot see") {
		test.Fatalf("an unconfirmed operation returned %d: %s", result.code, result.errors)
	}

	for _, call := range stub.recorded() {
		if !strings.HasSuffix(call.path, "/preview") {
			test.Fatalf("an unconfirmed operation sent %s %s", call.method, call.path)
		}
	}

	if result := run.exec("bulk", "restart"); result.code != 2 {
		test.Errorf("an operation without targets returned %d", result.code)
	}

	if result := run.exec("bulk", "restart", "--scope", firstID, "--yes", "--wait"); result.code != 0 {
		test.Errorf("a confirmed operation returned %d: %s", result.code, result.errors)
	}

	calls := stub.recorded()

	if body := calls[len(calls)-2].body; !strings.Contains(body, `"digest":"sha"`) {
		test.Errorf("the confirmed targets are not named in %s", body)
	}

	failed = 1

	if result := run.exec("bulk", "restart", "--scope", firstID, "--digest", "sha", "--wait"); result.code != 7 {
		test.Errorf("an operation with a failed instance returned %d", result.code)
	}
}

func TestInclusionUsesTheCurrentVersion(test *testing.T) {
	contents := map[string]any{
		"group":   map[string]any{"id": firstID, "kind": "group", "name": "Asia", "path": "asia"},
		"version": 7, "instances": 3, "waiting": 1, "homeApplications": 0, "includedApplications": 2, "included": true,
		"incomplete": false,
	}

	stub := newFake(test, func(call) reply { return reply{body: contents} })

	run := stub.session(test)

	result := run.exec("group", "include", firstID, "--scope", otherID)

	if result.code != 0 || !strings.Contains(result.output, "INCLUDED APPLICATIONS") {
		test.Fatalf("including returned %d: %s%s", result.code, result.output, result.errors)
	}

	calls := stub.recorded()

	if body := calls[len(calls)-1].body; !strings.Contains(body, `"version":7`) || !strings.Contains(body, otherID) {
		test.Errorf("the change is %s", body)
	}

	for _, arguments := range [][]string{
		{"group", "include", firstID}, {"group", "rule", firstID}, {"group", "rule", firstID, "--clear", "--label", "a=b"},
		{"group", "members", firstID, "--home", "--included"}, {"access-request", "approve"},
		{"access-request", "reject", firstID, "--all"}, {"instance", "label", firstID, "region"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v returned %d", arguments, result.code)
		}
	}
}
