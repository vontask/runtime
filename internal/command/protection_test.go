package command_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestProtectionCommandsSendContractShapes(t *testing.T) {
	var calls []call
	stub := newFake(t, func(received call) reply {
		calls = append(calls, received)

		switch received.method {
		case http.MethodPost:
			return reply{status: http.StatusCreated, body: map[string]any{
				"id": firstID, "volume": "worlds", "path": "secret.txt", "note": "why",
				"scopeId": spaceID, "createdAt": "2026-12-31T00:00:00Z",
				"author": map[string]any{"kind": "user", "id": otherID, "name": "Root"},
			}}
		case http.MethodGet:
			if strings.Contains(received.path, "/instances/") {
				return reply{body: map[string]any{"items": []any{
					map[string]any{"volume": "", "path": "secret.txt", "source": "administrator rule " + firstID},
				}}}
			}

			return reply{body: map[string]any{"items": []any{
				map[string]any{
					"id": firstID, "volume": "worlds", "path": "secret.txt",
					"author": map[string]any{"kind": "user", "name": "Root"}, "createdAt": "2026-12-31T00:00:00Z",
				},
			}}}
		default:
			return reply{status: http.StatusNoContent}
		}
	})
	run := stub.session(t)

	created := run.exec("protection", "create", "--scope", spaceID, "--path", "secret.txt",
		"--volume", "worlds", "--note", "why", "-o", "json")

	if created.code != 0 {
		t.Fatalf("create exited %d: %s", created.code, created.errors)
	}

	if len(calls) != 1 || calls[0].method != http.MethodPost || calls[0].path != "/workspaces/"+spaceID+"/protected-paths" {
		t.Fatalf("create called %+v", calls)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(calls[0].body), &body); err != nil {
		t.Fatal(err)
	}

	if body["scopeId"] != spaceID || body["path"] != "secret.txt" || body["volume"] != "worlds" || body["note"] != "why" {
		t.Errorf("create body = %v", body)
	}

	if !strings.Contains(created.output, `"id": "`+firstID+`"`) {
		t.Errorf("created output = %s", created.output)
	}

	calls = nil

	if result := run.exec("protection", "list", "--scope", spaceID, "-o", "json"); result.code != 0 {
		t.Fatalf("list exited %d: %s", result.code, result.errors)
	} else if len(calls) != 1 || calls[0].query != "scopeId="+spaceID {
		t.Errorf("list called %+v", calls)
	}

	calls = nil

	if result := run.exec("protection", "effective", spaceID, "-o", "name"); result.code != 0 {
		t.Fatalf("effective exited %d: %s", result.code, result.errors)
	} else if len(calls) != 1 || !strings.HasSuffix(calls[0].path,
		"/instances/"+spaceID+"/protected-paths") {
		t.Errorf("effective called %+v", calls)
	} else if !strings.Contains(result.output, ":secret.txt") {
		t.Errorf("effective names = %q", result.output)
	}

	calls = nil

	if result := run.exec("protection", "delete", firstID); result.code != 0 {
		t.Fatalf("delete exited %d: %s", result.code, result.errors)
	} else if len(calls) != 1 || calls[0].method != http.MethodDelete ||
		calls[0].path != "/workspaces/"+spaceID+"/protected-paths/"+firstID {
		t.Errorf("delete called %+v", calls)
	}

	refused := run.exec("protection", "create", "--scope", spaceID)
	if refused.code != 2 || !strings.Contains(refused.errors, "--path is required") {
		t.Errorf("missing path = %d %s", refused.code, refused.errors)
	}
}
