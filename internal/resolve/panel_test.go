package resolve

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/template"
)

func settle(t *testing.T, workload string) release.Manifest {
	t.Helper()

	result, violations := Resolve(Input{
		Chain: []string{"app"},
		Layers: []Layer{{ScopeID: "app", Entries: []Entry{
			{ID: "w", Kind: KindWorkload, Path: WorkloadPath, Content: []byte(workload)},
		}}},
	})

	if len(violations) != 0 {
		t.Fatalf("%s: %s", workload, outline(violations))
	}

	return result.Manifest
}

func TestPanelVariablesAreAnExplicitChoice(t *testing.T) {
	for _, workload := range []string{`{"image":"a"}`, `{"image":"a","panelVariables":false}`} {
		if found := settle(t, workload); len(found.Workload.Environment) != 0 || found.Format >= release.FormatPanel {
			t.Errorf("%s: %+v", workload, found)
		}
	}

	// A later layer can refuse what a template asked for.
	parsed, err := template.Parse([]byte(`{"workload":{"image":"a","panelVariables":true}}`))

	if err != nil {
		t.Fatal(err)
	}

	pin := Entry{
		ID: "w", Kind: KindWorkload, Path: WorkloadPath,
		Content: []byte(`{"template":{"id":"t","version":1},"panelVariables":false}`),
	}
	result, violations := Resolve(Input{
		Chain: []string{"app"}, Layers: []Layer{{ScopeID: "app", Entries: []Entry{pin}}},
		Templates: map[template.Reference]template.Definition{{ID: "t", Version: 1}: parsed},
	})

	if len(violations) != 0 || len(result.Manifest.Workload.Environment) != 0 {
		t.Errorf("%s: %+v", outline(violations), result.Manifest.Workload)
	}
}

func TestPanelVariablesWithoutEgg(t *testing.T) {
	found := settle(t, `{"image":"a","panelVariables":true,"command":["java","-jar","my server.jar","it's","${HOME}"],
		"environment":{"TZ":"Europe/Berlin","SERVER_MEMORY":"","OWN":"1"},
		"mount":"/data","install":{"image":"b","script":"x","command":["sh"],"mount":"/data","environment":{"SERVER_PORT":"7"}}}`)
	environment := found.Workload.Environment
	want := map[string]string{
		"TZ": "Europe/Berlin", "SERVER_MEMORY": "", "OWN": "1", "SERVER_IP": "0.0.0.0",
		"SERVER_PORT": "${runtime.panel.port}", "P_SERVER_UUID": "${runtime.panel.uuid}",
		"P_SERVER_LOCATION": "${runtime.panel.location}", "P_SERVER_ALLOCATION_LIMIT": "0",
		"STARTUP": `java -jar 'my server.jar' 'it'\''s' '${HOME}'`,
	}

	if got := environment["STARTUP"]; got != want["STARTUP"] {
		t.Errorf("STARTUP = %s", got)
	}

	delete(environment, "STARTUP")
	delete(want, "STARTUP")

	if !maps.Equal(environment, want) {
		t.Errorf("environment = %v", environment)
	}

	if install := found.Workload.Install.Environment; install["SERVER_PORT"] != "7" ||
		install["SERVER_MEMORY"] != "${runtime.panel.memory}" || install["OWN"] != "" {
		t.Errorf("install = %v", install)
	}

	if found.Format != release.FormatPanel || found.Workload.PanelVariables {
		t.Errorf("format %d, %+v", found.Format, found.Workload)
	}

	content, _, err := release.EncodeManifest(found)

	if err != nil || json.Valid(content) == false {
		t.Errorf("%v", err)
	}

	// A file alone needs the same agent.
	alone := settle(t, `{"image":"a","environment":{"LIMIT":"${runtime.panel.disk}"}}`)

	if alone.Format != release.FormatPanel {
		t.Errorf("format = %d", alone.Format)
	}
}

func TestPanelValuesHaveUnitsOfPanels(t *testing.T) {
	values := func(workload release.Workload) map[string]string { return PanelValues(workload) }

	unlimited := values(release.Workload{})
	want := map[string]string{
		PanelPort: "0", PanelMemory: "0", PanelSwap: "-1", PanelDisk: "0", PanelProcessor: "0", PanelWeight: "500",
	}

	if !maps.Equal(unlimited, want) {
		t.Errorf("unlimited = %v", unlimited)
	}

	limited := values(release.Workload{
		Ports:     []release.Port{{Name: "web", Container: 80}, {Name: "primary", Container: 25565}},
		Resources: release.Resources{MemoryBytes: 2 << 30, CPUMillis: 1500},
		Limits:    release.Limits{SwapBytes: 512 << 20, DiskBytes: 10 << 30, IOWeight: 250},
	})
	want = map[string]string{
		PanelPort: "25565", PanelMemory: "2048", PanelSwap: "512", PanelDisk: "10240", PanelProcessor: "150",
		PanelWeight: "250",
	}

	if !maps.Equal(limited, want) {
		t.Errorf("limited = %v", limited)
	}

	// Rounding never turns a limit into the absence of one.
	tiny := values(release.Workload{Resources: release.Resources{MemoryBytes: 1000, CPUMillis: 5}})

	if tiny[PanelMemory] != "1" || tiny[PanelProcessor] != "1" || tiny[PanelSwap] != "0" {
		t.Errorf("tiny = %v", tiny)
	}
}
