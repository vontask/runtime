package command_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/client"
)

func TestExportsVerifyWithTheJSONKey(test *testing.T) {
	run := &session{environment: map[string]string{
		"RUNTIME_CONFIG": filepath.Join(test.TempDir(), "config.json"),
	}}

	kept := gather(test, true)
	content, err := os.ReadFile(kept.key)

	if err != nil {
		test.Fatal(err)
	}

	public, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(content)))

	if err != nil {
		test.Fatal(err)
	}

	printed, err := json.Marshal(client.AuditKey{PublicKey: public})

	if err != nil {
		test.Fatal(err)
	}

	result := run.exec("audit", "verify-file", kept.file, "--key-file", store(test, "key.json", printed))

	if result.code != 0 {
		test.Errorf("exited %d: %s", result.code, result.errors)
	}
}

func TestWebhooksAreNamed(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.route.Operation.OperationID != "listWebhooks" {
			return automatic(received)
		}

		document, _ := contract()
		item := sample(document.Components.Schemas["Webhook"]).(map[string]any)
		item["id"], item["name"] = otherID, "deploys"

		return reply{body: map[string]any{"items": []any{item}}}
	})

	result := stub.session(test).exec("webhook", "get", "deploys")
	calls := stub.recorded()

	if result.code != 0 || !strings.HasSuffix(calls[len(calls)-1].path, "/webhooks/"+otherID) {
		test.Errorf("exited %d after %+v: %s", result.code, calls, result.errors)
	}
}
