package resolve

import (
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

// The agent supplies these values, so a release may refer to them but never contains them.
func TestReservedNamesStayOutOfTheRelease(t *testing.T) {
	text := "${" + strings.Join(ReservedVariableNames(), "} ${") + "} ${runtime.port.web}"
	workload := `{"ports":[{"name":"web","container":80}],"environment":{"SELF":"${runtime.machine.address}:${runtime.port.web}"}}`
	input := Input{Chain: []string{"app"}, Layers: []Layer{{ScopeID: "app", Entries: []Entry{
		{Kind: KindFile, Path: "a.conf", Content: []byte(text), Template: true},
		{Kind: KindWorkload, Path: WorkloadPath, Content: []byte(workload)},
	}}}}
	result, violations := Resolve(input)
	if len(violations) != 0 || len(result.Manifest.Variables) != 0 || result.Manifest.Files[0].Digest != release.HashContent([]byte(text)) {
		t.Fatalf("violations = %+v, manifest = %+v", violations, result.Manifest)
	}
	if got := result.Manifest.Workload.Environment["SELF"]; got != "${runtime.machine.address}:${runtime.port.web}" {
		t.Errorf("environment = %q", got)
	}
	literal := "x"
	for _, name := range append(ReservedVariableNames(), "runtime.port.web", "runtime.anything") {
		input.Layers[0].Entries = []Entry{{Kind: KindVariable, Path: name, Literal: &literal}}
		if _, violations := Resolve(input); len(violations) != 1 || violations[0].Code != CodeReserved {
			t.Errorf("%s: violations = %+v", name, violations)
		}
	}
	input.Layers[0].Entries = []Entry{{Kind: KindFile, Path: "a.conf", Content: []byte("${runtime.port.web}"), Template: true}}
	if _, violations := Resolve(input); len(violations) != 1 || violations[0].Code != CodeUndefined || !strings.Contains(violations[0].Message, "port") {
		t.Errorf("undeclared port: violations = %+v", violations)
	}
}

func TestWorkloadUser(t *testing.T) {
	for user, valid := range map[string]bool{"": true, "1000": true, "1000:1000": true, "node": false, "1:2:3": false, "-1": false, "1000:": false} {
		problems := checkWorkloadRules(release.Workload{User: user})
		if (len(problems) == 0) != valid {
			t.Errorf("%q: %v", user, problems)
		}
	}
}
