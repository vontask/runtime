package command_test

import (
	"net/http"
	"strings"
	"testing"
)

func discovery(id string, extractable bool) map[string]any {
	return map[string]any{
		"id": id, "kind": "name", "confidence": "likely", "path": "config.yml", "key": []any{"db", "password"}, "line": 4,
		"extractable": extractable, "whole": false,
	}
}

func refusing(findings ...any) reply {
	return reply{status: http.StatusUnprocessableEntity, body: map[string]any{"error": map[string]any{
		"code": "credentials_detected", "message": "This content seems to hold credentials.",
		"details": map[string]any{"findings": findings}, "requestId": "r",
	}}}
}

func TestCredentialDecisionsReachTheServer(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.route.Operation.OperationID == "putChange" && !strings.Contains(received.body, `"credentials"`) {
			return refusing(discovery("aa11", true), discovery("bb22", false))
		}

		return automatic(received)
	})
	run := stub.session(test)
	assign := []string{"draft", "set", "variable", firstID, firstID, "db.password", "--value", "public"}
	refused := run.exec(assign...)

	if refused.code != 2 || !strings.Contains(refused.errors, "CAN EXTRACT") ||
		!strings.Contains(refused.errors, "aa11") || !strings.Contains(refused.errors, "db > password") {
		test.Fatalf("the refusal exited %d: %s", refused.code, refused.errors)
	}

	if result := run.exec(append(assign, "-o", "json")...); !strings.Contains(result.errors, `"findings":[{`) {
		test.Errorf("JSON lists no findings: %s", result.errors)
	}

	decided := run.exec(append(assign, "--credentials", "extract", "--credential", "bb22=allow")...)
	calls := stub.recorded()
	sent := calls[len(calls)-1].body

	if decided.code != 0 || !strings.Contains(sent, `"all":"extract"`) ||
		!strings.Contains(sent, `{"action":"allow","id":"bb22"}`) {
		test.Fatalf("exit %d with %s: %s", decided.code, sent, decided.errors)
	}

	for _, flags := range [][]string{{"--credentials", "ignore"}, {"--credential", "bb22"}, {"--credential", "=allow"}} {
		if result := run.exec(append(assign, flags...)...); result.code != 2 {
			test.Errorf("%v exited %d", flags, result.code)
		}
	}
}

func TestCredentialCommandsMatchContract(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)

	for _, arguments := range [][]string{
		{"draft", "credentials", firstID, firstID}, {"draft", "credentials", firstID, firstID, "--credentials", "allow"},
		{"asset", "allow", firstID, "1", "--all"}, {"asset", "allow", firstID, "1", "--finding", "aa11"},
	} {
		if result := run.exec(arguments...); result.code != 0 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}

	for _, arguments := range [][]string{
		{"asset", "allow", firstID, "1"}, {"asset", "allow", firstID, "1", "--all", "--finding", "aa11"},
		{"asset", "allow", firstID, "zero", "--all"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}
}

func TestHeldVersionsListTheirFindings(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.route.Operation.OperationID != "listAssetVersions" {
			return automatic(received)
		}

		held := version([]byte("content"))
		held["examination"], held["findings"], held["partial"] = "held", []any{discovery("aa11", false)}, true

		return reply{body: map[string]any{"items": []any{held}}}
	})
	result := stub.session(test).exec("asset", "findings", firstID, "1")

	if result.code != 0 || !strings.Contains(result.output, "aa11") || !strings.Contains(result.errors, "could not") {
		test.Errorf("exit %d: %s%s", result.code, result.output, result.errors)
	}
}
