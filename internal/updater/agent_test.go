package updater_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/command"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/updatetest"
	"github.com/vontask/runtime/internal/updater"
)

const (
	registry = "registry:2.8.3"
	workload = "busybox:1.37.0"
)

func docker(t *testing.T, arguments ...string) string {
	t.Helper()

	output, err := exec.CommandContext(t.Context(), "docker", arguments...).Output()

	if err != nil {
		var exit *exec.ExitError

		if errors.As(err, &exit) {
			t.Fatalf("docker %v: %v\n%s", arguments, err, exit.Stderr)
		}

		t.Fatalf("docker %v: %v", arguments, err)
	}

	return strings.TrimSpace(string(output))
}

// discard removes what a test created in Docker, which may be gone already.
func discard(arguments ...string) {
	_ = exec.Command("docker", arguments...).Run()
}

// deliver builds an image of the agent and returns its digest in the registry.
func deliver(t *testing.T, repository string, version string) string {
	t.Helper()

	const recipe = "FROM scratch\nCOPY runtime-agent /runtime-agent\nENTRYPOINT [\"/runtime-agent\"]\nCMD [\"run\"]\n"

	directory := t.TempDir()
	image := repository + ":" + version

	build(t, filepath.Join(directory, "runtime-agent"), "linux", "runtime-agent", version, nil)

	if err := os.WriteFile(filepath.Join(directory, "Dockerfile"), []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}

	docker(t, "build", "--quiet", "--provenance=false", "--tag", image, directory)

	t.Cleanup(func() { discard("image", "rm", "--force", image) })

	until(t, "the registry accepts the image", func() bool {
		return exec.CommandContext(t.Context(), "docker", "push", "--quiet", image).Run() == nil
	})

	_, digest, found := strings.Cut(docker(t, "image", "inspect", "--format", "{{index .RepoDigests 0}}", image), "@")

	if !found {
		t.Fatalf("the image %s has no digest", image)
	}

	return digest
}

// TestAgentUpdateLeavesApplicationsRunning replaces the container of a real agent through a run of the control plane
// while an application that this agent deployed keeps running.
func TestAgentUpdateLeavesApplicationsRunning(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker, which -short leaves out")
	}

	name := "vontask-update-" + uuid.NewString()[:8]
	authority := updatetest.NewAuthority(t)
	folder := t.TempDir()

	// The engine speaks plain HTTP only with its own loopback address, which on a desktop is that of a virtual machine.
	// The port is below those that systems give to connections.
	host := fmt.Sprintf("127.0.0.1:%d", 22000+os.Getpid()%1000)

	docker(t, "run", "--detach", "--name", name+"-registry", "--network", "host", "--env", "REGISTRY_HTTP_ADDR="+host,
		registry)

	t.Cleanup(func() { discard("rm", "--force", "--volumes", name+"-registry") })

	repository := host + "/runtime-agent"

	deliver(t, repository, older)

	manifest := updatetest.Describe(newer)

	manifest.Images = append(manifest.Images, update.Image{
		Repository: update.AgentImage, Digest: deliver(t, repository, newer),
	})

	authority.Publish(t, folder, manifest)

	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Updates = settings.Updates{
			Version: newer, Source: update.Folder(folder), Verifier: authority.Verifier(),
			Interval: 200 * time.Millisecond,
		}
	})

	admin := control.Setup(t)
	_, prefix := controltest.Tenant(t, admin, "main")
	enrolment := controltest.Expect[generated.EnrolmentCreated](
		t, admin, 201, http.MethodPost, prefix+"/enrolments", map[string]any{"name": "machine"},
	)

	control.Disclose(t, enrolment.Token)

	// The agent mounts directories of its own into applications, so it needs them under the path that the engine uses.
	docker(t, "volume", "create", name)

	t.Cleanup(func() { discard("volume", "rm", "--force", name) })

	data := docker(t, "volume", "inspect", "--format", "{{.Mountpoint}}", name)
	exchange := t.TempDir()
	address := control.URL
	network := "host"

	if runtime.GOOS != "linux" {
		address = strings.Replace(address, "127.0.0.1", "host.docker.internal", 1)
		network = "bridge"
	}

	docker(t, "run", "--detach", "--name", name, "--network", network, "--user", "0:0", "--restart", "unless-stopped",
		"--label", updater.LabelUpdater+"="+name,
		"--volume", "/var/run/docker.sock:/var/run/docker.sock", "--volume", name+":"+data,
		"--volume", exchange+":/updates", "--env", "RUNTIME_UPDATE_DIRECTORY=/updates",
		"--env", "RUNTIME_SERVER_URL="+address, "--env", "RUNTIME_ENROLMENT_TOKEN="+enrolment.Token,
		"--env", "RUNTIME_DATA_DIRECTORY="+data, "--env", "RUNTIME_PROVIDERS=docker",
		repository+":"+older)

	t.Cleanup(func() { discard("rm", "--force", name, name+"-previous") })

	output := &transcript{}

	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "40", name).CombinedOutput()

			t.Logf("updater:\n%s\nagent:\n%s", output, logs)
		}
	})

	driver, err := updater.NewDocker(updater.WithRepository(
		updater.DockerOptions{Component: update.ComponentAgent, Name: name}, repository,
	))

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = driver.Close() })

	operate(t, updater.Options{
		Component: update.ComponentAgent, Version: older, Source: update.Folder(folder), Verifier: authority.Verifier(),
		Driver: driver, Mailbox: update.NewMailbox(exchange), Logger: slog.New(slog.NewTextHandler(output, nil)),
		Limits: updater.Limits{Drain: time.Minute, Health: 2 * time.Minute, Poll: 200 * time.Millisecond},
	})

	application := launch(t, control)

	bridge := docker(t, "inspect", "--format", "{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{end}}", application)

	t.Cleanup(func() {
		discard("rm", "--force", "--volumes", application)
		discard("network", "rm", bridge)
	})

	const state = "{{.Id}} {{.State.StartedAt}} {{.State.Pid}} {{.RestartCount}}"

	before := docker(t, "inspect", "--format", state, application)
	former := docker(t, "inspect", "--format", "{{.Id}}", name)

	current := controltest.Expect[generated.UpdateSettings](t, admin, 200, http.MethodGet, "/updates/settings", nil)

	controltest.Expect[generated.UpdateSettings](t, admin, 200, http.MethodPut, "/updates/settings", map[string]any{
		"revision": current.Revision, "channel": "stable", "automatic": "off", "timeZone": "UTC", "windows": []any{}, "settleSeconds": 0,
	})

	controltest.Expect[generated.UpdateOverview](t, admin, 200, http.MethodPost, "/updates/checks", nil)

	var plan generated.UpdatePlan

	until(t, "the updater of the agent is known", func() bool {
		plan = controltest.Expect[generated.UpdatePlan](
			t, admin, 200, http.MethodPost, "/updates/preview", map[string]any{"version": newer},
		)

		return plan.Agents == 1 && len(plan.Blockers) == 0
	})

	run := controltest.Expect[generated.UpdateRun](t, admin, 202, http.MethodPost, "/updates/runs", map[string]any{
		"version": newer, "digest": plan.Digest,
	})

	until(t, "the run ends", func() bool {
		run = controltest.Expect[generated.UpdateRun](
			t, admin, 200, http.MethodGet, "/updates/runs/"+run.ID.String(), nil,
		)

		return run.FinishedAt != nil || run.State == generated.UpdateRunStopped
	})

	if run.State != generated.UpdateRunSucceeded || run.Agents.Succeeded != 1 {
		t.Fatalf("the run ended with %+v", run)
	}

	if docker(t, "inspect", "--format", "{{.Id}}", name) == former {
		t.Error("the container of the agent was not replaced")
	}

	if version := docker(t, "exec", name, "/runtime-agent", "version"); version != newer {
		t.Errorf("the agent is version %s, want %s", version, newer)
	}

	if after := docker(t, "inspect", "--format", state, application); after != before {
		t.Errorf("the application changed from %q to %q", before, after)
	}

	agents := controltest.Expect[generated.AgentPage](t, admin, 200, http.MethodGet, prefix+"/agents", nil)

	if len(agents.Items) != 1 || agents.Items[0].State != generated.AgentStateOnline {
		t.Errorf("the agent did not return: %+v", agents.Items)
	}
}

// launch deploys an application through the command-line client and returns the ID of its container.
func launch(t *testing.T, control *controltest.Control) string {
	t.Helper()

	configuration := filepath.Join(t.TempDir(), "client.json")

	call := func(input string, arguments ...string) map[string]any {
		t.Helper()

		var output, failures bytes.Buffer

		code := command.Run(t.Context(), append(arguments, "-o", "json"), command.Streams{
			Input: strings.NewReader(input), Output: &output, Errors: &failures, Interval: 200 * time.Millisecond,
			Environment: func(name string) string {
				return map[string]string{
					"RUNTIME_CONFIG": configuration, "RUNTIME_SERVER": control.URL, "RUNTIME_WORKSPACE": "main",
				}[name]
			},
		})

		if code != 0 {
			t.Fatalf("runtime %v exited %d: %s%s", arguments, code, &output, &failures)
		}

		var result map[string]any

		if output.Len() > 0 {
			if err := json.Unmarshal(output.Bytes(), &result); err != nil {
				t.Fatalf("runtime %v: %v\n%s", arguments, err, &output)
			}
		}

		return result
	}

	definition := fmt.Sprintf(`{"image":%q,"command":["sleep","3600"],"mount":"/data","stopSeconds":1}`, workload)

	call(controltest.Password+"\n", "login", "--email", "root@example.com")
	call("", "environment", "create", "production", "--name", "Production")
	call("", "scope", "create", "web", "--kind", "application")
	call("", "draft", "create", "First")
	call(definition, "draft", "set", "workload", "First", "web", "-f", "-")
	call("", "draft", "publish", "First")

	until(t, "the agent is online", func() bool {
		items, _ := call("", "agent", "list")["items"].([]any)

		if len(items) != 1 {
			return false
		}

		found, _ := items[0].(map[string]any)
		providers, _ := found["providers"].([]any)

		return found["state"] == "online" && len(providers) == 1
	})

	call("", "target", "set", "web", "--env", "production", "--provider", "docker", "--replicas", "1")
	call("", "deploy", "web", "--env", "production", "--wait")

	instances, _ := call("", "instance", "list", "--app", "web", "--env", "production")["items"].([]any)

	if len(instances) != 1 {
		t.Fatalf("there are %d instances, want 1", len(instances))
	}

	instance, _ := instances[0].(map[string]any)["id"].(string)

	return docker(t, "ps", "--quiet", "--no-trunc", "--filter", "label=com.vontask.runtime.instance="+instance)
}
