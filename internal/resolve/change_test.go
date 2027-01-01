package resolve

import (
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

const ruled = `{"image":"a","mount":"/d","hooks":{"changes":{"rules":{
	"tide":{"kind":"console","input":"tide reload","order":10,"paths":["plugins/Tide/**/*.yml"]},
	"kits":{"kind":"console","input":"kits reload","paths":["plugins/Kits/*.yml"]}}}}}`

func TestChangeHooksInheritByName(t *testing.T) {
	result, violations := Resolve(Input{Chain: chain, Layers: []Layer{
		layer("group", workload(ruled)),
		// A narrower layer replaces one property of a rule and removes another rule.
		layer("app", workload(`{"hooks":{"changes":{"rules":{"tide":{"mode":"automatic"},"kits":null}}}}`)),
	}})

	if len(violations) > 0 {
		t.Fatalf("got %+v", violations)
	}

	changes := result.Manifest.Workload.Hooks.Changes

	if result.Manifest.Format != release.FormatChanges || len(changes.Rules) != 1 {
		t.Fatalf("got format %d and %+v", result.Manifest.Format, changes)
	}

	tide := changes.Rules["tide"]

	if tide.Input != "tide reload" || tide.Order != 10 || tide.Mode != release.ModeAutomatic || len(tide.Paths) != 1 {
		t.Fatalf("got %+v", tide)
	}
}

func TestInvalidChangeHooksAreRefused(t *testing.T) {
	const rule = `{"image":"a","hooks":{"changes":{"rules":{"tide":{"kind":"console","input":"r",`

	for declared, wanted := range map[string]string{
		rule + `"paths":[]}}}}}`:                                                                                     "paths needs at least one pattern",
		rule + `"paths":["/etc/passwd"]}}}}}`:                                                                        "paths has a pattern",
		rule + `"paths":["a"],"exclude":["../a"]}}}}}`:                                                               "exclude has a pattern",
		rule + `"paths":["a"],"mode":"later"}}}}}`:                                                                   "mode must be",
		rule + `"paths":["a"],"onFailure":"continue"}}}}}`:                                                           "onFailure can only be rollback",
		rule + `"paths":["a"],"order":1000001}}}}}`:                                                                  "order must be between",
		rule + `"paths":["a"],"retries":1}}}}}`:                                                                      "retries needs repeatable",
		`{"image":"a","hooks":{"changes":{"mode":"later"}}}`:                                                         "hooks.changes.mode",
		`{"image":"a","hooks":{"changes":{"rules":{"Tide":{"paths":[]}}}}}`:                                          "invalid name",
		`{"image":"a","hooks":{"changes":{"rules":{"tide":{"kind":"console","input":"${missing}","paths":["a"]}}}}}`: "No entry defines",
	} {
		_, violations := Resolve(Input{Chain: chain, Layers: []Layer{layer("app", workload(declared))}})
		found := slices.ContainsFunc(violations, func(violation Violation) bool {
			return strings.Contains(violation.Message, wanted)
		})

		if !found {
			t.Errorf("%s: %+v", declared, violations)
		}
	}
}
