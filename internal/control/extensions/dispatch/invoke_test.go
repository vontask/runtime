package dispatch

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/extension/host"
)

func TestCompileFailuresCountWithReadableReasons(t *testing.T) {
	cases := []struct {
		name string
		err  error
		text string
	}{
		{
			name: "refused",
			err:  &host.Error{Kind: host.KindLimit, Op: "open", Message: "compilation refused: 2 compilations are already running"},
			text: "compilation refused",
		},
		{
			name: "timed out",
			err:  &host.Error{Kind: host.KindDeadline, Op: "open", Message: "compilation exceeded the 10s deadline"},
			text: "compilation exceeded",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if !isRuntimeFailure(testCase.err) {
				t.Fatalf("%v is not treated as a runtime failure", testCase.err)
			}

			detail := failureDetail(testCase.err, string(host.KindOf(testCase.err)))
			if !strings.Contains(detail, testCase.text) {
				t.Fatalf("failure detail = %q, want %q", detail, testCase.text)
			}
		})
	}
}
