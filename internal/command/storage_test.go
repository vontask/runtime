package command_test

import (
	"strings"
	"testing"
)

func TestStorageCheckExplainsFailuresAndPrintsTheRule(test *testing.T) {
	outcome := "failed"
	stub := newFake(test, func(call) reply {
		return reply{status: 200, body: map[string]any{"items": []any{map[string]any{
			"profile": "files", "purpose": "assets", "passed": outcome != "failed", "directUploads": false,
			"unknownObjects": 3,
			"steps": []any{map[string]any{
				"name": "delete", "outcome": outcome, "code": "forbidden",
				"message": "The key lacks the permission s3:DeleteObject.",
			}},
			"corsRule": map[string]any{
				"allowedOrigins": []any{"https://runtime.example"}, "allowedMethods": []any{"PUT"},
				"allowedHeaders": []any{"x-amz-checksum-sha256"}, "maxAgeSeconds": 3600,
			},
		}}}}
	})
	run := stub.session(test)
	result := run.exec("storage", "check", "files")

	if result.code != 7 || !strings.Contains(result.errors, "3 objects") {
		test.Errorf("exited %d: %s", result.code, result.errors)
	}

	for _, text := range []string{"s3:DeleteObject", `"CORSRules"`, `"https://runtime.example"`, `"MaxAgeSeconds": 3600`} {
		if !strings.Contains(result.output, text) {
			test.Errorf("the output lacks %s:\n%s", text, result.output)
		}
	}

	if result := run.exec("storage", "check", "-o", "json"); result.code != 7 || strings.Contains(result.output, "CORSRules") {
		test.Errorf("exited %d: %s", result.code, result.output)
	}

	// An ability that only direct uploads need does not make the check fail.
	outcome = "unsupported"

	if result := run.exec("storage", "check"); result.code != 0 {
		test.Errorf("exited %d: %s", result.code, result.errors)
	}

	if result := run.exec("storage", "check", "one", "two"); result.code != 2 {
		test.Errorf("two profiles exited %d", result.code)
	}
}
