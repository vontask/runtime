package command_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestDecisionsReportEachChange(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.method != http.MethodPost {
			return automatic(received)
		}

		return reply{body: map[string]any{"items": []any{
			map[string]any{"changeId": firstID, "accepted": true, "state": "published", "revision": 7},
			map[string]any{"changeId": otherID, "accepted": false, "code": "mandatory_configuration", "message": "Fixed."},
		}}}
	})

	run := stub.session(test)
	decide := []string{"loop", "decide", firstID, otherID, "--action", "publish"}
	result := run.exec(append(decide, "--reason", "Tested")...)

	if result.code != 7 || !strings.Contains(result.output, "mandatory_configuration") ||
		!strings.Contains(result.output, "published") {
		test.Errorf("exit %d: %s %s", result.code, result.output, result.errors)
	}

	if result := run.exec(decide...); result.code != 2 {
		test.Errorf("without a reason exited %d", result.code)
	}
}

func TestCredentialDecisionsNameTheirContent(test *testing.T) {
	var sent map[string]any

	stub := newFake(test, func(received call) reply {
		if received.method == http.MethodPost {
			if err := json.Unmarshal([]byte(received.body), &sent); err != nil {
				test.Error(err)
			}

			return reply{body: map[string]any{"items": []any{map[string]any{
				"changeId": firstID, "key": []string{"mail", "password"}, "accepted": true, "state": "waiting",
			}}}}
		}

		if !strings.HasSuffix(received.path, "/credentials") {
			return automatic(received)
		}

		return reply{body: map[string]any{"changeId": firstID, "digest": "abc", "items": []any{map[string]any{
			"key": []string{"mail", "password"}, "reason": "credential", "decisions": []string{"adopt", "map"},
			"hiddenUses": 0,
		}}}}
	})

	run := stub.session(test)
	result := run.exec("loop", "credentials", firstID)

	if result.code != 0 || !strings.Contains(result.output, firstID+"@abc") ||
		!strings.Contains(result.output, "mail > password") {
		test.Fatalf("exit %d: %s %s", result.code, result.output, result.errors)
	}

	decide := []string{"loop", "credential", firstID + "@abc", "--key", "mail > password", "--reason", "Tested"}

	if result := run.exec(append(decide, "--decision", "adopt")...); result.code != 0 {
		test.Fatalf("exit %d: %s", result.code, result.errors)
	}

	item := sent["items"].([]any)[0].(map[string]any)

	if item["digest"] != "abc" || len(item["key"].([]any)) != 2 || sent["action"] != "publish" {
		test.Errorf("sent %v", sent)
	}

	for name, arguments := range map[string][]string{
		"no digest":                {"loop", "credential", firstID, "--decision", "adopt", "--reason", "Tested"},
		"map without secret":       append(decide, "--decision", "map"),
		"environment of no scope":  append(decide, "--decision", "adopt", "--env", firstID),
		"no decision for a change": decide,
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%s exited %d", name, result.code)
		}
	}
}
