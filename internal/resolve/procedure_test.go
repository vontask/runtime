package resolve_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

func operate(workload string, entries ...resolve.Entry) (resolve.Result, []string) {
	entries = append(entries, resolve.Entry{
		ID: "workload", Kind: resolve.KindWorkload, Path: resolve.WorkloadPath, Content: []byte(workload),
	})
	result, violations := resolve.Resolve(resolve.Input{
		Chain: []string{"root"}, Layers: []resolve.Layer{{ScopeID: "root", Entries: entries}},
	})
	var messages []string
	for _, violation := range violations {
		messages = append(messages, violation.Code+" "+violation.Path+" "+violation.Message)
	}
	return result, messages
}

func TestProceduresResolveTheirVariables(t *testing.T) {
	version := "1.21"
	result, problems := operate(`{"image": "app", "mount": "/data",
		"install": {"image": "tools", "script": "echo ${version}", "environment": {"VERSION": "${version}"}},
		"stop": {"input": "stop"}, "readiness": {"kind": "console", "pattern": "Done \\("}}`,
		resolve.Entry{ID: "v", Kind: resolve.KindVariable, Path: "version", Literal: &version})
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if result.Manifest.Format != release.FormatOperating || len(result.Manifest.Variables) != 1 {
		t.Errorf("unexpected manifest %+v", result.Manifest)
	}
	_, problems = operate(`{"image": "app", "mount": "/data",
		"upgrade": {"command": ["x"], "environment": {"A": "${missing}"}}}`)
	if !slices.ContainsFunc(problems, func(problem string) bool { return strings.HasPrefix(problem, "variable_undefined") }) {
		t.Errorf("an undefined variable was accepted: %v", problems)
	}
}

func TestProcedureRules(t *testing.T) {
	for workload, wanted := range map[string]string{
		`{"image": "a", "mount": "/d", "install": {}}`:                                          "install.command or script",
		`{"image": "a", "install": {"script": "x"}}`:                                            "install.mount is required",
		`{"image": "a", "mount": "/d", "install": {"script": "x", "repeatable": true}}`:         "install.repeatable",
		`{"image": "a", "mount": "/d", "upgrade": {"script": "x", "mount": "/e"}}`:              "upgrade.mount",
		`{"image": "a", "mount": "/d", "upgrade": {"script": "x", "limits": {"diskBytes": 9}}}`: "upgrade.limits",
		`{"image": "a", "mount": "/d", "install": {"script": "x", "timeoutSeconds": -1}}`:       "install.timeoutSeconds",
		`{"image": "a", "mount": "/d", "install": {"script": "x", "user": "root"}}`:             "install.user",
		`{"image": "a", "stop": {"input": "a", "signal": "SIGINT"}}`:                            "either input or signal",
		`{"image": "a", "stop": {"signal": "INT"}}`:                                             "stop.signal",
		`{"image": "a", "stop": {"input": "a\nb"}}`:                                             "stop.input",
		`{"image": "a", "readiness": {"kind": "console"}}`:                                      "readiness.pattern",
		`{"image": "a", "readiness": {"kind": "console", "pattern": "("}}`:                      "readiness.pattern",
		`{"image": "a", "readiness": {"kind": "running", "pattern": "x"}}`:                      "readiness.pattern needs",
	} {
		_, problems := operate(workload)
		if len(problems) != 1 || !strings.Contains(problems[0], wanted) {
			t.Errorf("%s: %v", workload, problems)
		}
	}
}
