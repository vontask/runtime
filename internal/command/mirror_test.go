package command_test

import (
	"slices"
	"strings"
	"testing"
)

// Every operation of the contract about mirrors has a command, and a credential reaches it only through its input.
func TestMirrorCommandsCoverTheContract(test *testing.T) {
	const token = "token-from-standard-input"

	stub := newFake(test, automatic)
	run := stub.session(test)
	commit := strings.Repeat("a", 40)

	for _, arguments := range [][]string{
		{"get"}, {"create", "https://git.example.com/a.git", "--token-file", "-"}, {"update", "--enabled"}, {"delete"},
		{"scan-host", "git@git.example.com:a.git"}, {"test"}, {"sync"}, {"accept", commit}, {"withheld"},
		{"recovery", "list"}, {"recovery", "plan"}, {"recovery", "get", firstID}, {"recovery", "items", firstID},
		{"recovery", "execute", firstID}, {"recovery", "resume", firstID}, {"recovery", "cancel", firstID},
	} {
		run.input = token + "\n"

		result := run.exec(append([]string{"mirror"}, arguments...)...)

		if result.code != 0 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}

		if strings.Contains(result.output+result.errors, token) {
			test.Errorf("%v printed the token", arguments)
		}

		// A time is written like every other one, and not as Go prints its own values.
		if strings.Contains(result.output, "+0000 UTC") {
			test.Errorf("%v printed a time as %s", arguments, result.output)
		}
	}

	var called []string

	for _, received := range stub.recorded() {
		operation := received.route.Operation.OperationID
		called = append(called, operation)

		if operation == "createMirror" && !strings.Contains(received.body, `"token":"`+token+`"`) {
			test.Errorf("sent %s", received.body)
		}
	}

	document, _ := contract()

	for path, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			if slices.Contains(operation.Tags, "mirrors") && !slices.Contains(called, operation.OperationID) {
				test.Errorf("no command calls %s %s", method, path)
			}
		}
	}

	if result := run.exec("mirror", "create", "https://git.example.com/a.git"); result.code == 0 {
		test.Error("a mirror without a credential was created")
	}
}
