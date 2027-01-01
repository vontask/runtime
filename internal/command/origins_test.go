package command_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestImportSourceIsNamedByItsProfile(test *testing.T) {
	const reference = "workspace:" + firstID

	const pointer = "outs:\n- md5: " + plainDigest + "\n  size: 5\n  hash: md5\n  path: a.bin\n"

	directory := repository(test, map[string]string{".dvc/config": "", "a.bin.dvc": pointer})

	var sent sentImport

	stub := newFake(test, func(received call) reply {
		if strings.HasSuffix(received.path, "/import-sources") {
			return reply{body: map[string]any{"items": []any{
				// The operator's profile of the same name must not be mistaken for that of the workspace.
				map[string]any{"reference": "dvc", "name": "dvc", "origin": "installation"},
				map[string]any{"reference": reference, "name": "dvc", "origin": "workspace"},
			}}}
		}

		if strings.HasSuffix(received.path, "/asset-imports") {
			if err := json.Unmarshal([]byte(received.body), &sent); err != nil {
				test.Error(err)
			}
		}

		return automatic(received)
	})
	run := stub.session(test)

	for given, want := range map[string]string{"dvc": "dvc", "workspace:dvc": reference, reference: reference} {
		sent = sentImport{}

		result := run.exec("asset", "import", directory, "--profile", given, "--scope", firstID, "--dry-run")

		if result.code != 0 || sent.Profile != want {
			test.Errorf("%s was sent as %q with code %d: %s", given, sent.Profile, result.code, result.errors)
		}
	}

	result := run.exec("asset", "import", directory, "--profile", "workspace:absent", "--scope", firstID, "--dry-run")

	if result.code != 2 || !strings.Contains(result.errors, "no import profile of that name") {
		test.Errorf("an unknown profile exited %d: %s", result.code, result.errors)
	}
}
