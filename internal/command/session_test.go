package command_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const outputEvent = "id: 7\nevent: output\ndata: {\"lines\":[" +
	"{\"at\":\"2026-12-31T00:00:00Z\",\"position\":3,\"stream\":\"stdout\",\"text\":\"\\u001b[31mred\\u001b[0m\\u0007\",\"dropped\":0}," +
	"{\"at\":\"2026-12-31T00:00:00Z\",\"position\":5,\"stream\":\"stdout\",\"text\":\"\",\"dropped\":12}" +
	"],\"next\":7,\"earlier\":false,\"lost\":false}\n\n"

func TestConsoleContinuesAfterInterruption(test *testing.T) {
	answers := []string{
		": still open\n\n" + outputEvent,
		"event: end\ndata: {\"code\":\"server_stopping\",\"message\":\"Stopping.\"}\n\n",
		outputEvent + "event: end\ndata: {\"code\":\"forbidden\",\"message\":\"No longer allowed.\"}\n\n",
	}

	var opened int

	stub := newFake(test, func(call) reply {
		opened++

		return reply{headers: map[string]string{"Content-Type": "text/event-stream"}, raw: answers[opened-1]}
	})

	result := stub.session(test).exec("console", "follow", firstID, "--tail", "10")

	if result.code != 4 || !strings.Contains(result.errors, "No longer allowed.") {
		test.Errorf("follow: %d %s", result.code, result.errors)
	}

	if result.output != strings.Repeat("red \n[12 lines were counted but not recorded]\n", 2) {
		test.Errorf("output: %q", result.output)
	}

	calls := stub.recorded()

	if len(calls) != 3 || calls[0].header.Get("Last-Event-ID") != "" || calls[1].header.Get("Last-Event-ID") != "7" ||
		calls[2].header.Get("Last-Event-ID") != "7" {
		test.Errorf("positions: %d calls", len(calls))
	}
}

func TestConsoleGivesUpReconnecting(test *testing.T) {
	stub := newFake(test, func(call) reply {
		return reply{headers: map[string]string{"Content-Type": "text/event-stream"}, raw: ": still open\n\n"}
	})

	result := stub.session(test).exec("console", "follow", firstID)

	if result.code != 9 || len(stub.recorded()) != 6 {
		test.Errorf("follow: %d after %d calls", result.code, len(stub.recorded()))
	}
}

func TestFileFetchSendsTheAddressAndDestination(test *testing.T) {
	stub := newFake(test, func(received call) reply {
		if received.route.Operation.OperationID == "startFileJob" {
			return reply{status: http.StatusAccepted, body: fileJob("succeeded")}
		}

		return automatic(received)
	})
	digest := strings.Repeat("a", 64)
	result := stub.session(test).exec(
		"file", "fetch", firstID, "https://example.com/file.jar", "plugins/file.jar",
		"--replace", "--managed", "--digest", digest,
	)

	if result.code != 0 {
		test.Fatalf("fetch: %d %s", result.code, result.errors)
	}

	var sent call

	for _, received := range stub.recorded() {
		if received.route.Operation.OperationID == "startFileJob" {
			sent = received
		}
	}

	if sent.method != http.MethodPost || sent.route.Operation.OperationID != "startFileJob" {
		test.Fatalf("fetch request was not sent: %+v", stub.recorded())
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(sent.body), &body); err != nil {
		test.Fatal(err)
	}

	if body["action"] != "fetch" || body["url"] != "https://example.com/file.jar" ||
		body["path"] != "plugins/file.jar" || body["replace"] != true || body["managed"] != true || body["digest"] != digest {
		test.Errorf("fetch body = %v", body)
	}
}

func TestFilesTravelWholeToOldAgents(test *testing.T) {
	directory := test.TempDir()
	content := strings.Repeat("payload", 1000)
	source := filepath.Join(directory, "source.bin")

	if err := os.WriteFile(source, []byte(content), 0o600); err != nil {
		test.Fatal(err)
	}

	var failing bool

	stub := newFake(test, func(received call) reply {
		if failing {
			return refusal(http.StatusServiceUnavailable, "session_lost", "The connection was lost.")
		}

		if received.route.Operation.OperationID == "beginFileTransfer" {
			return refusal(http.StatusConflict, "transfer_unsupported", "The agent cannot take part.")
		}

		if received.method == http.MethodGet {
			return reply{raw: content}
		}

		return automatic(received)
	})

	run := stub.session(test)

	if result := run.exec("file", "upload", firstID, source, "a/b.bin"); result.code != 0 {
		test.Fatalf("upload: %d %s", result.code, result.errors)
	}

	sent := stub.recorded()[1]
	digest := sha256.Sum256([]byte(content))
	query, _ := url.ParseQuery(sent.query)

	if sent.body != content || query.Get("digest") != hex.EncodeToString(digest[:]) || query.Get("path") != "a/b.bin" {
		test.Errorf("upload sent %d bytes with %s", len(sent.body), sent.query)
	}

	target := filepath.Join(directory, "target.bin")

	if result := run.exec("file", "download", firstID, "a/b.bin", "-f", target); result.code != 0 {
		test.Fatalf("download: %d %s", result.code, result.errors)
	}

	if saved, _ := os.ReadFile(target); string(saved) != content {
		test.Errorf("saved %d bytes", len(saved))
	}

	if result := run.exec("file", "download", firstID, "a/b.bin", "-f", target); result.code != 2 {
		test.Errorf("an existing file was replaced: %d", result.code)
	}

	failing, stub.calls = true, nil

	for _, arguments := range [][]string{
		{"file", "upload", firstID, source, "a/b.bin"}, {"file", "write", firstID, "a.txt", "-f", source},
		{"file", "delete", firstID, "a.txt"}, {"console", "send", firstID, "stop"},
	} {
		if result := run.exec(arguments...); result.code != 9 {
			test.Errorf("%v: %d", arguments, result.code)
		}
	}

	keys := map[string]bool{}
	others := 0

	for _, sent := range stub.recorded() {
		if sent.route.Operation.OperationID == "startFileJob" {
			keys[sent.header.Get("Idempotency-Key")] = true
		} else {
			others++
		}
	}

	// Only a job may be sent again, because its key keeps it from starting twice.
	if others != 3 || len(keys) != 1 || keys[""] {
		test.Errorf("%d other changes were sent, and jobs with the keys %v", others, keys)
	}
}
