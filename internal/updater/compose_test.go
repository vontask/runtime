package updater_test

import (
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/sigstore/sigstore-go/pkg/root"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/update"
	"github.com/vontask/runtime/internal/update/updatetest"
)

// sick is a version that runs and migrates the database, but never becomes healthy.
const sick = "1.3.0"

// shared is where the containers of this test find releases.
const shared = "/var/lib/runtime/releases"

// amend changes a file of the repository for one build. The text must occur, so that a test cannot silently prove
// less after the file has changed.
func amend(t *testing.T, path string, changes ...string) string {
	t.Helper()

	content, err := os.ReadFile(filepath.Join(source(t), filepath.FromSlash(path)))

	if err != nil {
		t.Fatal(err)
	}

	changed := string(content)

	for index := 0; index < len(changes); index += 2 {
		if !strings.Contains(changed, changes[index]) {
			t.Fatalf("%s no longer contains %q", path, changes[index])
		}

		changed = strings.ReplaceAll(changed, changes[index], changes[index+1])
	}

	return changed
}

// persuade returns the changes that make a build trust a test authority and take images from a test registry. No
// setting of a real build can do either.
func persuade(t *testing.T, authority *updatetest.Authority, host string) map[string]string {
	t.Helper()

	logs := authority.RekorLogs()

	// The library keeps the ID as text, and a stored root of trust holds its bytes.
	for name, log := range logs {
		decoded, err := hex.DecodeString(name)

		if err != nil {
			t.Fatal(err)
		}

		log.ID = decoded
	}

	trusted, err := root.NewTrustedRoot(
		root.TrustedRootMediaType01, authority.FulcioCertificateAuthorities(), nil, nil, logs,
	)

	if err != nil {
		t.Fatal(err)
	}

	encoded, err := trusted.MarshalJSON()

	if err != nil {
		t.Fatal(err)
	}

	const settingsPath = "internal/control/settings/settings.go"
	const manifestPath = "internal/update/manifest.go"
	const trustPath = "internal/update/trust/trust.go"

	return map[string]string{
		"internal/update/trust/trusted_root.json": string(encoded),
		trustPath: amend(t, trustPath,
			"			verify.WithSignedCertificateTimestamps(1),\n", "",
			"verifier.refresh == nil ||", "true ||",
		),
		manifestPath: amend(t, manifestPath, `"ghcr.io/vontask/runtime-server"`, fmt.Sprintf("%q", host+"/runtime-server")),
		settingsPath: amend(t, settingsPath, "update.NewRemote()", fmt.Sprintf("update.Folder(%q)", shared)),
	}
}

// assemble builds an image with the real recipe of a component. Only the stages that compile it are replaced, by
// what this machine has compiled.
func assemble(t *testing.T, image, name, version string, files map[string]string) {
	t.Helper()

	binary := t.TempDir()
	dashboard := t.TempDir()

	for _, directory := range []string{"assets", "recovery", "updates/requests", "updates/status", "requests", "status"} {
		if err := os.MkdirAll(filepath.Join(binary, "out", filepath.FromSlash(directory)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	page := filepath.Join(dashboard, "source", "web", "dist", "index.html")

	if err := os.MkdirAll(filepath.Dir(page), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(page, []byte("<!doctype html><title>Runtime</title>"), 0o644); err != nil {
		t.Fatal(err)
	}

	build(t, filepath.Join(binary, "out", name), "linux", name, version, files)

	recipe := strings.TrimPrefix(name, "runtime-") + ".Dockerfile"

	docker(t, "build", "--quiet", "--provenance=false", "--tag", image, "--build-context", "binary="+binary,
		"--build-context", "dashboard="+dashboard, "--file", filepath.Join(source(t), "deploy", recipe), source(t))

	t.Cleanup(func() { discard("image", "rm", "--force", image) })
}

// installation is a copy of the directory deploy on the machine of an operator.
type installation struct {
	directory string
	project   string

	// flags come before every command of Compose.
	flags []string
}

func (installed *installation) compose(t *testing.T, arguments ...string) string {
	t.Helper()

	output, err := installed.command(arguments...).CombinedOutput()

	if err != nil {
		t.Fatalf("docker compose %v: %v\n%s", arguments, err, output)
	}

	return string(output)
}

func (installed *installation) command(arguments ...string) *exec.Cmd {
	command := exec.Command("docker", slices.Concat([]string{"compose"}, installed.flags, arguments)...)

	command.Dir = installed.directory

	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "RUNTIME_") && !strings.HasPrefix(entry, "COMPOSE_") {
			command.Env = append(command.Env, entry)
		}
	}

	return command
}

// server returns the name of the only container of the server, which also proves that no other is left.
func (installed *installation) server(t *testing.T) string {
	t.Helper()

	return docker(t, "ps", "--all", "--format", "{{.Names}}",
		"--filter", "label=com.vontask.runtime.updater="+installed.project+"-server")
}

// query asks the database as its owner.
func (installed *installation) query(t *testing.T, statement string) string {
	t.Helper()

	return docker(t, "exec", installed.project+"-postgres-1", "psql", "--username", "runtime", "--tuples-only",
		"--no-align", "--command", statement, "runtime")
}

// TestComposeReplacesItsServer updates the installation that deploy/compose.yaml describes, through its own updater in
// its own container. Two later versions fail, and each time the previous image and database have to return.
func TestComposeReplacesItsServer(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker, which -short leaves out")
	}

	name := "vontask-compose-" + uuid.NewString()[:8]
	port := 23000 + os.Getpid()%1000
	host := fmt.Sprintf("127.0.0.1:%d", port)
	address := fmt.Sprintf("127.0.0.1:%d", port+1000)
	installed := &installation{directory: t.TempDir(), project: name}
	authority := updatetest.NewAuthority(t)
	releases := filepath.Join(installed.directory, "releases")

	docker(t, "run", "--detach", "--name", name+"-registry", "--network", "host", "--env", "REGISTRY_HTTP_ADDR="+host,
		registry)

	t.Cleanup(func() { discard("rm", "--force", "--volumes", name+"-registry") })

	persuaded := persuade(t, authority, host)
	known, err := database.Numbers()

	if err != nil {
		t.Fatal(err)
	}

	digests := map[string]string{}
	trialPath := "internal/control/server/trial.go"

	for version, changes := range map[string]map[string]string{
		older: {},
		newer: {trialMigration: addition},
		wrong: {trialMigration: addition, "internal/control/database/migrations/90002_further.sql": "-- +goose Up\n" +
			"CREATE TABLE update_further (id int);\n", "internal/control/database/migrations/90003_fault.sql": failure},
		sick: {trialMigration: addition, "internal/control/database/migrations/90002_further.sql": "-- +goose Up\n" +
			"CREATE TABLE update_further (id int);\n",
			trialPath: amend(t, trialPath, "inspection.Pending > 0", "inspection.Pending >= 0")},
	} {
		for path, content := range persuaded {
			changes[path] = content
		}

		image := host + "/runtime-server:" + version

		assemble(t, image, "runtime-server", version, changes)

		until(t, "the registry accepts the image", func() bool {
			return exec.CommandContext(t.Context(), "docker", "push", "--quiet", image).Run() == nil
		})

		_, digest, _ := strings.Cut(docker(t, "image", "inspect", "--format", "{{index .RepoDigests 0}}", image), "@")

		digests[version] = digest

		if version == older {
			continue
		}

		manifest := updatetest.Describe(version)

		manifest.Migrations = update.Migrations{Numbers: slices.Clone(known)}

		for path := range changes {
			var number int64

			if _, err := fmt.Sscanf(path, "internal/control/database/migrations/%d_", &number); err == nil {
				manifest.Migrations.Numbers = append(manifest.Migrations.Numbers, number)
			}
		}

		slices.Sort(manifest.Migrations.Numbers)

		manifest.Migrations.Level = manifest.Migrations.Numbers[len(manifest.Migrations.Numbers)-1]
		manifest.Images = append(manifest.Images, update.Image{Repository: host + "/runtime-server", Digest: digest})

		authority.Publish(t, releases, manifest)
	}

	assemble(t, name+"-updater", "runtime-updater", older, persuaded)

	// The server is not root, and the releases of this test are not secret.
	err = filepath.WalkDir(releases, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		return os.Chmod(path, 0o644)
	})

	if err != nil {
		t.Fatal(err)
	}

	definition, err := os.ReadFile(filepath.Join(source(t), "deploy", "compose.yaml"))

	if err != nil {
		t.Fatal(err)
	}

	// A desktop engine reports the path of a secret as Windows writes it and then refuses the same path from inside a
	// container. It translates the path of a volume.
	key := ""

	if runtime.GOOS != "linux" {
		key = `, "./master.key:/run/secrets/master-key:ro"]
    secrets: !reset []`
	}

	reference := func(version string) string { return host + "/runtime-server:" + version + "@" + digests[version] }

	for file, content := range map[string]string{
		"compose.yaml": string(definition),
		"master.key":   base64.StdEncoding.EncodeToString(make([]byte, 32)) + "\n",
		".env": "# Kept by the operator.\nCOMPOSE_PROJECT_NAME=" + name + "\nCOMPOSE_PROFILES=updates\nRUNTIME_VERSION=" +
			older + "\nRUNTIME_SERVER_IMAGE=" + reference(older) + "\nRUNTIME_PUBLIC_URL=http://" + address +
			"\nRUNTIME_DATABASE_PASSWORD=compose-password\nRUNTIME_SETUP_TOKEN=" + controltest.SetupToken + "\n",
		"compose.override.yaml": fmt.Sprintf(`services:
  server:
    ports: !override ["%s:8080"]
    volumes: ["./releases:%s:ro"%s
  server-updater:
    image: %s-updater
    environment:
      RUNTIME_UPDATER_HEALTH_LIMIT: 40s
    volumes: ["./releases:/var/lib/runtime/updater/releases:ro"]
`, address, shared, cmp.Or(key, "]"), name),
	} {
		if err := os.WriteFile(filepath.Join(installed.directory, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := installed.command("logs", "--no-color", "--tail", "60", "server", "server-updater").CombinedOutput()

			t.Logf("%s", logs)
		}

		discard("rm", "--force", "--volumes", name+"-server-1", name+"-server-1-previous")

		if output, err := installed.command("down", "--volumes", "--timeout", "5").CombinedOutput(); err != nil {
			t.Errorf("the project was left behind: %v\n%s", err, output)
		}
	})

	installed.compose(t, "up", "--detach")

	ready := func() bool {
		response, err := http.Get("http://" + address + "/readyz")

		if err != nil {
			return false
		}

		_ = response.Body.Close()

		return response.StatusCode == http.StatusNoContent
	}

	until(t, "the server is ready", ready)

	control := &controltest.Control{URL: "http://" + address}
	admin := control.Setup(t)

	controltest.Tenant(t, admin, "kept")

	// settled proves what an operator finds after an update, and that their own tool changes nothing about it.
	settled := func(t *testing.T, version string, further string) {
		t.Helper()

		content, err := os.ReadFile(filepath.Join(installed.directory, ".env"))

		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(content), "\nRUNTIME_SERVER_IMAGE="+reference(version)+"\n") ||
			!strings.HasPrefix(string(content), "# Kept by the operator.\n") {
			t.Errorf(".env does not name version %s:\n%s", version, content)
		}

		for _, moment := range []string{"after the update", "after docker compose up"} {
			if moment != "after the update" {
				installed.compose(t, "up", "--detach")
			}

			until(t, "the server is ready "+moment, ready)

			container := installed.server(t)

			if container != name+"-server-1" {
				t.Fatalf("%s: the containers of the server are %q", moment, container)
			}

			if found := docker(t, "exec", container, "/usr/local/bin/runtime-server", "version"); found != version {
				t.Errorf("%s: the server is version %s, want %s", moment, found, version)
			}

			const limits = "{{.HostConfig.ReadonlyRootfs}} {{.HostConfig.CapDrop}} {{.HostConfig.SecurityOpt}} {{.Config.User}}"

			if found := docker(t, "inspect", "--format", limits, container); found !=
				"true [ALL] [no-new-privileges:true] 65532:65532" {
				t.Errorf("%s: the container has other limits: %s", moment, found)
			}
		}

		if found := installed.query(t, "SELECT to_regclass('update_further') IS NULL, count(*) FROM workspaces"); found !=
			further+"|1" {
			t.Errorf("the database holds %q after version %s", found, version)
		}
	}

	replace := func(t *testing.T, version string) generated.UpdateRun {
		t.Helper()

		controltest.Expect[generated.UpdateOverview](t, admin, 200, http.MethodPost, "/updates/checks", nil)

		var plan generated.UpdatePlan
		var blocked string

		defer func() {
			if t.Failed() && blocked != "" {
				t.Logf("the last blocker: %s", blocked)
			}
		}()

		until(t, "the updater is known", func() bool {
			plan = controltest.Expect[generated.UpdatePlan](
				t, admin, 200, http.MethodPost, "/updates/preview", map[string]any{"version": version},
			)

			if len(plan.Blockers) > 0 {
				blocked = plan.Blockers[0].Message
			}

			return len(plan.Blockers) == 0
		})

		if plan.PendingMigrations == 0 || plan.DatabaseBytes == nil {
			t.Errorf("the plan does not announce the migrations and the copy: %+v", plan)
		}

		run := controltest.Expect[generated.UpdateRun](t, admin, 202, http.MethodPost, "/updates/runs", map[string]any{
			"version": version, "digest": plan.Digest,
		})

		path := "http://" + address + "/api/v1/updates/runs/" + run.ID.String()

		// The server is away for a part of this time, so its silence is not a failure.
		until(t, "the run with "+version+" ends", func() bool {
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)

			if err != nil {
				t.Fatal(err)
			}

			admin.Authorise(request)

			response, err := http.DefaultClient.Do(request)

			if err != nil {
				return false
			}

			defer func() { _ = response.Body.Close() }()

			if response.StatusCode != http.StatusOK {
				return false
			}

			// A second request for the same run could meet the server as it stops. An answer can also break off then.
			var current generated.UpdateRun

			if err := json.NewDecoder(response.Body).Decode(&current); err != nil {
				return false
			}

			run = current

			return run.FinishedAt != nil
		})

		return run
	}

	if run := replace(t, newer); run.State != generated.UpdateRunSucceeded {
		t.Fatalf("the update ended with %+v, server %+v", run, run.Server)
	}

	settled(t, newer, "t")

	for version, code := range map[string]string{wrong: "migration_failed", sick: "unhealthy"} {
		run := replace(t, version)

		if run.State != generated.UpdateRunFailed || run.Server == nil ||
			run.Server.State != generated.UpdateResultRestored || run.Code == nil || *run.Code != code {
			t.Fatalf("the update to %s ended with %+v, server %+v", version, run, run.Server)
		}

		if remedy := run.Server.Remedy; remedy == nil || !remedy.Automatic || len(remedy.Instructions) == 0 {
			t.Errorf("the restored run does not say what to do next: %+v", remedy)
		}

		settled(t, newer, "t")
	}

	t.Run("on the network of its host", func(t *testing.T) { replaceOnHost(t, name, releases, reference) })

	if runtime.GOOS == "linux" {
		if info, err := os.Stat(filepath.Join(installed.directory, ".env")); err != nil || info.Mode().Perm() != 0o644 {
			t.Errorf("the mode of .env changed: %v %v", info, err)
		}
	}
}

// replaceOnHost updates a server that Ansible or another tool installed with a definition of its own: on the network
// of the machine, with limits, with a database that Compose does not manage, and with .env in a separate directory.
// Only other containers reach such a server on every system, so this asks the updater through its directory.
func replaceOnHost(t *testing.T, name string, releases string, reference func(string) string) {
	t.Helper()

	port := 25000 + os.Getpid()%1000
	database := name + "-database"
	address := fmt.Sprintf("127.0.0.1:%d", port+1000)
	installed := &installation{
		directory: t.TempDir(), project: name + "-host",
		flags: []string{
			"--project-name", name + "-host", "--env-file", "updater-project/.env", "--file", "compose.yml",
			"--profile", "updates",
		},
	}

	// The narrowest access with which a copy can be made and compared, as the guide of updates describes it.
	const access = "local all all trust\n" +
		"host runtime runtime 127.0.0.1/32 scram-sha-256\n" +
		"host postgres runtime 127.0.0.1/32 scram-sha-256\n" +
		"host \"/^runtime_update_[0-9]{14}$\" runtime 127.0.0.1/32 scram-sha-256\n"

	rules := filepath.Join(installed.directory, "pg_hba.conf")

	if err := os.WriteFile(rules, []byte(access), 0o644); err != nil {
		t.Fatal(err)
	}

	docker(t, "run", "--detach", "--name", database, "--network", "host", "--env", "POSTGRES_USER=runtime",
		"--env", "POSTGRES_PASSWORD=host-password", "--volume", rules+":/etc/postgresql/pg_hba.conf:ro",
		"postgres:18-alpine", "-c", "listen_addresses=127.0.0.1", "-c", fmt.Sprintf("port=%d", port),
		"-c", "hba_file=/etc/postgresql/pg_hba.conf")

	t.Cleanup(func() { discard("rm", "--force", "--volumes", database) })

	label := installed.project + "-server"

	for file, content := range map[string]string{
		"master.key": base64.StdEncoding.EncodeToString(make([]byte, 32)) + "\n",
		"server.env": fmt.Sprintf("RUNTIME_DATABASE_URL=postgres://runtime:host-password@127.0.0.1:%d/runtime?"+
			"sslmode=disable&pool_max_conns=20&connect_timeout=10\nRUNTIME_PUBLIC_URL=https://runtime.example.com\n"+
			"RUNTIME_LISTEN=%s\nRUNTIME_MASTER_KEY_FILE=/run/secrets/master-key\n"+
			"RUNTIME_UPDATE_DIRECTORY=/var/lib/runtime/updates\n", port, address),
		"updater-project/.env": "RUNTIME_VERSION=" + older + "\nRUNTIME_SERVER_IMAGE=" + reference(older) + "\n",
		"compose.yml": fmt.Sprintf(`services:
  server:
    image: "${RUNTIME_SERVER_IMAGE:-%[1]s}"
    labels: {com.vontask.runtime.updater: %[2]s}
    restart: unless-stopped
    network_mode: host
    user: "65532:65532"
    env_file: [server.env]
    volumes:
      - ./master.key:/run/secrets/master-key:ro
      - server-requests:/var/lib/runtime/updates/requests
      - server-status:/var/lib/runtime/updates/status:ro
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 1g
    memswap_limit: 1g
    pids_limit: 256
    logging: {options: {max-size: 10m, max-file: '3'}}
  server-updater:
    image: %[3]s-updater
    profiles: [updates]
    restart: unless-stopped
    command: [server]
    environment:
      RUNTIME_UPDATER_CONTAINER: %[2]s
      RUNTIME_UPDATER_SETTINGS: /project/.env
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - ./updater-project:/project
      - %[4]s:/var/lib/runtime/updater/releases:ro
      - server-updater:/var/lib/runtime/updater
      - server-requests:/var/lib/runtime/updates/requests
      - server-status:/var/lib/runtime/updates/status
    read_only: true
    cap_drop: [ALL]
    cap_add: [CHOWN, DAC_OVERRIDE, FOWNER]
    security_opt: ["no-new-privileges:true"]
volumes: {server-requests: {}, server-status: {}, server-updater: {}}
`, reference(older), label, name, filepath.ToSlash(releases)),
	} {
		path := filepath.Join(installed.directory, filepath.FromSlash(file))

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := installed.command("logs", "--no-color", "--tail", "40").CombinedOutput()

			t.Logf("%s", logs)
		}

		discard("rm", "--force", "--volumes", label+"-1", label+"-1-previous")

		if output, err := installed.command("down", "--volumes", "--timeout", "5").CombinedOutput(); err != nil {
			t.Errorf("the project was left behind: %v\n%s", err, output)
		}
	})

	until(t, "the database accepts connections", func() bool {
		return exec.CommandContext(t.Context(), "docker", "exec", database, "pg_isready", "--quiet", "--host", "127.0.0.1",
			"--port", fmt.Sprint(port), "--dbname", "runtime").Run() == nil
	})

	installed.compose(t, "up", "--detach", "--wait")

	check := func(t *testing.T, version string) {
		t.Helper()

		until(t, "the server is ready", func() bool {
			return exec.CommandContext(t.Context(), "docker", "run", "--rm", "--network", "host", workload,
				"wget", "-q", "-O", "-", "http://"+address+"/readyz").Run() == nil
		})

		if container := installed.server(t); container != label+"-1" {
			t.Fatalf("the containers of the server are %q", container)
		}

		if found := docker(t, "exec", label+"-1", "/usr/local/bin/runtime-server", "version"); found != version {
			t.Errorf("the server is version %s, want %s", found, version)
		}

		const limits = "{{.HostConfig.NetworkMode}} {{.HostConfig.Memory}} {{.HostConfig.PidsLimit}} " +
			"{{.HostConfig.ReadonlyRootfs}} {{.HostConfig.CapDrop}} {{.Config.User}}"

		if found := docker(t, "inspect", "--format", limits, label+"-1"); found !=
			"host 1073741824 256 true [ALL] 65532:65532" {
			t.Errorf("the container has other limits: %s", found)
		}

		content, err := os.ReadFile(filepath.Join(installed.directory, "updater-project", ".env"))

		if err != nil || !strings.Contains(string(content), "\nRUNTIME_SERVER_IMAGE="+reference(version)+"\n") {
			t.Errorf(".env does not name version %s: %v\n%s", version, err, content)
		}
	}

	check(t, older)

	for _, step := range []struct {
		version string
		state   update.State
	}{{newer, update.StateSucceeded}, {wrong, update.StateRestored}} {
		request, err := json.Marshal(update.Request{
			ID: uuid.NewString(), Version: step.version, Snapshot: update.SnapshotAutomatic,
		})

		if err != nil {
			t.Fatal(err)
		}

		// A rename as in the server, because the updater must never read a part of a request.
		docker(t, "run", "--rm", "--user", "65532:65532", "--volume", installed.project+"_server-requests:/requests",
			"--env", "REQUEST="+string(request), workload, "sh", "-c",
			`printf %s "$REQUEST" > /requests/.new && mv /requests/.new /requests/request.json`)

		var status update.Status

		until(t, "the replacement with "+step.version+" ends", func() bool {
			content := docker(t, "run", "--rm", "--volume", installed.project+"_server-status:/status:ro", workload,
				"sh", "-c", "cat /status/status.json")

			if err := json.Unmarshal([]byte(content), &status); err != nil {
				t.Fatal(err)
			}

			return status.Replacement != nil && status.Replacement.Version == step.version && status.Replacement.Ended()
		})

		if status.Replacement.State != step.state {
			t.Fatalf("the replacement with %s ended with %+v", step.version, status.Replacement)
		}

		check(t, newer)

		// A service manager stops and starts the project like this, for example when the machine restarts.
		installed.compose(t, "stop")
		installed.compose(t, "up", "--detach", "--wait")

		check(t, newer)
	}
}
