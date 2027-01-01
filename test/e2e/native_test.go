//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// durable notes the port it was given on every start, in a volume, and exits when somebody leaves a file there.
func durable() map[string]any {
	command := "echo $PORT >> /world/starts; httpd -p 8080 -h /data; " +
		"while [ ! -f /world/crash ]; do sleep 1; done; echo \"giving up with $API_KEY\"; exit 3"

	definition := workload(0)

	definition["command"] = []string{"sh", "-c", command}
	definition["environment"] = map[string]string{"API_KEY": "${api.key}", "PORT": "${runtime.port.web}"}
	definition["limits"] = map[string]any{"memoryBytes": 64 << 20, "cpuMillis": 500, "processes": 32}
	definition["volumes"] = []any{map[string]any{"name": "world", "mount": "/world", "sizeBytes": 16 << 20}}
	definition["crash"] = map[string]any{"restarts": 2}

	return definition
}

// TestNativeHosting takes an application that keeps data through limits, crashes, a deployment, and its removal.
func TestNativeHosting(t *testing.T) {
	parallel(t)

	stack := newStack(t, false)

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()
	app.enrol()
	app.launch()

	definition, err := json.Marshal(durable())

	if err != nil {
		t.Fatal(err)
	}

	app.must(string(definition), "apply", application, "workload", "--kind", "workload", "-f", "-")

	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the native deployment exited %d: %s", result.code, result.errors)
	}

	limits := app.docker(
		"inspect", "--format", "{{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.HostConfig.PidsLimit}}",
		app.container(app.instance),
	)

	if limits != "67108864 500000000 32" {
		t.Errorf("the container's limits are %q", limits)
	}

	app.collapse()

	volume := filepath.Join(app.stack.directory, "agent", "volumes", app.instance, "world")

	app.must("third\n", "apply", application, "extra.txt", "-f", "-")

	if _, result := app.deploy("deploy", application); result.code != 0 {
		t.Fatalf("the deployment after the crashes exited %d: %s", result.code, result.errors)
	}

	// The first start, two allowed restarts, and the deployment after them.
	starts := read(t, filepath.Join(volume, "starts"))

	if len(starts) != 4 || starts[0] == "" || len(slices.Compact(starts)) != 1 {
		t.Errorf("the application was started with the ports %v, want the same one 4 times", starts)
	}

	app.dismantle(volume)
	app.search()
}

func read(t *testing.T, path string) []string {
	t.Helper()

	content, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	return strings.Fields(string(content))
}

// collapse makes every start fail while the agent is away, and expects it to stop after the allowed restarts.
func (app *journey) collapse() {
	t := app.t

	t.Helper()

	trigger := filepath.Join(app.stack.directory, "agent", "volumes", app.instance, "world", "crash")
	container := app.container(app.instance)

	kill(app.agent)

	if err := os.WriteFile(trigger, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	app.wait("the application to exit", func() (bool, error) {
		return app.docker("inspect", "--format", "{{.State.Running}}", container) == "false", nil
	})
	app.connect("")

	var crashes []document

	app.wait("three crashes", func() (bool, error) {
		crashes = app.get(app.workspace + "/instances/" + app.instance + "/crashes").list("items")

		return len(crashes) >= 3, nil
	})

	if len(crashes) != 3 || crashes[0]["restarted"] != false || crashes[1]["restarted"] != true {
		t.Errorf("the crashes are %v", crashes)
	}

	if output := crashes[0].text("output"); crashes[0].number("exitCode") != 3 ||
		!strings.Contains(output, "giving up with") || strings.Contains(output, firstSecret) {
		t.Error("the last crash does not hold its output without the secret")
	}

	if err := os.Remove(trigger); err != nil {
		t.Fatal(err)
	}
}

// dismantle removes the instance, finds its data kept, and deletes that on request.
func (app *journey) dismantle(volume string) {
	t := app.t

	t.Helper()

	app.must("", "target", "scale", application, "0", "--env", environment)

	app.wait("the instance's data to be listed", func() (bool, error) {
		kept := app.get(app.workspace + "/retained-data").list("items")

		return len(kept) == 1 && kept[0].text("instanceId") == app.instance &&
			kept[0].list("volumes")[0].text("name") == "world", nil
	})

	if len(read(t, filepath.Join(volume, "starts"))) == 0 {
		t.Error("removing the instance emptied its volume")
	}

	app.must("", "data", "delete", app.instance, "--wait")

	if _, err := os.Stat(volume); !os.IsNotExist(err) {
		t.Errorf("the volume still exists after it was deleted: %v", err)
	}

	if kept := app.must("", "data", "list").list("items"); len(kept) != 0 {
		t.Errorf("deleted data is still listed: %v", kept)
	}
}
