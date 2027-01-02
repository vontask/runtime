package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/databasetest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/metrics"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/extension"
	"github.com/vontask/runtime/internal/recovery"
)

const recoveryVersion = "1.5.0"

// vaulted is an installation that backs itself up into a directory.
type vaulted struct {
	control *controltest.Control
	root    *controltest.Caller
	prefix  string
	space   generated.Workspace

	// public and private are the recovery key. Only the test knows the private part.
	public, private string

	master    []byte
	assets    string
	directory string
}

func newVaulted(t *testing.T, options ...func(*settings.Settings)) *vaulted {
	t.Helper()

	private, public, err := recovery.Generate()

	if err != nil {
		t.Fatal(err)
	}

	site := &vaulted{
		public: public, private: private, master: bytes.Repeat([]byte{7}, 32), assets: t.TempDir(), directory: t.TempDir(),
	}

	// The configuration in a backup comes from the environment of the server.
	t.Setenv("RUNTIME_ASSET_DIRECTORY", site.assets)
	t.Setenv("RUNTIME_PUBLIC_URL", "https://original.example.com")

	configure := func(configured *settings.Settings) {
		configured.Updates.Version = recoveryVersion
		configured.Assets.Directory = site.assets
		configured.Masters = func() ([][]byte, error) { return [][]byte{site.master}, nil }
		configured.Recovery = settings.Recovery{Recipients: []string{public}, Directory: site.directory}
		configured.RecoveriesPollInterval = 50 * time.Millisecond
	}

	site.control = controltest.Start(t, append([]func(*settings.Settings){configure}, options...)...)
	site.control.Seeds().Add(private)
	site.root = site.control.Setup(t)
	site.space, site.prefix = controltest.Tenant(t, site.root, "main")

	return site
}

// upload stores an asset through the API.
func (site *vaulted) upload(t *testing.T, name string, content []byte) generated.AssetVersion {
	t.Helper()

	sum := sha256.Sum256(content)
	begun := create[generated.Upload](t, site.root, site.prefix+"/uploads", object{
		"scopeId": site.space.RootScopeID, "name": name, "digest": hex.EncodeToString(sum[:]), "size": len(content),
	})
	path := site.prefix + "/uploads/" + begun.ID.String()

	request, err := http.NewRequestWithContext(
		t.Context(), put, site.root.URL+"/api/v1"+path+"/content?offset=0", bytes.NewReader(content),
	)

	if err != nil {
		t.Fatal(err)
	}

	site.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	defer response.Body.Close()

	if response.StatusCode >= 300 {
		t.Fatalf("upload: %d", response.StatusCode)
	}

	return create[generated.AssetVersion](t, site.root, path+"/complete", nil)
}

// backUp starts a backup to every destination and waits until all have ended.
func (site *vaulted) backUp(t *testing.T) []generated.RecoveryRun {
	t.Helper()

	started := controltest.Expect[generated.RecoveryRunList](
		t, site.root, http.StatusAccepted, post, "/recovery/backups", nil,
	)

	return site.await(t, started.Items)
}

func (site *vaulted) await(t *testing.T, started []generated.RecoveryRun) []generated.RecoveryRun {
	t.Helper()

	var ended []generated.RecoveryRun

	eventually(t, "the end of every backup", func() bool {
		ended = nil

		for _, run := range read[generated.RecoveryRunPage](t, site.root, "/recovery/backups").Items {
			wanted := slices.ContainsFunc(started, func(other generated.RecoveryRun) bool { return other.ID == run.ID })

			if wanted && run.FinishedAt != nil {
				ended = append(ended, run)
			}
		}

		return len(ended) == len(started)
	})

	return ended
}

func (site *vaulted) succeed(t *testing.T) generated.RecoveryRun {
	t.Helper()

	run := site.backUp(t)[0]

	if run.State != generated.RecoveryRunSucceeded || run.Code != nil {
		t.Fatalf("backup: %s %q\n%s", run.State, text(run.Code), site.control.Logs)
	}

	return run
}

func (site *vaulted) manifests(t *testing.T) []string {
	t.Helper()

	return manifestsIn(t, site.directory)
}

func manifestsIn(t *testing.T, directory string) []string {
	t.Helper()

	found, err := filepath.Glob(filepath.Join(directory, "objects", "*", "backups", "*.json"))

	if err != nil {
		t.Fatal(err)
	}

	return found
}

func text(pointer *string) string {
	if pointer == nil {
		return ""
	}

	return *pointer
}

var buildServer = sync.OnceValues(func() (string, error) {
	directory, err := os.MkdirTemp("", "runtime-server-")

	if err != nil {
		return "", err
	}

	binary := filepath.Join(directory, "runtime-server.exe")
	output, err := exec.Command("go", "build", "-o", binary, "../../../cmd/runtime-server").CombinedOutput()

	if err != nil {
		return "", fmt.Errorf("%w: %s", err, output)
	}

	return binary, nil
})

// prepareCommand returns runtime-server recovery with nothing but the given settings.
func prepareCommand(t *testing.T, input string, variables map[string]string, arguments ...string) *exec.Cmd {
	t.Helper()

	binary, err := buildServer()

	if err != nil {
		t.Fatal(err)
	}

	program := exec.CommandContext(t.Context(), binary, append([]string{"recovery"}, arguments...)...)
	program.Stdin = strings.NewReader(input)

	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "RUNTIME_") {
			program.Env = append(program.Env, variable)
		}
	}

	for name, value := range variables {
		program.Env = append(program.Env, name+"="+value)
	}

	return program
}

func runCommand(t *testing.T, input string, variables map[string]string, arguments ...string) string {
	t.Helper()

	output, err := prepareCommand(t, input, variables, arguments...).CombinedOutput()

	if err != nil {
		t.Fatalf("%v: %v\n%s", arguments, err, output)
	}

	return string(output)
}

func refuseCommand(t *testing.T, words string, input string, variables map[string]string, arguments ...string) {
	t.Helper()

	output, err := prepareCommand(t, input, variables, arguments...).CombinedOutput()

	if err == nil || !strings.Contains(string(output), words) {
		t.Fatalf("%v should fail with %q: %v\n%s", arguments, words, err, output)
	}

	if input != "" && strings.Contains(string(output), input) {
		t.Fatalf("%v printed the recovery key", arguments[0])
	}
}

// emptyDatabase returns a database as a new PostgreSQL server has it.
func emptyDatabase(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()

	address := databasetest.Address(t)
	pool := databasetest.Connect(t, address)

	if _, err := pool.Exec(t.Context(), "DROP SCHEMA public CASCADE; CREATE SCHEMA public"); err != nil {
		t.Fatal(err)
	}

	return address, pool
}

// filesIn returns the files of a directory whose path contains a fragment.
func filesIn(t *testing.T, directory string, fragment string) []string {
	t.Helper()

	var found []string

	err := filepath.Walk(directory, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.Contains(filepath.ToSlash(path), fragment) {
			found = append(found, path)
		}

		return err
	})

	if err != nil || len(found) == 0 {
		t.Fatalf("no file with %s: %v", fragment, err)
	}

	return found
}

// replaceFile changes what a destination holds. Without content, the file is gone.
func replaceFile(t *testing.T, name string, content []byte) {
	t.Helper()

	_ = os.Chmod(name, 0o600)

	if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	if content == nil {
		return
	}

	if err := os.WriteFile(name, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, name string, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestRecoveryRestoresEverythingOntoAFreshInstallation(t *testing.T) {
	fake := &assettest.Fake{}
	remote := fake.Serve(t)
	remote.Prefix = "offsite"

	site := newVaulted(t, func(configured *settings.Settings) { configured.Recovery.Remote = &remote })

	// An extension with a backend and a secret setting of its own.
	extensionInstallOK(t, site.root, buildExtensionArchive(t, &extension.Manifest{
		API: extension.APIVersion, ID: "acme/dispatch", Name: "Dispatch plugin", Version: "1.0.0",
		Kind: extension.KindPlugin, Runtime: ">=1.0.0 <2.0.0", Publisher: extension.Publisher{Name: "Acme Pty Ltd"},
		Description: "Recovery tests.", Backend: "backend.wasm",
		Settings: map[string]extension.Setting{"apiToken": {Type: extension.SettingString, Secret: true}},
		Requests: &extension.Requests{Permissions: []string{"config.read", "instance.read"}},
	}, map[string][]byte{"backend.wasm": dispatchGuest(t), "dashboard/index.html": []byte("<!doctype html>")}), true)

	activation := create[generated.ExtensionActivation](t, site.root, site.prefix+"/extensions/activations", object{
		"packageId": "acme/dispatch", "version": "1.0.0",
	})
	activation = approvePendingApprovals(t, site.root, site.prefix, activation.ID)

	activated := site.prefix + "/extensions/activations/" + activation.ID.String()
	current := read[generated.ExtensionActivation](t, site.root, activated)

	succeed(t, site.root, http.StatusOK, put, activated+"/settings", object{
		"revision": current.Revision, "values": object{"apiToken": "plugin-secret-7f31"},
	})

	secret := create[generated.Secret](t, site.root, site.prefix+"/secrets", object{
		"scopeId": site.space.RootScopeID, "name": "database", "value": "stored-secret-91ac",
	})

	content := bytes.Repeat([]byte("a large plugin "), 3<<20/15)
	version := site.upload(t, "plugin.jar", content)

	// The first backup sends every asset to both destinations.
	for _, done := range site.backUp(t) {
		if done.State != generated.RecoveryRunSucceeded || *done.SentAssets != 1 || *done.Assets != 1 {
			t.Fatalf("first backup to %s: %s %q\n%s", done.Destination, done.State, text(done.Code), site.control.Logs)
		}
	}

	// The second sends only what is new.
	added := site.upload(t, "small.jar", []byte("another asset"))

	for _, done := range site.backUp(t) {
		if done.State != generated.RecoveryRunSucceeded || *done.SentAssets != 1 || *done.RepairedAssets != 0 {
			t.Fatalf("second backup to %s: %s %q\n%s", done.Destination, done.State, text(done.Code), site.control.Logs)
		}
	}

	overview := read[generated.RecoveryOverview](t, site.root, "/recovery")

	if overview.Signer == nil || len(overview.Destinations) != 2 {
		t.Fatalf("overview: %+v", overview)
	}

	signer := *overview.Signer
	sum := sha256.Sum256(content)

	// Nothing at the destination is readable, and no name discloses a digest.
	for _, name := range filesIn(t, site.directory, "") {
		if strings.Contains(name, hex.EncodeToString(sum[:])) {
			t.Errorf("%s discloses the digest of an asset", name)
		}

		stored, err := os.ReadFile(name)

		if err != nil {
			t.Fatal(err)
		}

		for _, plain := range []string{"stored-secret-91ac", "a large plugin", "root@example.com", "original.example.com"} {
			if bytes.Contains(stored, []byte(plain)) {
				t.Errorf("%s contains %q", name, plain)
			}
		}
	}

	// The original server, its database, and its assets are destroyed.
	site.control.Stop()

	if err := os.RemoveAll(site.assets); err != nil {
		t.Fatal(err)
	}

	if _, err := site.control.Pool.Exec(t.Context(), "TRUNCATE secrets, asset_objects, users CASCADE"); err != nil {
		t.Fatal(err)
	}

	bucket := map[string]string{
		"RUNTIME_RECOVERY_S3_BUCKET": remote.Bucket, "RUNTIME_RECOVERY_S3_ENDPOINT": remote.Endpoint,
		"RUNTIME_RECOVERY_S3_PREFIX": remote.Prefix, "RUNTIME_RECOVERY_S3_ACCESS_KEY_ID": remote.Identifier,
		"RUNTIME_RECOVERY_S3_SECRET_KEY_FILE": writeFile(t, "secret", remote.Secret),
		"RUNTIME_RECOVERY_S3_PATH_STYLE":      "true",
	}

	for name, source := range map[string]struct {
		from      string
		variables map[string]string
	}{"directory": {site.directory, map[string]string{}}, "bucket": {"s3", bucket}} {
		t.Run(name, func(t *testing.T) {
			address, pool := emptyDatabase(t)
			target := t.TempDir()
			variables := maps.Clone(source.variables)
			variables["RUNTIME_DATABASE_URL"], variables["RUNTIME_ASSET_DIRECTORY"] = address, target

			if listed := runCommand(t, "", variables, "list", "--from", source.from); strings.Count(listed, signer) != 2 {
				t.Fatalf("list: %s", listed)
			}

			checked := runCommand(
				t, site.private, variables, "verify", "--from", source.from, "--signer", signer, "--identity-file", "-",
			)

			if !strings.Contains(checked, "every asset matches") {
				t.Fatalf("verify: %s", checked)
			}

			output := filepath.Join(t.TempDir(), "configuration")

			runCommand(
				t, site.private, variables, "extract", "--from", source.from, "--identity-file", "-", "--output", output,
			)

			master, err := os.ReadFile(filepath.Join(output, "master.key"))

			if err != nil {
				t.Fatal(err)
			}

			environment, err := os.ReadFile(filepath.Join(output, "environment"))

			if err != nil || !strings.Contains(string(environment), "RUNTIME_PUBLIC_URL='https://original.example.com'") {
				t.Fatalf("environment: %s %v", environment, err)
			}

			variables["RUNTIME_MASTER_KEY_FILE"] = filepath.Join(output, "master.key")

			restored := runCommand(
				t, site.private, variables, "restore", "--from", source.from, "--identity-file", "-", "--signer", signer,
			)

			if !strings.Contains(restored, "has to sign in again") || strings.Contains(restored, "lacks a master key") {
				t.Fatalf("restore: %s", restored)
			}

			// A second restoration must not touch what exists now.
			refuseCommand(
				t, "the database is not empty", site.private, variables, "restore", "--from", source.from,
				"--identity-file", "-",
			)

			key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(master)))

			if err != nil {
				t.Fatal(err)
			}

			control := controltest.Serve(t, pool, func(configured *settings.Settings) {
				configured.Updates.Version = recoveryVersion
				configured.Assets.Directory = target
				configured.Masters = func() ([][]byte, error) { return [][]byte{key}, nil }
			})

			// The session of the original is over, and the password still works.
			if status := control.Adopt(site.root).Send(t, get, "/me", nil).Status; status != http.StatusUnauthorized {
				t.Fatalf("an old session returned %d", status)
			}

			root := control.Enter(t, "root@example.com")
			revealed := root.Send(t, post, site.prefix+"/secrets/"+secret.ID.String()+"/versions/1/reveal", nil)

			if !strings.Contains(string(revealed.Body), "stored-secret-91ac") {
				t.Fatalf("the secret does not decrypt: %d %s", revealed.Status, revealed.Body)
			}

			reply := callPluginBackend(t, root, site.prefix, activation.ID, object{"method": "POST /secret"})

			if reply["secret"] != "plugin-secret-7f31" {
				t.Fatalf("the extension does not run with its secret: %v", reply)
			}

			for id, expected := range map[uuid.UUID][]byte{
				version.AssetID: content, added.AssetID: []byte("another asset"),
			} {
				got := root.Send(t, get, site.prefix+"/assets/"+id.String()+"/versions/1/content", nil)

				if got.Status != http.StatusOK || !bytes.Equal(got.Body, expected) {
					t.Fatalf("asset %s: %d with %d bytes", id, got.Status, len(got.Body))
				}
			}

			after := read[generated.RecoveryOverview](t, root, "/recovery")

			if after.RestoredAt == nil || after.Settings.Mode != generated.RecoveryDisabled {
				t.Fatalf("overview after the recovery: %+v", after)
			}

			// The restored server goes on: it stores new secrets and continues its audit log.
			create[generated.Secret](t, root, site.prefix+"/secrets", object{
				"scopeId": site.space.RootScopeID, "name": "later", "value": "later-secret-55d0",
			})

			eventually(t, "the audit log continues", func() bool {
				return count(t, control, "SELECT count(*) FROM audit_queue") == 0
			})
		})
	}
}

func TestRecoveryRefusesWhatItCannotRestore(t *testing.T) {
	site := newVaulted(t)

	site.upload(t, "plugin.jar", bytes.Repeat([]byte("plugin"), 1000))

	done := site.succeed(t)
	address, pool := emptyDatabase(t)
	variables := map[string]string{"RUNTIME_DATABASE_URL": address, "RUNTIME_ASSET_DIRECTORY": t.TempDir()}

	with := func(name string, extra ...string) []string {
		return append([]string{name, "--from", site.directory, "--identity-file", "-"}, extra...)
	}

	other, _, err := recovery.Generate()

	if err != nil {
		t.Fatal(err)
	}

	stranger := strings.Repeat("0", 64)

	refuseCommand(t, "does not open the backup", other, variables, with("restore")...)
	refuseCommand(t, "no such backup", site.private, variables, with("restore", "--signer", stranger)...)
	refuseCommand(t, "never pass a recovery key", "", variables, "verify", "--identity-file", site.private)

	stored := filesIn(t, site.directory, "/assets/")[0]
	intact, err := os.ReadFile(stored)

	if err != nil {
		t.Fatal(err)
	}

	damaged := bytes.Clone(intact)
	damaged[len(damaged)/2] ^= 1

	// A damaged object is found without the recovery key.
	replaceFile(t, stored, damaged)
	refuseCommand(t, "1 of 3 objects are missing or damaged", "", nil, "verify", "--from", site.directory)
	refuseCommand(t, "can be repeated", site.private, variables, with("restore")...)

	// The interrupted restoration keeps a server from starting on half a backup.
	var marked bool

	err = pool.QueryRow(t.Context(), "SELECT to_regclass('recovery_restoration') IS NOT NULL").Scan(&marked)

	if err != nil || !marked {
		t.Fatalf("the interrupted restoration left no mark: %v", err)
	}

	replaceFile(t, stored, nil)
	refuseCommand(t, "1 of 3 objects are missing or damaged", "", nil, "verify", "--from", site.directory)

	// The next backup notices the gap and sends the asset again.
	if repaired := site.succeed(t); *repaired.RepairedAssets != 1 {
		t.Fatalf("repaired assets: %d", *repaired.RepairedAssets)
	}

	// The same restoration succeeds once the object is back, and another one needs force.
	replaceFile(t, stored, intact)
	runCommand(t, site.private, variables, with("restore", "--backup", done.BackupID.String())...)
	refuseCommand(t, "the database is not empty", site.private, variables, with("restore")...)
	runCommand(t, site.private, variables, with("restore", "--force")...)
}

func TestFailedBackupsKeepEarlierOnes(t *testing.T) {
	site := newVaulted(t)

	body := object{
		"revision": 0, "mode": "managed", "schedule": "0 3 * * 0", "timeZone": "Australia/Sydney", "keep": 2,
		"overdueHours": 24,
	}

	overview := controltest.Expect[generated.RecoveryOverview](t, site.root, http.StatusOK, put, "/recovery/settings", body)

	if overview.Settings.NextRunAt == nil || overview.Overdue {
		t.Fatalf("settings: %+v", overview)
	}

	refuse(t, site.root, "recovery_settings_changed", put, "/recovery/settings", body)
	site.upload(t, "plugin.jar", []byte("original content"))

	for range 3 {
		site.succeed(t)
	}

	kept := site.manifests(t)

	if len(kept) != 2 {
		t.Fatalf("%d backups after three successes with two to keep", len(kept))
	}

	// A live asset that no longer matches its digest would make the backup incomplete.
	content := "content that gets damaged"

	site.upload(t, "other.jar", []byte(content))

	var key string

	err := site.control.Pool.QueryRow(t.Context(), "SELECT key FROM asset_objects WHERE size = $1", len(content)).Scan(&key)

	if err != nil {
		t.Fatal(err)
	}

	replaceFile(t, filepath.Join(site.assets, "objects", filepath.FromSlash(key)), []byte(strings.ToUpper(content)))

	for range 3 {
		failed := site.backUp(t)[0]

		if failed.State != generated.RecoveryRunFailed || text(failed.Code) != "asset_damaged" {
			t.Fatalf("a backup of a damaged asset: %s %q", failed.State, text(failed.Code))
		}
	}

	if !slices.Equal(kept, site.manifests(t)) {
		t.Fatal("failed backups changed which backups exist")
	}

	runCommand(t, site.private, nil, "verify", "--from", site.directory, "--identity-file", "-")

	overview = read[generated.RecoveryOverview](t, site.root, "/recovery")

	if !slices.ContainsFunc(overview.Notices, func(notice generated.RecoveryNotice) bool {
		return notice.Code == "backup_failed"
	}) {
		t.Fatalf("notices: %+v", overview.Notices)
	}

	announced := count(t, site.control, "SELECT count(*) FROM events WHERE type = 'runtime.backup_failed'")
	recorded := count(t, site.control, "SELECT count(*) FROM audits WHERE action = 'recovery.finished' AND outcome = 'failed'")

	if announced != 3 || recorded != 3 {
		t.Fatalf("%d events and %d audit records for three failures", announced, recorded)
	}

	// A destination that vanished, such as a disk that is not mounted, is not created anew.
	if err := os.Rename(site.directory, site.directory+"-away"); err != nil {
		t.Fatal(err)
	}

	if failed := site.backUp(t)[0]; text(failed.Code) != "destination_missing" {
		t.Fatalf("a missing destination: %s %q", failed.State, text(failed.Code))
	}

	if _, err := os.Stat(site.directory); err == nil {
		t.Fatal("the missing destination was created")
	}
}

func TestInterruptedBackupsContinueWithoutSendingAssetsAgain(t *testing.T) {
	site := newVaulted(t)

	site.upload(t, "plugin.jar", bytes.Repeat([]byte("plugin"), 1000))

	first := site.succeed(t)
	stored := filesIn(t, site.directory, "/assets/")[0]
	content, err := os.ReadFile(stored)

	if err != nil {
		t.Fatal(err)
	}

	relative, err := filepath.Rel(filepath.Join(site.directory, "objects"), stored)

	if err != nil {
		t.Fatal(err)
	}

	// The process died after it had sent the asset and before the manifest, so nobody renews the lease.
	replaceFile(t, site.manifests(t)[0], nil)

	sum := sha256.Sum256(content)

	_, err = site.control.Pool.Exec(
		t.Context(), "INSERT INTO recovery_objects VALUES ('local', $1, $2, $3)", filepath.ToSlash(relative), len(content),
		hex.EncodeToString(sum[:]),
	)

	if err != nil {
		t.Fatal(err)
	}

	_, err = site.control.Pool.Exec(t.Context(), `
		UPDATE recovery_runs SET state = 'running', finished_at = NULL, lease_id = gen_random_uuid(),
			leased_until = now() - interval '1 second', started_at = now() - interval '1 hour' WHERE id = $1`, first.ID)

	if err != nil {
		t.Fatal(err)
	}

	again := site.await(t, []generated.RecoveryRun{first})[0]

	if again.State != generated.RecoveryRunSucceeded || *again.BackupID == *first.BackupID || *again.SentAssets != 0 {
		t.Fatalf("the repeated backup: %s, %d assets sent", again.State, *again.SentAssets)
	}

	runCommand(t, site.private, nil, "verify", "--from", site.directory, "--identity-file", "-")
}

func TestScheduledBackupsRunWithoutACaller(t *testing.T) {
	site := newVaulted(t)

	controltest.Expect[any](t, site.root, http.StatusOK, put, "/recovery/settings", object{
		"revision": 0, "mode": "managed", "schedule": "0 3 * * 0", "timeZone": "UTC", "keep": 3, "overdueHours": 192,
	})

	_, err := site.control.Pool.Exec(t.Context(), "UPDATE recovery_settings SET next_run_at = now() - interval '3 weeks'")

	if err != nil {
		t.Fatal(err)
	}

	eventually(t, "the missed backup", func() bool { return len(site.manifests(t)) == 1 })
	eventually(t, "its result", func() bool {
		items := read[generated.RecoveryRunPage](t, site.root, "/recovery/backups").Items

		return len(items) == 1 && items[0].Cause == generated.RecoveryCauseSchedule && items[0].FinishedAt != nil
	})
}

func TestOverdueBackupsWarnOnceUntilOneSucceeds(t *testing.T) {
	site := newVaulted(t)

	controltest.Expect[any](t, site.root, http.StatusOK, put, "/recovery/settings", object{
		"revision": 0, "mode": "external", "schedule": "0 3 * * 0", "timeZone": "UTC", "keep": 3, "overdueHours": 24,
	})

	_, err := site.control.Pool.Exec(t.Context(), "UPDATE recovery_settings SET enabled_at = now() - interval '2 days'")

	if err != nil {
		t.Fatal(err)
	}

	overdue := func(expected bool) func() bool {
		return func() bool {
			overview := read[generated.RecoveryOverview](t, site.root, "/recovery")

			return overview.Overdue == expected && (overview.OverdueSince != nil) == expected
		}
	}

	eventually(t, "the warning", overdue(true))

	// Several looks at the schedule announce it only once.
	time.Sleep(300 * time.Millisecond)

	announced := count(t, site.control, "SELECT count(*) FROM events WHERE type = 'runtime.backup_overdue'")
	recorded := count(t, site.control, "SELECT count(*) FROM audits WHERE action = 'recovery.overdue'")

	if announced != 1 || recorded != 1 {
		t.Fatalf("%d events and %d audit records", announced, recorded)
	}

	registry := prometheus.NewRegistry()

	registry.MustRegister(metrics.NewInventory(site.control.Pool, slog.New(slog.DiscardHandler)))

	page := httptest.NewRecorder()

	promhttp.HandlerFor(registry, promhttp.HandlerOpts{}).ServeHTTP(page, httptest.NewRequest(get, "/", nil))

	if !strings.Contains(page.Body.String(), "runtime_recovery_overdue 1\n") {
		t.Fatalf("the metrics do not show the overdue backup:\n%s", page.Body)
	}

	// A reported failure changes nothing, and a reported success ends the warning.
	failed := controltest.Expect[generated.RecoveryRun](t, site.root, http.StatusCreated, post, "/recovery/reports",
		object{"outcome": "failed", "message": "The disk is full."})

	if failed.State != generated.RecoveryRunFailed || !overdue(true)() {
		t.Fatalf("after a reported failure: %+v", failed)
	}

	variables := map[string]string{"RUNTIME_DATABASE_URL": site.control.Pool.Config().ConnString()}

	runCommand(t, "", variables, "report", "--outcome", "succeeded", "--reference", "nightly")
	eventually(t, "the end of the warning", overdue(false))
}

func TestBackupsOfRuntimeNeedARecipientAndAnAdministrator(t *testing.T) {
	site := newVaulted(t, func(configured *settings.Settings) { configured.Recovery.Recipients = nil })

	body := object{
		"revision": 0, "mode": "managed", "schedule": "0 3 * * 0", "timeZone": "UTC", "keep": 3, "overdueHours": 192,
	}

	refuse(t, site.root, "recovery_recipient_missing", put, "/recovery/settings", body)
	refuse(t, site.root, "recovery_recipient_missing", post, "/recovery/backups", nil)

	member, _ := addMember(t, site.control, site.root, site.prefix, "member")

	for _, path := range []string{"/recovery", "/recovery/backups"} {
		if status := member.Send(t, get, path, nil).Status; status != http.StatusForbidden {
			t.Errorf("GET %s by a member: %d", path, status)
		}
	}
}

func TestCommandsWriteBackupsForOtherTools(t *testing.T) {
	site := newVaulted(t)

	site.upload(t, "plugin.jar", bytes.Repeat([]byte("plugin"), 1000))

	variables := map[string]string{
		"RUNTIME_DATABASE_URL": site.control.Pool.Config().ConnString(), "RUNTIME_ASSET_DIRECTORY": site.assets,
		"RUNTIME_MASTER_KEY_FILE":     writeFile(t, "master.key", base64.StdEncoding.EncodeToString(site.master)),
		"RUNTIME_RECOVERY_RECIPIENTS": site.public, "RUNTIME_PUBLIC_URL": "https://original.example.com",
	}

	target := t.TempDir()

	for range 2 {
		runCommand(t, "", variables, "create", "--to", target, "--keep", "1")
	}

	if found := manifestsIn(t, target); len(found) != 1 {
		t.Fatalf("manifests with one to keep: %v", found)
	}

	refuseCommand(t, "must not share its place", "", variables, "create", "--to", site.assets)

	archive, err := prepareCommand(t, "", variables, "create", "--to", "-").Output()

	if err != nil {
		t.Fatal(err)
	}

	address, pool := emptyDatabase(t)
	fresh := map[string]string{"RUNTIME_DATABASE_URL": address, "RUNTIME_ASSET_DIRECTORY": t.TempDir()}

	runCommand(
		t, site.private, fresh, "restore", "--from", writeFile(t, "backup.tar", string(archive)), "--identity-file", "-",
	)

	var assets int

	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM asset_objects").Scan(&assets); err != nil || assets != 1 {
		t.Fatalf("restored assets: %d %v", assets, err)
	}
}
