package command_test

import (
	"strings"
	"testing"
)

func TestGenericCallsFollowTheContract(test *testing.T) {
	status := 200
	stub := newFake(test, func(received call) reply {
		if status != 200 {
			return refusal(status, "unavailable", "Try later.")
		}

		return reply{body: map[string]any{"items": []any{scope(firstID, "a", "a")}}}
	})
	run := stub.session(test)

	if result := run.exec("api", "list", "--search", "release hold", "-o", "name"); !strings.HasPrefix(
		result.output, "releaseHold\n") {
		test.Fatalf("search: %q %q", result.output, result.errors)
	}

	if result := run.exec("api", "describe", "createHold"); !strings.Contains(result.output, `"hold.applied"`) {
		test.Fatalf("description: %q %q", result.output, result.errors)
	}

	if result := run.exec("api", "call", "listScopes", "--param", "limit=5"); result.code != 0 ||
		!strings.Contains(result.output, firstID) {
		test.Fatalf("call: %q %q", result.output, result.errors)
	}

	if last := stub.recorded()[0]; last.path != "/workspaces/"+spaceID+"/scopes" || !strings.Contains(last.query, "limit=5") {
		test.Fatalf("request: %s?%s", last.path, last.query)
	}

	for _, arguments := range [][]string{
		{"api", "call", "revealVersion"}, {"api", "call", "createToken"}, {"api", "call", "listScopes", "--param", "no"},
		{"api", "call", "listScopes", "--param", "url=x"}, {"api", "call", "createScope"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}

	if result := run.exec("api", "call", "missing"); result.code != 5 {
		test.Errorf("an unknown operation exited %d", result.code)
	}

	// Nobody knows whether the server acted, so a replacement is not sent again as the dedicated commands do.
	before := len(stub.recorded())
	status = 503
	run.input = `{"limit":5}`

	result := run.exec("api", "call", "updateQuota", "--param", "quotaId="+otherID, "-f", "-")

	if sent := len(stub.recorded()) - before; sent != 1 || result.code != 9 {
		test.Errorf("a change was sent %d times and exited %d: %s", sent, result.code, result.errors)
	}
}
