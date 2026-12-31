package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vontask/runtime/internal/protocol"
)

// reset removes this checkout's containers, volumes, and development data. Containers created by the development
// agent are recognised by their mounts beneath .data, so other checkouts and projects are never touched.
func reset(ctx context.Context, root string) error {
	data := filepath.Join(root, ".data")

	if err := remove(ctx, data); err != nil {
		return fmt.Errorf("remove application containers: %w", err)
	}

	command := exec.CommandContext(ctx, "docker", "compose", "down", "--volumes", "--remove-orphans")

	command.Stdout = os.Stdout
	command.Stderr = os.Stderr

	if err := command.Run(); err != nil {
		return fmt.Errorf("remove development services: %w", err)
	}

	return os.RemoveAll(data)
}

func remove(ctx context.Context, data string) error {
	filter := "label=com.vontask.runtime.instance"
	listed, err := exec.CommandContext(ctx, "docker", "ps", "--all", "--quiet", "--filter", filter).Output()

	if err != nil {
		return err
	}

	for _, id := range strings.Fields(string(listed)) {
		format := "{{range .Mounts}}{{println .Source}}{{end}}"
		mounts, err := exec.CommandContext(ctx, "docker", "inspect", "--format", format, id).Output()

		// A container that exited and removed itself since the listing has nothing left to clean.
		if err != nil {
			continue
		}

		owned := slices.ContainsFunc(strings.Split(string(mounts), "\n"), func(source string) bool {
			return within(strings.TrimSpace(source), data)
		})

		if !owned {
			continue
		}

		if err := exec.CommandContext(ctx, "docker", "rm", "--force", "--volumes", id).Run(); err != nil {
			return fmt.Errorf("remove container %s: %w", id, err)
		}

		fmt.Println("removed container", id)
	}

	return disconnect(ctx, data)
}

// disconnect removes the networks that this environment's own agent created. Its record names the agent.
func disconnect(ctx context.Context, data string) error {
	content, err := os.ReadFile(filepath.Join(data, "agent", "identity.json"))

	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	var stored struct {
		Identity protocol.Identity `json:"identity"`
	}

	// A damaged record must not stop a reset, but then nothing shows which networks belong here.
	_ = json.Unmarshal(content, &stored)

	if stored.Identity.AgentID == "" {
		fmt.Println("skipped networks because the agent has no readable identity")

		return nil
	}

	filter := "label=com.vontask.runtime.agent=" + stored.Identity.AgentID
	listed, err := exec.CommandContext(ctx, "docker", "network", "ls", "--quiet", "--filter", filter).Output()

	if err != nil {
		return fmt.Errorf("list networks: %w", err)
	}

	for _, id := range strings.Fields(string(listed)) {
		if err := exec.CommandContext(ctx, "docker", "network", "rm", id).Run(); err != nil {
			return fmt.Errorf("remove network %s: %w", id, err)
		}

		fmt.Println("removed network", id)
	}

	return nil
}

// within compares paths as Docker may report them: Docker Desktop rewrites D:\path as /run/desktop/mnt/host/d/path.
func within(source, directory string) bool {
	normalise := func(path string) string {
		slashed := strings.ReplaceAll(path, `\`, "/")
		slashed = strings.TrimPrefix(slashed, "/run/desktop/mnt/host/")
		slashed = strings.TrimPrefix(slashed, "/host_mnt")

		if len(slashed) > 1 && slashed[1] == ':' {
			return strings.ToLower(slashed[:1] + slashed[2:])
		}

		if strings.HasPrefix(path, "/run/desktop/") {
			return strings.ToLower(slashed)
		}

		return slashed
	}

	return strings.HasPrefix(normalise(source), normalise(directory)+"/")
}

func logs(ctx context.Context, root string, services []string) error {
	if slices.Contains(services, "postgres") {
		command := exec.CommandContext(ctx, "docker", "compose", "logs", "--no-log-prefix", "postgres")

		command.Stdout = os.Stdout
		command.Stderr = os.Stderr

		return command.Run()
	}

	record, err := os.Open(filepath.Join(root, ".data", "logs", "dev.log"))

	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("no development log yet. Start the environment with the dev task")
	}

	if err != nil {
		return err
	}

	defer record.Close()

	lines := bufio.NewScanner(record)

	lines.Buffer(nil, 1<<20)

	for lines.Scan() {
		line := lines.Text()
		name, _, _ := strings.Cut(line, " ")

		if len(services) == 0 || slices.Contains(services, name) {
			fmt.Println(line)
		}
	}

	return lines.Err()
}

// drift runs a generator and fails when it changes, adds, or removes any file Git does not ignore. It compares file
// contents so that uncommitted work does not count as drift.
func drift(ctx context.Context, generator []string) error {
	if len(generator) > 0 && generator[0] == "--" {
		generator = generator[1:]
	}

	if len(generator) == 0 {
		return errors.New("drift needs a command to run")
	}

	before, err := snapshot(ctx)

	if err != nil {
		return err
	}

	command := exec.CommandContext(ctx, generator[0], generator[1:]...)

	command.Stdout = os.Stdout
	command.Stderr = os.Stderr

	if err := command.Run(); err != nil {
		return err
	}

	after, err := snapshot(ctx)

	if err != nil {
		return err
	}

	changed := difference(before, after)

	if len(changed) > 0 {
		return fmt.Errorf("generated files were out of date: %s", strings.Join(changed, ", "))
	}

	return nil
}

func snapshot(ctx context.Context) (map[string][sha256.Size]byte, error) {
	command := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	listed, err := command.Output()

	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}

	digests := make(map[string][sha256.Size]byte)

	for path := range strings.SplitSeq(strings.TrimRight(string(listed), "\x00"), "\x00") {
		content, err := os.ReadFile(path)

		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		digests[path] = sha256.Sum256(content)
	}

	return digests, nil
}

func difference(before, after map[string][sha256.Size]byte) []string {
	changed := make(map[string]struct{})

	for path, digest := range after {
		if previous, ok := before[path]; !ok || previous != digest {
			changed[path] = struct{}{}
		}
	}

	for path := range before {
		if _, ok := after[path]; !ok {
			changed[path] = struct{}{}
		}
	}

	return slices.Sorted(maps.Keys(changed))
}
