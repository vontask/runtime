package command_test

import (
	"strings"
	"testing"
)

func TestInstanceUsageFollowResumesFromTheLastMeasurement(test *testing.T) {
	first := "2026-12-31T00:00:00Z"
	second := "2026-12-31T00:01:00Z"

	answers := []string{
		"id: " + first + "\nevent: usage\ndata: {\"fresh\":true,\"unknown\":[\"disk\",\"network\"]," +
			"\"cpuMillis\":120,\"memoryBytes\":2048,\"source\":\"docker\",\"measuredAt\":\"" + first + "\"}\n\n",
		"id: " + second + "\nevent: usage\ndata: {\"fresh\":true,\"unknown\":[],\"cpuMillis\":240," +
			"\"source\":\"docker\",\"measuredAt\":\"" + second + "\"}\n\n" +
			"event: end\ndata: {\"code\":\"forbidden\",\"message\":\"No longer allowed.\"}\n\n",
	}

	var opened int

	stub := newFake(test, func(received call) reply {
		if received.route.Operation.OperationID != "streamInstanceUsage" {
			return automatic(received)
		}

		opened++

		return reply{headers: map[string]string{"Content-Type": "text/event-stream"}, raw: answers[opened-1]}
	})

	result := stub.session(test).exec("instance", "usage", firstID, "--follow", "-o", "json")

	if result.code != 4 || !strings.Contains(result.errors, "No longer allowed.") {
		test.Errorf("follow: %d %s", result.code, result.errors)
	}

	if !strings.Contains(result.output, "\"cpuMillis\":120") || !strings.Contains(result.output, "\"cpuMillis\":240") {
		test.Errorf("output: %q", result.output)
	}

	calls := stub.recorded()
	streams := 0

	for _, received := range calls {
		if received.route.Operation.OperationID != "streamInstanceUsage" {
			continue
		}

		if streams == 0 && received.header.Get("Last-Event-ID") != "" {
			test.Errorf("first call sent a position: %q", received.header.Get("Last-Event-ID"))
		}

		if streams == 1 && received.header.Get("Last-Event-ID") != first {
			test.Errorf("resume position: %q", received.header.Get("Last-Event-ID"))
		}

		streams++
	}

	if streams != 2 {
		test.Errorf("stream calls: %d", streams)
	}
}
