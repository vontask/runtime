package command_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/ledger"
)

// evidence holds an export of three records with the key and checkpoint that verify it.
type evidence struct {
	file, key, checkpoint string

	head ledger.Checkpoint
}

func store(test *testing.T, name string, content []byte) string {
	test.Helper()

	path := filepath.Join(test.TempDir(), name)

	if err := os.WriteFile(path, content, 0o600); err != nil {
		test.Fatal(err)
	}

	return path
}

func gather(test *testing.T, complete bool) evidence {
	test.Helper()

	signer, err := ledger.NewSigner(make([]byte, 32))

	if err != nil {
		test.Fatal(err)
	}

	var output bytes.Buffer

	header := ledger.Header{Chain: spaceID, ID: firstID, At: time.Now(), Complete: complete, Through: 3}

	if complete {
		header.Previous = &ledger.Hash{}
	}

	writer, err := ledger.NewWriter(&output, signer, header, nil)

	if err != nil {
		test.Fatal(err)
	}

	link := ledger.Link{}

	for range 3 {
		content := ledger.Encode(map[string]any{"action": "grant.created"})
		link = link.Extend(content)

		if err := writer.Append(link, content); err != nil {
			test.Fatal(err)
		}
	}

	head := signer.Sign(ledger.PurposeHead, spaceID, link, time.Now())
	end := &head

	if !complete {
		end = nil
	}

	if err := writer.Close(end); err != nil {
		test.Fatal(err)
	}

	saved, _ := json.Marshal(head)
	key := base64.StdEncoding.EncodeToString(signer.Key().Bytes())

	return evidence{
		file: store(test, "audit.ndjson", output.Bytes()), key: store(test, "key", []byte(key+"\n")),
		checkpoint: store(test, "checkpoint.json", saved), head: head,
	}
}

func TestExportsVerifyWithoutAServer(test *testing.T) {
	run := &session{environment: map[string]string{
		"RUNTIME_CONFIG": filepath.Join(test.TempDir(), "config.json"),
	}}

	whole, partial := gather(test, true), gather(test, false)
	result := run.exec("audit", "verify-file", whole.file, "--key-file", whole.key, "--checkpoint", whole.checkpoint)

	if result.code != 0 || !strings.Contains(result.output, "true") {
		test.Errorf("a valid export exited %d: %s %s", result.code, result.output, result.errors)
	}

	result = run.exec("audit", "verify-file", partial.file, "--key-file", partial.key, "-o", "name")

	if result.code != 0 || !strings.Contains(result.errors, "may leave others out") {
		test.Errorf("a filtered export exited %d: %s", result.code, result.errors)
	}

	result = run.exec(
		"audit", "verify-file", partial.file, "--key-file", partial.key, "--checkpoint", partial.checkpoint,
	)

	if result.code != 2 {
		test.Errorf("a filtered export was compared with a checkpoint: %d", result.code)
	}

	content, err := os.ReadFile(whole.file)

	if err != nil {
		test.Fatal(err)
	}

	altered := store(test, "altered", bytes.Replace(content, []byte("grant.created"), []byte("grant.deleted"), 1))
	result = run.exec("audit", "verify-file", altered, "--key-file", whole.key, "-o", "json")

	if result.code != 7 || !strings.Contains(result.errors, `"problem":"record_altered"`) ||
		!strings.Contains(result.errors, "Sequence 1") {
		test.Errorf("an altered export exited %d: %s", result.code, result.errors)
	}

	for _, arguments := range [][]string{
		{"audit", "verify-file", whole.file},
		{"audit", "verify-file", whole.file, "--key-file", whole.checkpoint},
		{"audit", "verify-file", whole.key, "--key-file", whole.key},
		{"audit", "verify-file", whole.file, "--key-file", whole.key, "--checkpoint", whole.key},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}
}

func TestExportsAreSavedWholeOrNotAtAll(test *testing.T) {
	body := strings.Repeat("line\n", 100_000)
	cut := false

	stub := newFake(test, func(call) reply {
		if cut {
			return reply{raw: body, headers: map[string]string{"Content-Length": "999999"}}
		}

		return reply{raw: body}
	})

	run := stub.session(test)
	path := filepath.Join(test.TempDir(), "audit.ndjson")

	if result := run.exec("audit", "export", "--file", path); result.code != 0 {
		test.Fatalf("exited %d: %s", result.code, result.errors)
	}

	if content, err := os.ReadFile(path); err != nil || string(content) != body {
		test.Errorf("the file has %d bytes, %v", len(content), err)
	}

	// An existing file stops the command before the server records an export.
	before := len(stub.recorded())

	if result := run.exec("audit", "export", "--file", path); result.code != 2 || len(stub.recorded()) != before {
		test.Errorf("an existing file was replaced: %d", result.code)
	}

	cut = true
	path += ".cut"

	if result := run.exec("audit", "export", "--file", path); result.code == 0 {
		test.Error("a cut response passed")
	}

	if _, err := os.Stat(path); err == nil {
		test.Error("a partial file was kept")
	}
}

func TestContractIsPrinted(test *testing.T) {
	const body = "openapi: 3.0.3\n"

	stub := newFake(test, func(received call) reply {
		if received.header.Get("Authorization") != "" {
			test.Error("a public operation got the credential")
		}

		return reply{raw: body, headers: map[string]string{"Content-Type": "application/yaml"}}
	})

	if result := stub.session(test).exec("contract"); result.code != 0 || result.output != body {
		test.Errorf("exited %d with %q: %s", result.code, result.output, result.errors)
	}
}

func TestVerificationReportsTheProblem(test *testing.T) {
	answer := map[string]any{"valid": true, "intact": true, "unproven": 0, "checked": 3, "pending": 0}

	stub := newFake(test, func(call) reply { return reply{body: answer} })
	run := stub.session(test)
	kept := gather(test, true)

	if result := run.exec("audit", "verify", "--checkpoint", kept.checkpoint); result.code != 0 {
		test.Fatalf("exited %d: %s", result.code, result.errors)
	}

	if calls := stub.recorded(); !strings.Contains(calls[0].query, "hash="+kept.head.Hash.String()) ||
		!strings.Contains(calls[0].query, "sequence=3") {
		test.Errorf("the checkpoint was not sent: %s", calls[0].query)
	}

	if result := run.exec("audit", "verify", "--installation", "--checkpoint", kept.checkpoint); result.code != 2 {
		test.Errorf("a checkpoint of another chain exited %d", result.code)
	}

	answer = map[string]any{
		"valid": false, "intact": false, "unproven": 0, "checked": 1, "pending": 0,
		"problem": map[string]any{"code": "record_missing", "sequence": 2, "message": "A sealed record was deleted."},
	}

	for _, arguments := range [][]string{{"audit", "verify"}, {"audit", "verify", "--installation"}} {
		result := run.exec(arguments...)

		if result.code != 7 || !strings.Contains(result.errors, "Sequence 2") {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}
}

// A restarted log verifies, but nobody should read that as an unbroken one.
func TestAcceptedBreaksStayVisible(test *testing.T) {
	stub := newFake(test, func(call) reply {
		return reply{body: map[string]any{
			"valid": true, "intact": false, "unproven": 2, "checked": 3, "pending": 0,
			"breaks": []any{map[string]any{
				"segment": 2, "cause": "review", "code": "record_altered", "sequence": 9, "actor": "Ada",
				"reason": "Disk failure", "at": "2026-12-31T00:00:00Z", "strays": 0,
			}},
		}}
	})

	result := stub.session(test).exec("audit", "verify")

	for _, text := range []string{"record_altered", "sequence 9", "Ada", "Disk failure"} {
		if !strings.Contains(result.errors, text) {
			test.Errorf("%q is missing: %s", text, result.errors)
		}
	}

	if result.code != 0 || !strings.Contains(result.output, "INTACT") {
		test.Errorf("exited %d: %s", result.code, result.output)
	}
}

func TestDestinationCredentialsStayHidden(test *testing.T) {
	stub := newFake(test, func(call) reply {
		return reply{status: http.StatusConflict, body: map[string]any{
			"error": map[string]any{"code": "refused", "message": "It was canary-credential.", "requestId": "r"},
		}}
	})

	run := stub.session(test)

	run.input = "canary-credential\n"

	result := run.exec("audit", "destination", "create", "siem", "--url", "https://a.example/", "--credential-file", "-", "-v")

	if calls := stub.recorded(); len(calls) != 1 || !strings.Contains(calls[0].body, `"credential":"canary-credential"`) {
		test.Fatalf("got %+v", calls)
	}

	if result.code == 0 || strings.Contains(result.errors+result.output, "canary-credential") {
		test.Errorf("exited %d: %s%s", result.code, result.output, result.errors)
	}
}

func TestSecretReleaseReportsWhatIsLeft(test *testing.T) {
	type object = map[string]any

	document, _ := contract()
	full := object{
		"applicationId": firstID, "environmentId": firstID, "release": sample(document.Components.Schemas["Release"]),
	}
	pinned := object{"applicationId": otherID, "environmentId": firstID, "code": "version_pinned", "message": "Pinned."}

	stub := newFake(test, func(received call) reply {
		if received.method == http.MethodGet {
			return automatic(received)
		}

		if strings.Contains(received.query, "cursor=next") {
			return reply{body: object{"items": []any{pinned}}}
		}

		return reply{body: object{"items": []any{full}, "nextCursor": "next"}}
	})

	result := stub.session(test).exec("secret", "release", firstID)

	if result.code != 7 || !strings.Contains(result.output, "version_pinned") ||
		!strings.Contains(result.errors, "1 applications") {
		test.Errorf("exited %d: %s%s", result.code, result.output, result.errors)
	}
}

func TestAuditHealthSetsTheExitCode(test *testing.T) {
	healthy := true

	stub := newFake(test, func(call) reply {
		return reply{status: http.StatusOK, body: map[string]any{
			"healthy": healthy, "pendingRecords": 0, "sealingLagSeconds": 0, "brokenChains": 0,
			"verificationFailures": 0, "lostRefusals": 0, "failingDestinations": 0,
		}}
	})

	run := stub.session(test)

	if result := run.exec("audit", "health"); result.code != 0 {
		test.Errorf("a healthy server exited %d: %s", result.code, result.errors)
	}

	healthy = false

	if result := run.exec("audit", "health"); result.code != 7 {
		test.Errorf("an unhealthy server exited %d", result.code)
	}
}

func TestAuditFlagsAreChecked(test *testing.T) {
	stub := newFake(test, automatic)
	run := stub.session(test)

	for _, arguments := range [][]string{
		{"audit", "list", "--installation", "--scope", firstID},
		{"audit", "list", "--from", "yesterday"},
		{"audit", "export", "--principal", "ada"},
		{"audit", "retention", "set", "long"},
		{"audit", "restart", "--reason", "Disk"},
		{"audit", "destination", "create", "siem"},
		{"audit", "destination", "update", firstID},
		{"master-key", "activate", "abcdef"},
	} {
		if result := run.exec(arguments...); result.code != 2 {
			test.Errorf("%v exited %d: %s", arguments, result.code, result.errors)
		}
	}

	if calls := stub.recorded(); len(calls) != 0 {
		test.Errorf("%d requests were sent", len(calls))
	}
}
