package command_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Both treatments share one order, because the last rule that matches decides.
func TestDetectionPolicyFlags(test *testing.T) {
	var sent string

	stub := newFake(test, func(received call) reply {
		sent = received.body

		return automatic(received)
	})

	result := stub.session(test).exec("policy", "create", "--kind", "detection", "--scope", firstID, "--intake", "warn",
		"--secret", "**:**.pin=Codes", "--ordinary", "a.yml:pin=A count", "--secret", "b.txt=Whole file")

	const want = `"detection":{"intake":"warn","rules":[` +
		`{"key":["**","pin"],"pattern":"**","reason":"Codes","treatment":"secret"},` +
		`{"key":["pin"],"pattern":"a.yml","reason":"A count","treatment":"ordinary"},` +
		`{"pattern":"b.txt","reason":"Whole file","treatment":"secret"}]}`

	if result.code != 0 || !strings.Contains(sent, want) {
		test.Fatalf("sent %s: %+v", sent, result)
	}
}

// The server fills in defaults, so the client sends only what was chosen and keeps what it read.
func TestLoopPolicyFlags(test *testing.T) {
	file := filepath.Join(test.TempDir(), "loop.yaml")

	if err := os.WriteFile(file, []byte("mode: observe\nchurn: {changes: 9, windowMinutes: 10, quietMinutes: 5}\n"), 0o600); err != nil {
		test.Fatal(err)
	}

	const stored = `{"mode":"direct","drift":"tolerate","toleranceMinutes":30,"followUp":"restore","apply":"live",` +
		`"noncompliance":{"action":"escalate","afterMinutes":5},"discovery":{"rules":[{"pattern":"plugins/**"}]}}`

	create := []string{"policy", "create", "--kind", "loop", "--scope", firstID}
	update := []string{"policy", "update", firstID}

	for _, tested := range []struct {
		command []string
		want    string
	}{
		{create, `{}`},
		{append(create, "--loop", file, "--mode", "proposal", "--churn-quiet", "20"),
			`{"churn":{"changes":9,"quietMinutes":20,"windowMinutes":10},"mode":"proposal"}`},
		{append(create, "--tolerance", "15", "--follow-up", "escalate", "--volatile", "a:b/*.yml:players.*=Counts players",
			"--loss-files", "3", "--discover", "{plugins,config}/**", "--discover", "!**/*.log", "--discover-content", "--discover-adopt", "--representation", "file"),
			`{"discovery":{"rules":[{"adopt":true,"content":true,"pattern":"{plugins,config}/**"},{"exclude":true,"pattern":"**/*.log"}]},"followUp":"escalate",` +
				`"loss":{"files":3,"percent":50},"representation":"file","toleranceMinutes":15,` +
				`"volatile":[{"key":["players","*"],"path":"a:b/*.yml","reason":"Counts players"}]}`},
		{append(update, "--mode", "authoritative", "--tolerance", "0", "--noncompliance", "continue", "--discover", ""),
			`{"apply":"live","discovery":{"rules":[]},"mode":"authoritative","noncompliance":{"action":"continue"}}`},
		{append(update, "--mandatory"), stored},
	} {
		var sent struct {
			Settings struct {
				Approvals       int  `json:"approvals"`
				SeparateAuthors bool `json:"separateAuthors"`
				Loop            any  `json:"loop"`
			} `json:"settings"`
		}

		stub := newFake(test, func(received call) reply {
			if received.method == http.MethodGet {
				return reply{status: http.StatusOK, raw: `{"id":"` + firstID + `","kind":"loop","scopeId":"` + firstID +
					`","version":4,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z",` +
					`"author":{"kind":"user","name":"Ada"},"settings":{"approvals":0,"mandatory":false,"separateAuthors":false,` +
					`"separatePublisher":false,"loop":` + stored + `}}`}
			}

			if err := json.Unmarshal([]byte(received.body), &sent); err != nil {
				test.Fatal(err)
			}

			return automatic(received)
		})

		if result := stub.session(test).exec(tested.command...); result.code != 0 {
			test.Fatalf("%v: %+v", tested.command, result)
		}

		var want any

		if err := json.Unmarshal([]byte(tested.want), &want); err != nil {
			test.Fatal(err)
		}

		got, _ := json.Marshal(sent.Settings.Loop)
		expected, _ := json.Marshal(want)

		if string(got) != string(expected) || sent.Settings.Approvals != 0 || sent.Settings.SeparateAuthors {
			test.Errorf("%v sent %s, want %s", tested.command, got, expected)
		}
	}
}
