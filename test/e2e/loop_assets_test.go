//go:build e2e

package e2e

import (
	"archive/zip"
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	tool     = "tools/tool.jar"
	arrived  = "extras/arrived.yaml"
	unwanted = "extras/unwanted.yaml"
)

// TestLoopAdoptsFiles replaces a managed archive and adds files on a running instance. Loop publishes the archive and
// the new file without a person, but not the file that somebody dismissed. Another instance then receives the result.
func TestLoopAdoptsFiles(t *testing.T) {
	stack := newStack(t, false)

	stack.administer()

	app := &journey{stack: stack, workspace: "/workspaces/" + stack.must("", "workspace", "get").text("id")}

	app.configure()

	original := filepath.Join(stack.directory, "tool.jar")

	if err := os.WriteFile(original, archive(t, "1.0"), 0o600); err != nil {
		t.Fatal(err)
	}

	app.must("", "asset", "upload", original, "--scope", application)
	app.must("", "apply", application, tool, "--kind", "asset", "--asset", "tool.jar")

	app.enrol()
	app.launch()

	policy := app.must("", "policy", "create", "--kind", "loop", "--scope", application, "--env", environment,
		"--mode", "direct", "--settle", "2", "--assets", "--discover", "extras/**", "--discover-content").text("id")

	app.place(unwanted, []byte("greeting: no\n"))

	refused := app.discovered(unwanted, func(file document) bool { return file.text("state") == "candidate" })

	app.must("", "discovery", "dismiss", refused.text("id"), "--reason", "Only for a trial")
	app.must("", "policy", "update", policy, "--discover", "extras/**", "--discover-content", "--discover-adopt")

	app.place(arrived, []byte("greeting: yes\n"))

	changed := archive(t, "1.1")

	app.place(tool, changed)

	app.wait("Loop to publish the archive", func() (bool, error) {
		changes := app.get(app.workspace + "/loop/changes?state=published").list("items")

		return len(changes) == 1 && changes[0].text("path") == tool, nil
	})

	app.discovered(arrived, func(file document) bool {
		return file.object("adoption").text("state") == "published"
	})

	app.must("", "target", "set", application, "--env", environment, "--provider", "docker", "--replicas", "2",
		"--label", "region=au")

	deployment, result := app.deploy("deploy", application)

	if result.code != 0 || deployment.text("state") != "succeeded" {
		t.Fatalf("the deployment of the adopted files exited %d: %s", result.code, result.errors)
	}

	manifest := app.get(app.workspace + "/releases/" + deployment.text("releaseId") + "/manifest")
	assets := map[string]any{}

	for _, file := range manifest.list("files") {
		assets[file.text("path")] = file["asset"]
	}

	if _, exists := assets[arrived]; !exists || assets[tool] != true {
		t.Errorf("the release holds %v", assets)
	}

	if _, exists := assets[unwanted]; exists {
		t.Error("the release holds the dismissed file")
	}

	app.compare(changed)
	app.search()
}

// archive builds a small JAR-like file.
func archive(t *testing.T, version string) []byte {
	t.Helper()

	var content bytes.Buffer

	writer := zip.NewWriter(&content)

	entry, err := writer.Create("META-INF/MANIFEST.MF")

	if err != nil {
		t.Fatal(err)
	}

	if _, err := entry.Write([]byte("Manifest-Version: 1.0\nImplementation-Version: " + version + "\n")); err != nil {
		t.Fatal(err)
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	return content.Bytes()
}

// place puts a complete file on the running instance, as a person would who copies one that they made earlier.
func (app *journey) place(path string, content []byte) {
	t := app.t

	t.Helper()

	destination := filepath.Join(app.directory, filepath.FromSlash(path))
	temporary := filepath.Join(app.stack.directory, "placed")
	earlier := time.Now().Add(-time.Hour)

	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Chtimes(temporary, earlier, earlier); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(temporary, destination); err != nil {
		t.Fatal(err)
	}
}

// discovered searches the instance and waits until the agent's report and Loop bring a file into a state.
func (app *journey) discovered(path string, ready func(file document) bool) document {
	app.t.Helper()

	app.must("", "discovery", "search", app.instance)

	var found document

	app.wait(path+" to be handled", func() (bool, error) {
		for _, file := range app.get(app.workspace + "/discovery/files?path=" + path).list("items") {
			if file.text("path") == path && ready(file) {
				found = file

				return true, nil
			}
		}

		return false, nil
	})

	return found
}

// compare reads the files of the instance that the deployment added, which received them from the release alone.
func (app *journey) compare(tooling []byte) {
	t := app.t

	t.Helper()

	instances := app.must("", "instance", "list", "--app", application, "--env", environment).list("items")

	if len(instances) != 2 {
		t.Fatalf("there are %d instances, want 2", len(instances))
	}

	for _, instance := range instances {
		if instance.text("id") == app.instance {
			continue
		}

		directory := filepath.Join(app.stack.directory, "agent", "instances", instance.text("id"), "files")

		if content, err := os.ReadFile(filepath.Join(directory, tool)); err != nil || !bytes.Equal(content, tooling) {
			t.Errorf("the new instance does not hold the changed archive: %v", err)
		}

		if content, err := os.ReadFile(filepath.Join(directory, arrived)); string(content) != "greeting: yes\n" {
			t.Errorf("the new instance holds %q for the adopted file: %v", content, err)
		}

		if _, err := os.Stat(filepath.Join(directory, unwanted)); !os.IsNotExist(err) {
			t.Errorf("the new instance holds the dismissed file: %v", err)
		}
	}

	dismissed := app.discovered(unwanted, func(document) bool { return true })

	if dismissed.text("state") != "dismissed" || dismissed["adoption"] != nil {
		t.Errorf("the dismissed file is %v", dismissed)
	}

	if status, _ := app.call(http.MethodGet, app.workspace+"/drafts?state=open", nil); status != http.StatusOK {
		t.Errorf("the open drafts answered %d", status)
	}
}
