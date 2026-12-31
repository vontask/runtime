package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/vontask/runtime/internal/deploy"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/resolve"
)

func TestRootIsRecognised(t *testing.T) {
	for user, want := range map[string]bool{
		"": true, "root": true, "0": true, "0:1000": true, "root:root": true, "00": true, "1000": false, "1000:0": false, "node": false, "nobody:0": false,
	} {
		if isRoot(user) != want {
			t.Errorf("isRoot(%q) = %v", user, !want)
		}
	}
}

func TestDockerIsolatesInstances(t *testing.T) {
	if testing.Short() {
		t.Skip("needs a Docker engine")
	}
	docker, err := NewDocker(testRanges, "")
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()
	ctx := t.Context()
	if _, err := docker.Probe(ctx); err != nil {
		t.Skipf("no Docker engine: %v", err)
	}
	_, err = docker.engine.ImageInspect(ctx, testImage)
	if errdefs.IsNotFound(err) {
		defer func() { _, _ = docker.engine.ImageRemove(ctx, testImage, client.ImageRemoveOptions{}) }()
	}
	prefix := fmt.Sprintf("test-%d-", time.Now().UnixNano())
	launch := func(name, user, script string) (Spec, string) {
		t.Helper()
		directory := filepath.Join(t.TempDir(), deploy.FilesDirectory)
		if err := errors.Join(os.Mkdir(directory, 0o777), os.Chmod(directory, 0o777)); err != nil {
			t.Fatal(err)
		}
		spec := Spec{Instance: prefix + name, Name: name, Directory: directory, Workload: release.Workload{
			Image: testImage, Mount: "/data", User: user, StopSeconds: 1, Ports: []release.Port{{Name: "web", Container: 8080}},
			Command: []string{"sh", "-c", "cd /data; " + script + "; echo ready >done; exec httpd -f -p 8080 -h /data"},
		}}
		t.Cleanup(func() {
			if err := docker.Remove(context.Background(), spec.Instance); err != nil {
				t.Error(err)
			}
		})
		if err := errors.Join(docker.Prepare(ctx, spec), docker.Ensure(ctx, spec), docker.Start(ctx, spec.Instance)); err != nil {
			t.Fatal(err)
		}
		limit := time.Now().Add(30 * time.Second)
		for {
			if _, err := os.Stat(filepath.Join(directory, "done")); err == nil {
				break
			}
			if time.Now().After(limit) {
				t.Fatalf("%s did not finish", name)
			}
			time.Sleep(20 * time.Millisecond)
		}

		return spec, directory
	}
	read := func(directory, name string) string {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil {
			t.Fatal(err)
		}

		return string(content)
	}
	const facts = "grep -E 'Cap(Eff|Bnd)|NoNewPrivs' /proc/self/status >facts; id -u >user; cat /sys/fs/cgroup/pids.max >limit 2>/dev/null"

	first, directory := launch("first", "", facts+"; hostname -i >address; httpd -p 9090 -h /data; ln -s ../state plugins")
	// CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID, and SETUID are bits 0, 1, 3, 5, 6, and 7.
	if got := read(directory, "facts"); strings.Count(got, "00000000000000eb") != 2 || !strings.Contains(got, "NoNewPrivs:\t1") {
		t.Errorf("privileges of a root image = %s", got)
	}
	if got := strings.TrimSpace(read(directory, "limit")); got != "" && got != "2048" {
		t.Errorf("process limit = %s", got)
	}
	address := strings.TrimSpace(read(directory, "address"))

	// The published port is open to everybody by definition. The other one belongs to the instance alone.
	probe := "wget -q -T 2 -O reached http://" + address + ":9090/facts || echo no >refused"
	_, other := launch("second", "1000:1000", facts+"; "+probe)
	if got := read(other, "facts"); strings.Count(got, "0000000000000000") != 2 || strings.TrimSpace(read(other, "user")) != "1000" {
		t.Errorf("privileges of an ordinary user = %s", got)
	}
	if got := read(other, "refused"); !strings.Contains(got, "no") {
		t.Error("one instance reached an unpublished port of another")
	}

	// The application aimed a link at the state directory beside its files. A release must not write through it.
	content := []byte("text")
	fetch := func(context.Context, string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(content)), nil
	}
	objects, err := deploy.NewCache(filepath.Join(t.TempDir(), "objects"), 1<<20, fetch)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := deploy.Open(deploy.Settings{Directory: filepath.Dir(directory), Objects: objects, Substitute: resolve.Substitute})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	tree, err := engine.Prepare(ctx, deploy.Package{Manifest: release.Manifest{
		Format: release.Format, Files: []release.File{{Path: "plugins/a.txt", Digest: release.HashContent(content), Size: 4}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Promote(tree, "r1"); !errors.Is(err, deploy.ErrObstructed) {
		t.Errorf("promoting through a planted link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(directory), deploy.StateDirectory, "a.txt")); err == nil {
		t.Error("the release was written outside the instance's files")
	}

	if err := docker.Remove(ctx, first.Instance); err != nil {
		t.Fatal(err)
	}
	if networks, err := docker.networks(ctx, labelInstance+"="+first.Instance); err != nil || len(networks) != 0 {
		t.Errorf("networks = %v, %v", networks, err)
	}
}

func TestContainersOfTheSameMinuteHaveTheirOwnNames(t *testing.T) {
	first := containerName(Spec{Name: "lobby", Instance: "01a2cafe-8f3c-7d23-bea5-46463dbe2385"})
	second := containerName(Spec{Name: "lobby", Instance: "01a2cafe-a50f-7688-90fe-4492e3d9551f"})
	if first != "runtime-lobby-3dbe2385" || second != "runtime-lobby-e3d9551f" {
		t.Fatalf("names = %q, %q", first, second)
	}
}
