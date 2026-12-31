package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	serverListen = "127.0.0.1:8080"
	serverURL    = "http://" + serverListen
)

// The dashboard URL is the server's public URL because browsers send it as the Origin of state-changing requests.
const (
	dashboardHost = "127.0.0.1"
	dashboardPort = "5173"
	dashboardURL  = "http://" + dashboardHost + ":" + dashboardPort
)

func up(ctx context.Context, root string) error {
	data := filepath.Join(root, ".data")
	binaries := filepath.Join(data, "bin")

	for _, directory := range []string{binaries, filepath.Join(data, "logs"), filepath.Join(data, "agent")} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return err
		}
	}

	key := filepath.Join(data, "master.key")

	if _, err := secret(key, encode); err != nil {
		return err
	}

	token, err := secret(filepath.Join(data, "setup-token"), hex.EncodeToString)

	if err != nil {
		return err
	}

	password, err := secret(filepath.Join(data, "admin-password"), hex.EncodeToString)

	if err != nil {
		return err
	}

	record, err := os.Create(filepath.Join(data, "logs", "dev.log"))

	if err != nil {
		return err
	}

	defer record.Close()

	output := &console{terminal: os.Stdout, record: record}

	suffix := ""

	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}

	for _, name := range []string{"runtime-server", "runtime-agent", "runtime"} {
		target := filepath.Join(binaries, name+suffix)

		if err := execute(ctx, output, "build", "go", "build", "-o", target, "./cmd/"+name); err != nil {
			return err
		}
	}

	if err := execute(ctx, output, "postgres", "docker", "compose", "up", "--detach", "--wait"); err != nil {
		return err
	}

	// Cancellation has already happened when this runs, so the database is stopped on a fresh context.
	defer func() {
		limited, cancel := context.WithTimeout(context.Background(), time.Minute)

		defer cancel()

		if err := execute(limited, output, "postgres", "docker", "compose", "stop"); err != nil {
			fmt.Fprintln(os.Stderr, "devstack:", err)
		}
	}()

	port := os.Getenv("RUNTIME_DEV_POSTGRES_PORT")

	if port == "" {
		port = "55432"
	}

	exited := make(chan error, 3)

	var running []*process

	defer func() {
		for index := len(running) - 1; index >= 0; index-- {
			running[index].stop()
		}
	}()

	start := func(plan launch) error {
		started, err := spawn(output, plan, exited)

		if err != nil {
			return fmt.Errorf("start %s: %w", plan.name, err)
		}

		running = append(running, started)

		return nil
	}

	err = start(launch{
		name:    "server",
		program: filepath.Join(binaries, "runtime-server"+suffix),
		environment: []string{
			"RUNTIME_DATABASE_URL=postgres://runtime:runtime-development-only@127.0.0.1:" + port +
				"/runtime?sslmode=disable",
			"RUNTIME_LISTEN=" + serverListen,
			"RUNTIME_MASTER_KEY_FILE=" + key,
			"RUNTIME_SETUP_TOKEN=" + token,
			"RUNTIME_PUBLIC_URL=" + dashboardURL,
			"RUNTIME_ASSET_DIRECTORY=" + filepath.Join(data, "assets"),
		},
	})

	if err != nil {
		return err
	}

	if err := await(ctx, serverURL+"/api/v1/version", exited); err != nil {
		return fmt.Errorf("wait for the server: %w", err)
	}

	err = start(launch{
		name:      "dashboard",
		directory: filepath.Join(root, "web"),
		program:   "node",
		// Vite is run through Node because stopping a package manager's shell shim can leave Vite running.
		arguments:   []string{"node_modules/vite/bin/vite.js", "--host", dashboardHost, "--port", dashboardPort, "--strictPort"},
		environment: []string{"RUNTIME_SERVER_URL=" + serverURL},
	})

	if err != nil {
		return err
	}

	_, err = os.Stat(filepath.Join(data, "agent", "identity.json"))

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	enrolment, err := bootstrap(ctx, account{setup: token, password: password}, err == nil)

	if err != nil {
		return fmt.Errorf("create the development workspace: %w", err)
	}

	err = start(launch{
		name:      "agent",
		program:   filepath.Join(binaries, "runtime-agent"+suffix),
		arguments: []string{"run"},
		environment: []string{
			"RUNTIME_SERVER_URL=" + serverURL,
			"RUNTIME_ENROLMENT_TOKEN=" + enrolment,
			"RUNTIME_DATA_DIRECTORY=" + filepath.Join(data, "agent"),
			"RUNTIME_AGENT_NAME=" + agentName,
			// Shorter than the time allowed before a child is killed.
			"RUNTIME_SHUTDOWN_GRACE=8s",
		},
	})

	if err != nil {
		return err
	}

	if err := await(ctx, dashboardURL, exited); err != nil {
		return fmt.Errorf("wait for the dashboard: %w", err)
	}

	fmt.Printf("\nDevelopment only, reachable from this machine only:\n  %s\n  %s / %s\nCtrl+C stops everything.\n\n",
		dashboardURL, adminEmail, password)

	select {
	case <-ctx.Done():
		return nil
	case err := <-exited:
		return err
	}
}

func encode(value []byte) string {
	return base64.StdEncoding.EncodeToString(value)
}

// secret returns the value stored at path, generating 32 random bytes on first use.
func secret(path string, encode func([]byte) string) (string, error) {
	content, err := os.ReadFile(path)

	if err == nil {
		return strings.TrimSpace(string(content)), nil
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	random := make([]byte, 32)

	if _, err := rand.Read(random); err != nil {
		return "", err
	}

	value := encode(random)

	return value, os.WriteFile(path, []byte(value+"\n"), 0o600)
}

func await(ctx context.Context, address string, exited <-chan error) error {
	limited, cancel := context.WithTimeout(ctx, time.Minute)

	defer cancel()

	ticker := time.NewTicker(250 * time.Millisecond)

	defer ticker.Stop()

	for {
		request, err := http.NewRequestWithContext(limited, http.MethodGet, address, nil)

		if err != nil {
			return err
		}

		response, err := http.DefaultClient.Do(request)

		if err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()

			if response.StatusCode == http.StatusOK {
				return nil
			}
		}

		select {
		case <-limited.Done():
			return limited.Err()
		case err := <-exited:
			return err
		case <-ticker.C:
		}
	}
}
