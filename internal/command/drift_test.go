package command_test

import (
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
