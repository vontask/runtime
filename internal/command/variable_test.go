package command_test

import (
	"net/http"
	"strings"
	"testing"
)

// converting is a server whose scope defines two variables that refer to one secret.
func converting(test *testing.T, blockers []any) *fake {
	secret := map[string]any{"id": otherID, "name": "database-password", "version": 2}

	entry := func(id, name string) map[string]any {
		return map[string]any{
			"id": id, "kind": "variable", "path": name, "scopeId": otherID, "deleted": false, "mandatory": false,
			"include": []any{}, "exclude": []any{}, "revision": 1, "variable": map[string]any{"secret": secret},
		}
	}

	regional := entry(spaceID, "password")

	regional["environmentId"] = firstID

	return newFake(test, func(received call) reply {
		switch received.route.Operation.OperationID {
		case "listEntries", "listSecretVariables":
			return reply{body: map[string]any{"items": []any{entry(firstID, "password"), regional}}}
		case "previewVariableConversion":
			body := map[string]any{
				"to": "plaintext", "baseRevision": 4, "violations": []any{}, "items": []any{map[string]any{
					"entryId": firstID, "name": "password", "scopeId": otherID, "mandatory": false, "secret": secret,
					"applicationCount": 1, "blockers": blockers, "applications": []any{map[string]any{
						"applicationId": otherID, "applicationPath": "bukkit/lobby", "environmentId": firstID,
						"inherited": true, "files": []any{}, "workload": true,
					}},
				}},
			}

			if strings.Contains(received.body, `"to":"secret"`) {
				body["to"] = "secret"
			} else if len(blockers) == 0 {
				body["confirmation"] = "issued"
			}

			return reply{body: body}
		case "convertVariables":
			return reply{status: http.StatusCreated, body: map[string]any{
				"to": "secret", "draftId": otherID, "items": []any{map[string]any{
					"entryId": firstID, "name": "password", "scopeId": otherID, "secret": secret,
					"history": map[string]any{
						"revisionNumbers": []int{3}, "revisionCount": 1, "draftCount": 0, "releaseCount": 6,
					},
				}},
			}}
		default:
			return automatic(received)
		}
	})
}

func (stub *fake) converted() []call {
	var found []call

	for _, item := range stub.recorded() {
		if item.route.Operation.OperationID == "convertVariables" {
			found = append(found, item)
		}
	}

	return found
}

func TestExposureNeedsConfirmation(test *testing.T) {
	stub := converting(test, []any{})

	run := stub.session(test)

	result := run.exec("variable", "expose", "password", "--scope", otherID)

	if result.code != 2 || !strings.Contains(result.errors, "--yes") ||
		!strings.Contains(result.errors, "bukkit/lobby") || !strings.Contains(result.errors, "permanently") {
		test.Fatalf("an unconfirmed exposure returned %d: %s", result.code, result.errors)
	}

	if result := run.exec("variable", "expose", "password", "--scope", otherID, "--preview"); result.code != 0 {
		test.Fatalf("a preview returned %d: %s", result.code, result.errors)
	}

	if calls := stub.converted(); len(calls) != 0 {
		test.Fatalf("%d conversions were sent without confirmation", len(calls))
	}

	if result := run.exec("variable", "expose", "password", "--scope", otherID, "--yes"); result.code != 0 {
		test.Fatalf("a confirmed exposure returned %d: %s", result.code, result.errors)
	}

	calls := stub.converted()

	if len(calls) != 1 || !strings.Contains(calls[0].body, `"confirmation":"issued"`) ||
		!strings.Contains(calls[0].body, `["`+firstID+`"]`) {
		test.Fatalf("unexpected conversions: %+v", calls)
	}

	if result := run.exec("variable", "expose", "--secret", otherID, "--yes"); result.code != 0 {
		test.Fatalf("exposing a secret returned %d: %s", result.code, result.errors)
	}

	if body := stub.converted()[1].body; !strings.Contains(body, firstID) || !strings.Contains(body, spaceID) {
		test.Errorf("the variables of the secret are not all named in %s", body)
	}
}

func TestBlockedConversionChangesNothing(test *testing.T) {
	blocker := map[string]any{"code": "secret_in_setting", "message": "A setting refers to this variable."}

	stub := converting(test, []any{blocker})

	result := stub.session(test).exec("variable", "expose", firstID, "--yes")

	if result.code != 6 || !strings.Contains(result.errors, "A setting refers to this variable.") {
		test.Errorf("a blocked conversion returned %d: %s", result.code, result.errors)
	}

	if calls := stub.converted(); len(calls) != 0 {
		test.Errorf("%d blocked conversions were sent", len(calls))
	}
}

func TestProtectionNamesWhatKeepsTheValue(test *testing.T) {
	stub := converting(test, []any{})

	run := stub.session(test)

	result := run.exec("variable", "protect", "password", "--scope", otherID, "--env", firstID)

	if result.code != 0 || !strings.Contains(result.errors, "Rotate these credentials") ||
		!strings.Contains(result.output, "RELEASES") {
		test.Fatalf("protecting returned %d: %s%s", result.code, result.output, result.errors)
	}

	if body := stub.converted()[0].body; !strings.Contains(body, spaceID) || strings.Contains(body, firstID) {
		test.Errorf("the environment's own definition was not chosen: %s", body)
	}

	for _, arguments := range [][]string{
		{"variable", "protect"}, {"variable", "protect", "password"}, {"variable", "protect", firstID, "--yes"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v returned %d", arguments, result.code)
		}
	}

	if result := run.exec("variable", "protect", "missing", "--scope", otherID); result.code != 5 {
		test.Errorf("a missing variable returned %d: %s", result.code, result.errors)
	}
}
