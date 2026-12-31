package sessions_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// substitute runs the unchanged script or command that follows it with small programs in place of the real ones.
func substitute(programs map[string]string) []string {
	// The agent under test may not be root, and then could not delete the folders of the container's root.
	script := "umask 0\nmkdir -p /tmp/programs\n"
	for name, body := range programs {
		script += fmt.Sprintf("cat > /tmp/programs/%s <<'PROGRAM'\n#!/bin/sh\n%s\nPROGRAM\nchmod +x /tmp/programs/%s\n", name, body, name)
	}

	return []string{"/bin/sh", "-c", script + "export PATH=/tmp/programs:$PATH\nexec \"$@\"", "substitute"}
}

// server behaves like a Minecraft server at its console and with its files.
const server = `case "$*" in *"-jar server.jar"*) ;; *) echo "unexpected arguments $*"; exit 9;; esac
grep -q '^paper ' server.jar || exit 8
grep -q '^eula=true$' eula.txt || exit 7
grep '^motd=' server.properties
echo 'Done (0.1s)! For help, type "help"'
while read -r line; do
	if [ "$line" = stop ]; then echo saved > "${WORLD:-/worlds}/level.dat"; echo "Stopping the server"; exit 0; fi
	echo "Unknown command $line"
done`

// native starts an application from a template of the group above it, with changes of its own.
func (e *estate) native(group uuid.UUID, slug string, use, changes object) {
	e.Helper()
	e.app = controltest.Expect[generated.Scope](e, e.root, 201, post, e.prefix+"/scopes", object{
		"parentId": group, "kind": "application", "slug": slug, "name": slug,
	}).ID
	draft := e.prefix + "/drafts/" + controltest.Expect[generated.Draft](
		e, e.root, 201, post, e.prefix+"/drafts", object{"title": slug}).ID.String()
	use["scopeId"] = group
	controltest.Expect[any](e, e.root, 200, put, draft+"/template", use)
	controltest.Expect[any](e, e.root, 200, put, draft+"/changes",
		object{"scopeId": e.app, "kind": "workload", "path": "workload", "workload": changes})
	controltest.Expect[any](e, e.root, 201, post, draft+"/publish", object{})
	controltest.Expect[any](e, e.root, 200, put, fmt.Sprintf("%s/applications/%s/targets/%s", e.prefix, e.app, e.stage),
		object{"replicas": 1, "provider": "docker"})
	e.settle(e.deploy())
	e.instance = e.prefix + "/instances/" + controltest.Expect[generated.InstancePage](
		e, e.root, 200, get, e.prefix+"/instances?applicationId="+e.app.String(), nil).Items[0].ID.String()
}

func (e *estate) group(slug string) uuid.UUID {
	e.Helper()
	return controltest.Expect[generated.Scope](e, e.root, 201, post, e.prefix+"/scopes", object{
		"parentId": e.space.RootScopeID, "kind": "group", "slug": slug, "name": slug,
	}).ID
}

func (e *estate) history() string {
	e.Helper()
	text := ""
	for _, line := range controltest.Expect[generated.ConsoleOutput](e, e.root, 200, get, e.instance+"/console/history", nil).Lines {
		text += line.Text + "\n"
	}
	return text
}

// shipped stores a template of this repository. Its programs and images are replaced, and nothing else.
func (e *estate) shipped(name string, group uuid.UUID) (uuid.UUID, []string) {
	e.Helper()
	content, err := os.ReadFile("../../../deploy/templates/" + name + ".json")
	if err != nil {
		e.Fatal(err)
	}
	var definition struct {
		Workload struct{ Command []string }
	}
	if err := json.Unmarshal(content, &definition); err != nil {
		e.Fatal(err)
	}
	return controltest.Expect[generated.Template](e, e.root, 201, post, e.prefix+"/templates", object{
		"scopeId": group, "name": name, "definition": json.RawMessage(content),
	}).ID, definition.Workload.Command
}

func TestShippedTemplatesInstallAndRun(t *testing.T) {
	e := build(t, advertise)
	e.connected()

	games := e.group("games")
	paper, command := e.shipped("minecraft-paper", games)
	install := substitute(map[string]string{
		"apk": "exit 0",
		"curl": `while [ $# -gt 1 ]; do [ "$1" = -o ] && target=$2; shift; done
case "$1" in
*/versions/1.21.8/builds/latest) echo build > "$target";;
https://example.com/paper.jar) echo "paper jar" > "$target";;
*) echo "unexpected address $1"; exit 22;;
esac`,
		"jq": `case "$2" in *url*) echo https://example.com/paper.jar;; *sha256*) echo "paper jar" | sha256sum | cut -d' ' -f1;; *) echo paper.jar;; esac`,
	})
	e.native(games, "lobby", object{"templateId": paper, "variables": []object{
		{"name": "accept-eula", "source": object{"literal": "true"}}, {"name": "motd", "source": object{"literal": "First light"}},
		{"name": "minecraft-version", "source": object{"literal": "1.21.8"}},
	}}, object{
		"image": "busybox:1.37.0", "command": append(substitute(map[string]string{"java": server}), command...),
		"resources": object{"memoryBytes": 32 << 20, "cpuMillis": 100}, "limits": object{"memoryBytes": 64 << 20},
		"install": object{"image": "busybox:1.37.0", "command": append(install, "/bin/sh")},
	})
	e.connected()
	e.until("the console shows the start", 30*time.Second, func() bool {
		output := e.history()
		return strings.Contains(output, "motd=First light") && strings.Contains(output, "Done (0.1s)!")
	})

	// The template asks for a stop through the console, so the server saves its world first.
	controltest.Expect[any](t, e.root, 202, post, e.instance+"/commands", object{"action": "stop"})
	e.until("the server stops", time.Minute, func() bool { return e.container() == "" })
	if text := controltest.Expect[generated.FileText](t, e.root, 200, get, e.instance+"/files/text?path=level.dat&volume=worlds", nil); text.Content != "saved\n" {
		t.Errorf("world: %+v", text)
	}

	workers := e.group("workers")
	bot, command := e.shipped("discord-bot", workers)
	token := controltest.Expect[generated.Secret](t, e.root, 201, post, e.prefix+"/secrets", object{
		"scopeId": workers, "name": "bot", "value": "bot-token-for-tests",
	}).ID
	e.native(workers, "helper", object{"templateId": bot, "variables": []object{
		{"name": "discord-token", "source": object{"secret": object{"id": token}}},
		{"name": "repository", "source": object{"literal": "https://example.com/bot.git"}},
	}}, object{
		"image": "busybox:1.37.0", "command": append(substitute(map[string]string{
			"node": `[ "$1" = index.js ] && [ -f node_modules/installed ] || exit 9
trap 'exit 0' TERM
echo "connected with a token of ${#DISCORD_TOKEN} characters" | tee /data/log
while true; do sleep 1; done`,
		}), command...),
		"resources": object{"memoryBytes": 32 << 20, "cpuMillis": 100}, "limits": object{"memoryBytes": 64 << 20},
		"install": object{"image": "busybox:1.37.0", "command": append(substitute(map[string]string{
			"git": `if [ "$1" = clone ]; then for target; do :; done; echo bot > "$target/index.js"; echo {} > "$target/package-lock.json"; mkdir "$target/.git"; else echo abc; fi`,
			"npm": `[ "$1" = ci ] && mkdir node_modules && touch node_modules/installed`,
		}), "/bin/sh")},
	})
	e.connected()
	e.until("the worker connects", 30*time.Second, func() bool { return strings.Contains(e.history(), "a token of 19 characters") })
	if e.container() == "" {
		t.Error("the worker does not run")
	}
}

// An imported Egg runs without a panel. The stand-in starts the text in STARTUP from the live directory, as the images
// of Eggs do.
func TestImportedEggInstallsAndRuns(t *testing.T) {
	e := build(t, advertise)
	e.connected()

	const egg = `{"meta": {"version": "PTDL_v2"}, "name": "Paper", "description": "", "docker_images": {"Java": "example.com/java:21"},
		"startup": "java -Xmx{{SERVER_MEMORY}}M -jar {{SERVER_JARFILE}}",
		"config": {"files": "{\"server.properties\": {\"parser\": \"properties\", \"find\": {\"motd\": \"port {{server.build.default.port}}\"}}}",
			"startup": "{\"done\": \")! For help, type \"}", "logs": "{}", "stop": "stop"},
		"scripts": {"installation": {"container": "example.com/installer:1", "entrypoint": "sh",
			"script": "cd /mnt/server\necho \"paper $VERSION\" > $SERVER_JARFILE\necho eula=true > eula.txt"}},
		"variables": [
			{"name": "Jar", "env_variable": "SERVER_JARFILE", "default_value": "server.jar", "rules": "required|string"},
			{"name": "Version", "env_variable": "VERSION", "default_value": "latest", "rules": "required|string|max:20"}]}`

	games := e.group("games")
	imported := controltest.Expect[generated.TemplateConversion](t, e.root, 200, post, e.prefix+"/templates/import",
		object{"scopeId": games, "content": egg, "port": 25570})
	for _, finding := range imported.Report {
		if finding.Outcome == generated.TemplateFindingOutcomeUnsupported {
			t.Errorf("report: %+v", finding)
		}
	}

	entry := `cd /home/container; eval "exec $(echo "$STARTUP" | sed -e 's/{{/${/g' -e 's/}}/}/g')"`
	e.native(games, "lobby", object{"templateId": imported.Template.ID}, object{
		"image": "busybox:1.37.0", "command": append(substitute(map[string]string{"java": server}), "/bin/sh", "-c", entry),
		"environment": object{"WORLD": "."},
		"resources":   object{"memoryBytes": 32 << 20, "cpuMillis": 100}, "limits": object{"memoryBytes": 64 << 20},
		"install": object{"image": "busybox:1.37.0"},
	})
	e.connected()
	e.until("the console shows the start", 30*time.Second, func() bool {
		output := e.history()
		return strings.Contains(output, "motd=port 25570") && strings.Contains(output, "Done (0.1s)!")
	})
	controltest.Expect[any](t, e.root, 202, post, e.instance+"/commands", object{"action": "stop"})
	e.until("the server stops", time.Minute, func() bool { return e.container() == "" })
	if text := controltest.Expect[generated.FileText](t, e.root, 200, get, e.instance+"/files/text?path=level.dat", nil); text.Content != "saved\n" {
		t.Errorf("world: %+v", text)
	}
}
