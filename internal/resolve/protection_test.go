package resolve

import (
	"testing"

	"github.com/vontask/runtime/internal/protection"
)

func TestTemplateProtectionComesFromOperatingPathsAndExplicitRules(t *testing.T) {
	definition := `{
		"workload": {
			"image": "one", "mount": "/data",
			"settings": [{"path": "server.properties", "patch": {"operations": [{"op": "set", "path": ["motd"], "value": "hi"}]}}],
			"volumes": [{"name": "worlds", "mount": "/worlds"}]
		},
		"protected": [
			{"path": "keys/*.pem"},
			{"volume": "worlds", "path": "level.dat"}
		]
	}`

	result, violations := Resolve(pinned(t, definition))

	if len(violations) != 0 {
		t.Fatalf("resolution failed: %s", outline(violations))
	}

	sources := map[string]string{}
	for _, rule := range result.Protected {
		sources[rule.Volume+":"+rule.Path] = rule.Source
	}

	for name, want := range map[string]string{
		":server.properties": "template t version 2",
		"worlds:":            "template t version 2",
		":keys/*.pem":        "template t version 2",
		"worlds:level.dat":   "template t version 2",
	} {
		if sources[name] != want {
			t.Errorf("protected %q = %q, want %q", name, sources[name], want)
		}
	}

	if len(result.Protected) != 4 {
		t.Errorf("protected = %+v", result.Protected)
	}
}

func TestTemplateProtectionDisappearsWithoutAPin(t *testing.T) {
	result, violations := Resolve(Input{
		Chain: []string{"root", "app"},
		Layers: []Layer{
			{ScopeID: "app", Entries: []Entry{{ID: "base", Kind: KindWorkload, Path: WorkloadPath, Content: []byte(`{"image":"one"}`)}}},
		},
	})

	if len(violations) != 0 {
		t.Fatalf("resolution failed: %s", outline(violations))
	}

	if len(result.Protected) != 0 {
		t.Errorf("unused template protected %+v", result.Protected)
	}
}

func TestTemplateProtectionSourceNamesVersion(t *testing.T) {
	definition := `{"protected":[{"path":"secret"}]}`

	result, violations := Resolve(pinned(t, definition))

	if len(violations) != 0 {
		t.Fatalf("resolution failed: %s", outline(violations))
	}

	if len(result.Protected) != 1 {
		t.Fatalf("protected = %+v", result.Protected)
	}

	rule := result.Protected[0]

	if rule.Volume != protection.Live || rule.Path != "secret" || rule.Source != "template t version 2" {
		t.Errorf("rule = %+v", rule)
	}
}
