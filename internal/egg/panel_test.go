package egg

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
)

const panelEgg = `{"meta":{"version":"PTDL_v2"},"name":"Panel","docker_images":{"a":"app:1"},
	"startup":"run -m {{SERVER_MEMORY}} -p {{server.build.default.port}} {{env.Level}} {{NOTHING}} ${HOME}",
	"variables":[
		{"name":"Level","env_variable":"Level","default_value":"3","rules":"required"},
		{"name":"Zone","env_variable":"SERVER_TIMEZONE","default_value":"Europe/Paris","rules":"required"},
		{"name":"Own","env_variable":"P_SERVER_UUID","default_value":"x","rules":"required"}],
	"config":{"files":{"a.yml":{"parser":"yaml","find":{
		"port":"{{server.build.default.port}}","ip":"{{server.build.default.ip}}","memory":"{{server.build.memory}}",
		"limit":"{{server.build.memory_limit}}","swap":"{{server.build.swap}}","cpu":"{{server.build.cpu_limit}}",
		"disk":"{{server.build.disk_space}}","io":"{{server.build.io_weight}}","uuid":"{{server.uuid}}",
		"level":"{{server.build.env.Level}}","host":"{{config.docker.interface}}","odd":"{{server.build.unknown}}"}}}}}`

func TestPlaceholdersFollowInstances(t *testing.T) {
	found, err := Convert([]byte(panelEgg), 0)

	if err != nil {
		t.Fatal(err)
	}

	var workload release.Workload

	if err := json.Unmarshal(found.Definition.Workload, &workload); err != nil {
		t.Fatal(err)
	}

	if !workload.PanelVariables || workload.Environment["SERVER_PORT"] != "" || workload.Environment["P_SERVER_UUID"] != "" {
		t.Errorf("environment: %+v", workload)
	}

	// Wings writes every name in capitals, and Pelican takes the zone from a variable.
	if workload.Environment["LEVEL"] != "${level}" || workload.Environment["TZ"] != "${server-timezone}" {
		t.Errorf("variables: %v", workload.Environment)
	}

	if got := workload.Environment["STARTUP"]; !strings.HasSuffix(got, " $${HOME}") || !strings.Contains(got, "{{SERVER_MEMORY}}") ||
		!strings.Contains(got, "{{SERVER_PORT}}") || !strings.Contains(got, "{{LEVEL}}") || strings.Contains(got, "NOTHING") {
		t.Errorf("startup: %s", got)
	}

	if len(workload.Settings) != 1 {
		t.Fatalf("settings: %+v, %+v", workload.Settings, found.Findings)
	}

	patch := string(workload.Settings[0].Patch)

	for _, value := range []string{
		"${runtime.panel.port}", "0.0.0.0", "${runtime.panel.memory}", "${runtime.panel.swap}", "${runtime.panel.cpu}",
		"${runtime.panel.disk}", "${runtime.panel.io}", "${runtime.panel.uuid}", "${level}", "${runtime.machine.address}",
	} {
		if !strings.Contains(patch, `"value":"`+value+`"`) {
			t.Errorf("no %s in %s", value, patch)
		}
	}

	if !found.says(Unsupported, "config.files.a.yml.odd") || !found.says(Changed, "variables.P_SERVER_UUID") ||
		!found.says(Converted, "environment") {
		t.Errorf("findings: %+v", found.Findings)
	}
}

func TestServersKeepTheirOwnStartup(t *testing.T) {
	found, err := Convert([]byte(panelEgg), 0)

	if err != nil {
		t.Fatal(err)
	}

	command, unknown := found.ConvertStartup("other {{env.Level}} {{MISSING}} ${X}")

	if command != "other {{LEVEL}}  $${X}" || !slices.Equal(unknown, []string{"MISSING"}) {
		t.Errorf("%q, %v", command, unknown)
	}
}
