package egg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/template"
)

func load(t *testing.T, name string) (Conversion, release.Workload, map[string]template.Variable) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	found, err := Convert(content, 0)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var workload release.Workload
	if err := json.Unmarshal(found.Definition.Workload, &workload); err != nil {
		t.Fatal(err)
	}
	variables := map[string]template.Variable{}
	for _, variable := range found.Definition.Variables {
		variables[variable.Name] = variable
	}
	return found, workload, variables
}

func (conversion Conversion) says(outcome Outcome, field string) bool {
	for _, finding := range conversion.Findings {
		if finding.Outcome == outcome && finding.Field == field {
			return true
		}
	}
	return false
}

func TestEveryVersionConverts(t *testing.T) {
	for name, want := range map[string]struct{ version, title, image, startup, stop, pattern string }{
		"ptdl_v1.json": {"PTDL_v1", "Quiet Worker", "registry.example.com/worker:one", "worker --level {{WORK_LEVEL}} --memory {{SERVER_MEMORY}}", "SIGINT", `ready \(`},
		"ptdl_v2.json": {"PTDL_v2", "Block Server", "registry.example.com/java:21", "java -Xms128M -jar {{SERVER_JARFILE}} $${lower} ", "stop", `(?:\)! For help, type )|(?:^Done [0-9]+)`},
		"plcn_v1.json": {"PLCN_v1", "Chat Bot", "registry.example.com/node:22", "node {{MAIN_FILE}}", "SIGTERM", ""},
		"plcn_v2.json": {"PLCN_v2", "Tagged Service", "registry.example.com/service:1", "service", "quit", "listening"},
		"plcn_v3.yaml": {"PLCN_v3", "Modern Proxy", "registry.example.com/proxy:21", "java -jar {{JAR}}", "end", "Listening on "},
	} {
		found, workload, _ := load(t, name)
		if found.Version != want.version || found.Name != want.title || workload.Image != want.image || workload.Environment["STARTUP"] != want.startup ||
			workload.Stop.Input+workload.Stop.Signal != want.stop || workload.Readiness.Pattern != want.pattern {
			t.Errorf("%s: %q %q %+v", name, found.Version, found.Name, workload)
		}
		if workload.Mount != "/home/container" || !workload.PanelVariables || workload.Ports[0].Container != 25565 {
			t.Errorf("%s: %+v", name, workload)
		}
	}
}

func TestReportNamesWhatChanged(t *testing.T) {
	found, workload, variables := load(t, "ptdl_v2.json")
	for _, want := range []Finding{
		{Outcome: Changed, Field: "docker_images.Alpha 17"}, {Outcome: Unsupported, Field: "features"}, {Outcome: Unsupported, Field: "file_denylist"},
		{Outcome: Unsupported, Field: "meta.update_url"}, {Outcome: Unsupported, Field: "startup"}, {Outcome: Unsupported, Field: "config.files.game.cfg"},
		{Outcome: Unsupported, Field: "config.files.config.yml.listeners[0].host"}, {Outcome: Unsupported, Field: "config.files.config.yml.servers.*.address"},
		{Outcome: Unsupported, Field: "config.files.config.yml.address"}, {Outcome: Converted, Field: "environment"},
		{Outcome: Unsupported, Field: "config.files.server.properties.rcon.password"}, {Outcome: Converted, Field: "config.files.server.properties"},
		{Outcome: Changed, Field: "variables.RCON_PASSWORD"}, {Outcome: Changed, Field: "variables.GAME_VERSION"}, {Outcome: Unsupported, Field: "variables.BACKWARDS"},
		{Outcome: Changed, Field: "variables.QUERY"}, {Outcome: Changed, Field: "variables.SERVER_PORT"},
		{Outcome: Converted, Field: "scripts.installation"}, {Outcome: Converted, Field: "scripts.installation.container"},
		{Outcome: Converted, Field: "scripts.installation.entrypoint"},
		{Outcome: Changed, Field: "config.files.../../etc/passwd.json.path"},
	} {
		if !found.says(want.Outcome, want.Field) {
			t.Errorf("no finding %+v", want)
		}
	}
	report, _ := json.Marshal(found)
	if strings.Contains(string(report), "hunter") {
		t.Error("the default of a secret is part of the result")
	}
	if variable := variables["rcon-password"]; variable.Kind != template.KindSecret || !variable.Required || variable.Default != nil {
		t.Errorf("secret: %+v", variable)
	}
	if variable := variables["mode"]; variable.Kind != template.KindChoice || len(variable.Choices) != 2 || *variable.Default != "easy" {
		t.Errorf("choice: %+v", variable)
	}
	jar := variables["server-jarfile"]
	if jar.Validate("paper.zip") != nil || jar.Validate("paper.exe") == nil {
		t.Errorf("a bar inside an expression: %+v", jar)
	}
	if variables["query"].Kind != template.KindBoolean || variables["query"].Default != nil || variables["game-version"].MaxLength != 20 {
		t.Errorf("%+v", variables)
	}
	if len(variables) != 6 || len(workload.Settings) != 3 {
		t.Fatalf("%d variables, settings %+v", len(variables), workload.Settings)
	}
	if patch := string(workload.Settings[0].Patch); !strings.Contains(patch, `"value":"${runtime.panel.port}"`) || strings.Contains(patch, "rcon") {
		t.Errorf("properties: %s", patch)
	}
	if patch := string(workload.Settings[1].Patch); !strings.Contains(patch, `["a","b.c"]`) || !strings.Contains(patch, `"value":25565`) {
		t.Errorf("yaml: %s", patch)
	}
	// The path stays inside the application's directory.
	if workload.Settings[2].Path != "etc/passwd.json" {
		t.Errorf("path: %q", workload.Settings[2].Path)
	}
	install := workload.Install
	if install == nil || install.Mount != "/mnt/server" || install.Command[0] != "/bin/ash" || install.User != "0:0" ||
		install.Limits != (release.Limits{}) || install.Environment["GAME_VERSION"] != "${game-version}" ||
		!strings.Contains(install.Script, "${SERVER_JARFILE}") {
		t.Errorf("install: %+v", install)
	}

	found, workload, variables = load(t, "ptdl_v1.json")
	if level := variables["work-level"]; level.Kind != template.KindInteger || *level.Minimum != 1 || *level.Maximum != 9 {
		t.Errorf("level: %+v", level)
	}
	if strings.Contains(workload.Install.Script, "\r") || !found.says(Unsupported, "config.logs") || !found.says(Changed, "images.registry.example.com/worker:two") {
		t.Errorf("%+v", found.Findings)
	}
	if patch := string(workload.Settings[0].Patch); !strings.Contains(patch, "${worker-name}") {
		t.Errorf("json: %s", patch)
	}
	if found, _, _ = load(t, "plcn_v3.yaml"); !found.says(Unsupported, "startup_commands.Debug") || !found.says(Unsupported, "tags") {
		t.Errorf("%+v", found.Findings)
	}
}

func TestHostileEggsAreRefused(t *testing.T) {
	aliases := "meta: {version: PLCN_v3}\nname: x\na: &a [1,2]\nb: [*a, *a]\n"
	good := `{"meta":{"version":"PTDL_v2"},"name":"x","docker_images":{"a":"b"},"startup":"x"`
	for name, content := range map[string]string{
		"empty": "", "text": "hello", "list": "[]", "version": `{"meta":{"version":"PTDL_v9"},"name":"x"}`, "name": `{"meta":{"version":"PTDL_v2"}}`,
		"image": `{"meta":{"version":"PTDL_v2"},"name":"x","docker_images":{"a":"b c"}}`, "aliases": aliases,
		"depth": good + `,"a":` + strings.Repeat("[", 100000), "yaml depth": "meta: " + strings.Repeat("[", 5000) + strings.Repeat("]", 5000),
		"duplicate": good + `,"name":"y"}`, "trailing": good + `} {}`, "encoding": good + ",\"a\":\"\xff\"}", "size": strings.Repeat(" ", SizeLimit+1),
	} {
		if _, err := Convert([]byte(content), 0); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Parts of the wrong type have no effect.
	for _, part := range []string{
		`"config":7`, `"config":{"files":"{","startup":"[","stop":["a"]}`, `"variables":{"a":1}`, `"variables":[1,{"env_variable":"A B"}]`, `"scripts":[]`,
		`"config":{"stop":"^KILL IT"}`, `"config":{"stop":"a\nb"}`, `"scripts":{"installation":{"script":"` + strings.Repeat("x", 70<<10) + `","container":"a"}}`,
		`"config":{"files":{"a.json":{"parser":"json","find":{"a":"\u0000","":"b"}}}}`, `"features":"\u001b[31m"`,
	} {
		if _, err := Convert([]byte(good+","+part+"}"), 0); err != nil {
			t.Errorf("%.80s: %v", part, err)
		}
	}
}

func TestInstallationSettingsAreMappedOrReported(t *testing.T) {
	content := `{"meta":{"version":"PTDL_v2"},"name":"Worker","docker_images":{"a":"app:1"},"startup":"run",
		"scripts":{"installation":{"script":"make","container":"tools:1","entrypoint":"/bin/bash -e",
		"user":"1000:1001","cpu":2,"privileged":true}}}`
	found, err := Convert([]byte(content), 0)
	if err != nil {
		t.Fatal(err)
	}
	var workload release.Workload
	if err := json.Unmarshal(found.Definition.Workload, &workload); err != nil {
		t.Fatal(err)
	}
	install := workload.Install
	if install == nil || install.Image != "tools:1" || install.User != "1000:1001" || len(install.Command) != 2 ||
		install.Command[0] != "/bin/bash" || install.Command[1] != "-e" || install.Limits != (release.Limits{}) {
		t.Fatalf("install: %+v", install)
	}
	if !found.says(Converted, "scripts.installation.user") || !found.says(Unsupported, "scripts.installation.cpu") ||
		!found.says(Unsupported, "scripts.installation.privileged") {
		t.Fatalf("findings: %+v", found.Findings)
	}
	content = strings.Replace(content, `"user":"1000:1001"`, `"user":"root"`, 1)
	found, err = Convert([]byte(content), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(found.Definition.Workload, &workload); err != nil {
		t.Fatal(err)
	}
	if workload.Install == nil || workload.Install.User != "0:0" || !found.says(Unsupported, "scripts.installation.user") {
		t.Fatalf("install: %+v, findings: %+v", workload.Install, found.Findings)
	}
}

func TestSemanticFormatsWildcardTargetsAndUnsupportedFiles(t *testing.T) {
	found, workload, _ := load(t, "ptdl_v2_semantic.json")

	if len(workload.Settings) != 5 {
		t.Fatalf("settings = %+v", workload.Settings)
	}

	wantPaths := []string{
		"server.toml", "config/*.properties", "*.yml", "plugins/*/settings.json", "escape/*.toml",
	}

	for index, path := range wantPaths {
		if workload.Settings[index].Path != path {
			t.Errorf("setting %d path = %q, want %q", index, workload.Settings[index].Path, path)
		}
	}

	for _, want := range []Finding{
		{Outcome: Converted, Field: "config.files.server.toml"},
		{Outcome: Converted, Field: "config.files.config/*.properties"},
		{Outcome: Converted, Field: "config.files.*.yml"},
		{Outcome: Converted, Field: "config.files.plugins/*/settings.json"},
		{Outcome: Converted, Field: "config.files.../escape/*.toml"},
		{Outcome: Changed, Field: "config.files.../escape/*.toml.path"},
		{Outcome: Unsupported, Field: "config.files.overlap.yml"},
		{Outcome: Unsupported, Field: "config.files.core.cfg.listed[0].name"},
		{Outcome: Unsupported, Field: "config.files.core.cfg.servers.*.address"},
	} {
		if !found.says(want.Outcome, want.Field) {
			t.Errorf("no finding %+v", want)
		}
	}

	for field, fragment := range map[string]string{
		"config.files.notes.txt":             "no semantic patch",
		"config.files.mystery.conf":          "YAML, JSON, TOML, and properties",
		"config.files.unparsed.yml":          "names no parser",
		"config.files.**/*.json":             "wildcard path",
		"config.files.overlap.yml":           "overlaps",
		"config.files.../escape/*.toml.path": "inside the application's directory",
	} {
		matched := false

		for _, finding := range found.Findings {
			if finding.Field == field && strings.Contains(finding.Message, fragment) {
				matched = true
			}
		}

		if !matched {
			t.Errorf("finding for %s does not mention %q: %+v", field, fragment, found.Findings)
		}
	}

	if strings.Contains(string(mustJSON(found.Definition.Workload)), "notes.txt") {
		t.Error("an unsupported format reached the workload")
	}

	if patch := string(workload.Settings[0].Patch); !strings.Contains(patch, `"value":"${runtime.panel.port}"`) ||
		!strings.Contains(patch, `"value":true`) || !strings.Contains(patch, `"value":"${worker-name}"`) ||
		!strings.Contains(patch, `["a","b~c"]`) {
		t.Errorf("toml patch: %s", patch)
	}

	if patch := string(workload.Settings[1].Patch); !strings.Contains(patch, `"value":"${runtime.panel.port}"`) ||
		!strings.Contains(patch, `"value":"${worker-name}"`) {
		t.Errorf("properties wildcard patch: %s", patch)
	}

	if patch := string(workload.Settings[2].Patch); !strings.Contains(patch, `["a","b.c"]`) ||
		!strings.Contains(patch, `"value":25565`) {
		t.Errorf("yaml wildcard patch: %s", patch)
	}

	if patch := string(workload.Settings[3].Patch); !strings.Contains(patch, `"value":true`) ||
		strings.Contains(patch, "settings.json") {
		t.Errorf("json wildcard patch: %s", patch)
	}

	if patch := string(workload.Settings[4].Patch); !strings.Contains(patch, `"value":25565`) {
		t.Errorf("confined toml patch: %s", patch)
	}
}

func mustJSON(value any) []byte {
	content, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}

	return content
}

func TestPatterns(t *testing.T) {
	for source, want := range map[string]string{
		"/^a$/": "^a$", `/a\/b/i`: "(?i)a/b", "#a#u": "a", "(a)": "a", "/a/x": "", "/(?=a)/": "", "/a": "", "a": "", "": "",
	} {
		got, _ := convertPattern(source)
		if _, err := regexp.Compile(got); got != want || err != nil {
			t.Errorf("%s: %q", source, got)
		}
	}
}

func FuzzConvert(f *testing.F) {
	for _, name := range []string{"ptdl_v1.json", "ptdl_v2.json", "plcn_v1.json", "plcn_v2.json", "plcn_v3.yaml"} {
		content, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(content)
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		if _, err := Convert(content, 0); err != nil && !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	})
}
