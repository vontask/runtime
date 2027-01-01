package updater_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/updatetest"
	"github.com/vontask/runtime/internal/updater"
)

const (
	older        = "1.0.0"
	newer        = "1.1.0"
	wrong        = "1.2.0"
	incompatible = "1.3.0"
	recovered    = "1.4.0"

	// The first migration exists only in new versions, and the second one fails after it.
	trialMigration = "internal/control/database/migrations/90001_trial.sql"
	faultMigration = "internal/control/database/migrations/90002_fault.sql"

	addition = "-- +goose Up\nCREATE TABLE update_trial (id int);\n"
	failure  = "-- +goose Up\nSELECT 1 / 0;\n"

	// patience bounds one wait, and is long because other suites can use the same machine.
	patience = 3 * time.Minute
)

// transcript collects the output of processes.
type transcript struct {
	mutex   sync.Mutex
	content bytes.Buffer
}

func (transcript *transcript) Write(content []byte) (int, error) {
	transcript.mutex.Lock()

	defer transcript.mutex.Unlock()

	return transcript.content.Write(content)
}

func (transcript *transcript) String() string {
	transcript.mutex.Lock()

	defer transcript.mutex.Unlock()

	return transcript.content.String()
}

// source returns the root of the repository.
func source(t *testing.T) string {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", ".."))

	if err != nil {
		t.Fatal(err)
	}

	return root
}

// build compiles a program of Runtime as a certain version. Files that are added or changed by their path in the
// repository exist only in the result.
func build(t *testing.T, target, system, name, version string, files map[string]string) {
	t.Helper()

	root := source(t)
	replaced := map[string]string{}
	hidden := t.TempDir()

	for file, content := range files {
		path := filepath.Join(hidden, strings.ReplaceAll(file, "/", "-"))

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		replaced[filepath.Join(root, filepath.FromSlash(file))] = path
	}

	overlay, err := json.Marshal(map[string]any{"Replace": replaced})

	if err != nil {
		t.Fatal(err)
	}

	described := filepath.Join(hidden, "overlay.json")

	if err := os.WriteFile(described, overlay, 0o600); err != nil {
		t.Fatal(err)
	}

	command := exec.CommandContext(
		t.Context(), "go", "build", "-overlay", described,
		"-ldflags", "-s -w -X github.com/vontask/runtime/internal/build.version="+version, "-o", target, "./cmd/"+name,
	)

	command.Dir = root
	command.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+system)

	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build %s %s: %v\n%s", name, version, err, output)
	}
}

// until repeats a check that other processes will satisfy.
func until(t *testing.T, subject string, check func() bool) {
	t.Helper()

	for limit := time.Now().Add(patience); !check(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(limit) {
			t.Fatalf("waited too long until %s", subject)
		}
	}
}

// operate runs an updater until the test ends.
func operate(t *testing.T, options updater.Options) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- updater.New(options).Run(ctx) }()

	t.Cleanup(func() {
		cancel()

		if err := <-done; err != nil {
			t.Errorf("the updater ended: %v", err)
		}
	})
}

func replace(t *testing.T, mailbox *update.Mailbox, version string) *update.Replacement {
	t.Helper()

	request := update.Request{ID: uuid.NewString(), Version: version, Snapshot: update.SnapshotAutomatic}

	if err := mailbox.Send(request); err != nil {
		t.Fatal(err)
	}

	var last *update.Replacement

	until(t, "the replacement with "+version+" ends", func() bool {
		status, err := mailbox.Status()

		last = status.Replacement

		return err == nil && last != nil && last.ID == request.ID && last.Ended()
	})

	return last
}

// TestServerReplacesItsDatabaseSafely replaces the real server on PostgreSQL. One new version has a migration that
// fails after another one has changed the schema.
func TestServerReplacesItsDatabaseSafely(t *testing.T) {
	location := databasetest.Address(t)
	directory := t.TempDir()
	folder := t.TempDir()
	authority := updatetest.NewAuthority(t)
	program := "runtime-server"

	if runtime.GOOS == "windows" {
		program += ".exe"
	}

	seed := t.TempDir()

	build(t, filepath.Join(seed, program), runtime.GOOS, "runtime-server", older, nil)

	manifestSource, err := os.ReadFile(filepath.Join(source(t), "internal", "extension", "manifest.go"))

	if err != nil {
		t.Fatal(err)
	}

	shiftedAPI := strings.Replace(
		string(manifestSource), `APIVersion = "v0alpha1"`, `APIVersion = "v0alpha2"`, 1,
	)

	if shiftedAPI == string(manifestSource) {
		t.Fatal("the extension API version constant was not found")
	}

	programs := map[string]string{}

	for version, replacements := range map[string]map[string]string{
		newer:        {trialMigration: addition},
		wrong:        {trialMigration: addition, faultMigration: failure},
		incompatible: {trialMigration: addition, "internal/extension/manifest.go": shiftedAPI},
		recovered:    {trialMigration: addition},
	} {
		path := filepath.Join(t.TempDir(), program)
		programs[version] = path

		build(t, path, runtime.GOOS, "runtime-server", version, replacements)

		content, err := os.ReadFile(path)

		if err != nil {
			t.Fatal(err)
		}

		manifest := updatetest.Describe(version)

		updatetest.Pack(t, folder, &manifest, runtime.GOOS, runtime.GOARCH, map[string][]byte{program: content})

		authority.Publish(t, folder, manifest)
	}

	key := filepath.Join(t.TempDir(), "master.key")

	if err := os.WriteFile(key, []byte(base64.StdEncoding.EncodeToString(make([]byte, 32))), 0o600); err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	listen := listener.Addr().String()

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}

	// The server must not look for real releases, so its proxy refuses every connection.
	environment := append(slices.DeleteFunc(os.Environ(), func(entry string) bool {
		return strings.HasPrefix(entry, "RUNTIME_")
	}),
		"RUNTIME_DATABASE_URL="+location, "RUNTIME_LISTEN="+listen, "RUNTIME_PUBLIC_URL=http://"+listen,
		"RUNTIME_SETUP_TOKEN="+updateSetupToken,
		"RUNTIME_MASTER_KEY_FILE="+key, "RUNTIME_ASSET_DIRECTORY="+t.TempDir(), "HTTPS_PROXY=http://127.0.0.1:1",
	)

	output := &transcript{}
	mailbox := update.NewMailbox(filepath.Join(directory, "exchange"))

	driver := updater.NewProcess(updater.ProcessOptions{
		Component: update.ComponentServer, Directory: directory, Seed: seed, Environment: environment,
		Source: update.Folder(folder), Output: output,
	})

	t.Cleanup(func() {
		if t.Failed() {
			t.Log(output.String())
		}
	})

	t.Cleanup(func() {
		if err := driver.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})

	operate(t, updater.Options{
		Component: update.ComponentServer, Version: older, Source: update.Folder(folder), Verifier: authority.Verifier(),
		Driver: driver, Mailbox: mailbox, Logger: slog.New(slog.NewTextHandler(output, nil)),
		Limits: updater.Limits{Drain: time.Second, Health: time.Minute, Poll: 100 * time.Millisecond},
	})

	ready := func() bool {
		response, err := http.Get("http://" + listen + "/readyz")

		if err != nil {
			return false
		}

		_ = response.Body.Close()

		return response.StatusCode == http.StatusNoContent
	}

	until(t, "the first version is ready", ready)

	base := "http://" + listen
	fixture, client := setupUpdateExtensions(t, base, location)

	failed := replace(t, mailbox, wrong)

	if failed.State != update.StateRestored || failed.Code != "migration_failed" || !failed.Remedy.Automatic {
		t.Fatalf("the failed migration ended with %+v, remedy %+v", failed, failed.Remedy)
	}

	until(t, "the previous version is ready again", ready)
	verifyUpdateExtensions(t, client, location, fixture, 1, 1)
	triggerUpdateSchedule(t, location, fixture, 2)
	triggerUpdateEvent(t, location, fixture, 2)
	verifyUpdateExtensions(t, client, location, fixture, 2, 2)

	// The connection is closed again, because PostgreSQL copies only a database that nobody else uses.
	trial := func() bool {
		connection, err := pgx.Connect(t.Context(), location)

		if err != nil {
			t.Fatal(err)
		}

		defer connection.Close(t.Context())

		var present bool

		err = connection.QueryRow(t.Context(), "SELECT to_regclass('update_trial') IS NOT NULL").Scan(&present)

		if err != nil {
			t.Fatal(err)
		}

		return present
	}

	if trial() {
		t.Fatal("the database still has the table of the failed version")
	}

	if done := replace(t, mailbox, newer); done.State != update.StateSucceeded {
		t.Fatalf("the replacement ended with %+v", done)
	}

	until(t, "the new version is ready", ready)
	verifyUpdateExtensions(t, client, location, fixture, 2, 2)
	triggerUpdateSchedule(t, location, fixture, 3)
	triggerUpdateEvent(t, location, fixture, 3)
	verifyUpdateExtensions(t, client, location, fixture, 3, 3)

	if !trial() {
		t.Fatal("the new version did not migrate the database")
	}

	if changed := replace(t, mailbox, incompatible); changed.State != update.StateSucceeded {
		t.Fatalf("the incompatible API replacement ended with %+v", changed)
	}

	until(t, "the incompatible API version is ready", ready)
	verifyUpdateExtensionsDegraded(t, client, location, fixture)

	if restored := replace(t, mailbox, recovered); restored.State != update.StateSucceeded {
		t.Fatalf("the compatible API replacement ended with %+v", restored)
	}

	until(t, "the recovered compatible version is ready", ready)
	verifyUpdateExtensions(t, client, location, fixture, 3, 3)

	companionBase, stopCompanion := startUpdateCompanion(t, programs[incompatible], environment)
	until(t, "the incompatible companion to mark the activation", func() bool {
		return extensionUpdateCount(t, location, `
			SELECT count(*) FROM extension_activations
			WHERE id = $1 AND state = 'degraded' AND degraded_reason LIKE 'api_incompatible%'`,
			fixture.activation) == 1
	})

	status, hello := callUpdateBackend(t, client, fixture, "GET /hello", nil)

	if status != http.StatusOK || hello["package"] != updatePluginID {
		t.Fatalf("compatible server did not lift the degradation: status %d, body %v", status, hello)
	}

	if extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_activations WHERE id = $1 AND state = 'active'`,
		fixture.activation) != 1 {
		t.Fatal("the compatible server did not restore the activation to active")
	}

	companion := newExtensionUpdateClient(t, companionBase)
	companion.cookie = client.cookie
	refusalStatus, refusalContent, _ := companion.send(
		http.MethodPost,
		"/api/v1/workspaces/"+fixture.workspace+"/extensions/activations/"+fixture.activation+"/requests",
		map[string]any{"method": "GET /hello"},
		"",
	)

	if refusalStatus != http.StatusServiceUnavailable ||
		!strings.Contains(string(refusalContent), `"extension_degraded"`) {
		t.Fatalf("companion on another API: status %d: %s", refusalStatus, refusalContent)
	}

	if extensionUpdateCount(t, location, `
		SELECT count(*) FROM extension_activations WHERE id = $1 AND state = 'active'`,
		fixture.activation) != 1 {
		t.Fatal("the incompatible companion rewrote the shared activation state")
	}

	status, hello = callUpdateBackend(t, client, fixture, "GET /hello", nil)

	if status != http.StatusOK || hello["package"] != updatePluginID {
		t.Fatalf("compatible server after companion request: status %d, body %v", status, hello)
	}

	stopCompanion()

	// Whatever starts the previous version by hand must not damage the newer schema.
	command := exec.CommandContext(t.Context(), filepath.Join(seed, program))

	command.Env = append(slices.Clone(environment), "RUNTIME_LISTEN=127.0.0.1:0")

	refusal, err := command.CombinedOutput()

	var exit *exec.ExitError

	if !errors.As(err, &exit) || !strings.Contains(string(refusal), "schema_newer") {
		t.Fatalf("the previous version on the newer schema: %v\n%s", err, refusal)
	}
}
