package sftp_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	pkgsftp "github.com/pkg/sftp"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/settings"
	gateway "github.com/vontask/runtime/internal/control/sftp"
	"github.com/vontask/runtime/internal/resolve"
)

const (
	get  = http.MethodGet
	post = http.MethodPost
	put  = http.MethodPut
)

type object = map[string]any

type estate struct {
	*testing.T

	control *controltest.Control

	root *controltest.Caller

	workspace generated.Workspace

	prefix string

	app uuid.UUID

	environment uuid.UUID

	secret uuid.UUID

	instance string

	instanceID uuid.UUID

	slug string

	directory string

	hostKey ssh.PublicKey

	address string

	stop func()
}

func writeHostKey(t *testing.T) (string, ssh.PublicKey) {
	t.Helper()

	public, private, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	block, err := ssh.MarshalPrivateKey(private, "")

	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "sftp_host_key")

	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	key, err := ssh.NewPublicKey(public)

	if err != nil {
		t.Fatal(err)
	}

	return path, key
}

func sftpSettings(path string) func(*settings.Settings) {
	return func(configured *settings.Settings) {
		configured.SFTP = gateway.Config{
			Listen: "127.0.0.1:0", HostKeyFile: path,
			MaxConnections: 16, MaxPerUser: 4, MaxHandshakes: 8, MaxChannels: 4, MaxOpenFiles: 4,
			HandshakeTimeout: 5 * time.Second,
		}
	}
}

func build(t *testing.T) *estate {
	t.Helper()

	if testing.Short() {
		t.Skip("needs Docker")
	}

	hostKeyPath, hostKey := writeHostKey(t)
	e := &estate{
		T: t, control: controltest.Start(t, sftpSettings(hostKeyPath)), hostKey: hostKey,
		directory: t.TempDir(), slug: "main",
	}

	t.Cleanup(e.remove)

	e.root = e.control.Setup(t)
	e.workspace, e.prefix = controltest.Tenant(t, e.root, "main")
	e.app = controltest.Expect[generated.Scope](t, e.root, 201, post, e.prefix+"/scopes", object{
		"parentId": e.workspace.RootScopeID, "kind": "application", "slug": "app", "name": "app",
	}).ID
	e.environment = controltest.Expect[generated.Environment](t, e.root, 201, post, e.prefix+"/environments", object{
		"slug": "live", "name": "live",
	}).ID
	e.secret = controltest.Expect[generated.Secret](t, e.root, 201, post, e.prefix+"/secrets", object{
		"scopeId": e.app, "name": "password", "value": "hunter-two-three",
	}).ID
	token := controltest.Expect[generated.EnrolmentCreated](t, e.root, 201, post, e.prefix+"/enrolments", object{}).Token

	e.join(token)
	e.publish("one",
		object{"kind": "variable", "path": "password", "variable": object{"secret": object{"id": e.secret, "version": 1}}},
		object{"kind": "file", "path": "settings.txt", "file": object{"text": "level=1\n"}},
		object{"kind": "file", "path": "secret.txt", "file": object{"text": "password=${password}\n", "template": true}},
		object{"kind": "workload", "path": "workload", "workload": object{
			"image": "busybox:1.37.0", "command": []string{"sh", "-c", "sleep 600"}, "mount": "/data",
			"stopSeconds": 12, "volumes": []object{{"name": "world", "mount": "/world"}},
		}},
	)
	controltest.Expect[any](t, e.root, 200, put,
		fmt.Sprintf("%s/applications/%s/targets/%s", e.prefix, e.app, e.environment),
		object{"replicas": 1, "provider": "docker"},
	)
	e.settle(e.deploy())
	listed := controltest.Expect[generated.InstancePage](t, e.root, 200, get, e.prefix+"/instances", nil).Items
	e.instanceID = listed[0].ID
	e.instance = e.prefix + "/instances/" + e.instanceID.String()

	e.until("SFTP is listening", 30*time.Second, func() bool {
		e.address = e.control.Server.SFTPAddress()

		return e.address != ""
	})
	e.until("the agent is reachable", 30*time.Second, func() bool {
		return e.root.Send(t, get, e.instance+"/files", nil).Status == 200
	})

	// Free and readable files for the permission tests.
	controltest.Expect[any](t, e.root, 200, put, e.instance+"/files/text", object{
		"path": "public.txt", "content": "public data",
	})
	controltest.Expect[any](t, e.root, 200, put, e.instance+"/files/text", object{
		"path": "notes.txt", "content": "notes",
	})

	return e
}

func (e *estate) join(token string) {
	e.Helper()

	docker, err := agent.NewDocker([]netip.Prefix{netip.MustParsePrefix("10.214.0.0/16")}, "")

	if err != nil {
		e.Fatal(err)
	}

	process, err := agent.New(agent.Settings{
		Address: e.control.URL, Token: token, Directory: e.directory, Name: "agent", Substitute: resolve.Substitute,
		Providers: []agent.Provider{docker}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Ports: agent.Range{First: 31000, Last: 31099}, Grace: 30 * time.Second,
	})

	if err != nil {
		e.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- process.Run(ctx) }()
	stopped := false
	e.stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			e.Error(err)
		}
		_ = docker.Close()
	}
	e.Cleanup(e.stop)
}

func (e *estate) publish(title string, changes ...object) {
	e.Helper()
	draft := controltest.Expect[generated.Draft](e, e.root, 201, post, e.prefix+"/drafts", object{"title": title})
	location := e.prefix + "/drafts/" + draft.ID.String()

	for _, change := range changes {
		change["scopeId"] = e.app
		controltest.Expect[any](e, e.root, 200, put, location+"/changes", change)
	}

	controltest.Expect[any](e, e.root, 201, post, location+"/publish", object{})
}

func (e *estate) deploy() string {
	e.Helper()
	release := controltest.Expect[generated.Release](e, e.root, 201, post, e.prefix+"/releases", object{
		"applicationId": e.app, "environmentId": e.environment,
	})

	return e.prefix + "/deployments/" + controltest.Expect[generated.Deployment](
		e, e.root, 201, post, e.prefix+"/deployments", object{"releaseId": release.ID},
	).ID.String()
}

func (e *estate) until(what string, limit time.Duration, done func() bool) {
	e.Helper()
	for deadline := time.Now().Add(limit); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.Fatalf("gave up waiting until %s", what)
		}
	}
}

func (e *estate) settle(deployment string) {
	e.Helper()
	e.until("the deployment succeeds", 2*time.Minute, func() bool {
		found := controltest.Expect[generated.Deployment](e, e.root, 200, get, deployment, nil)
		if found.State == generated.DeploymentStateFailed {
			e.Fatalf("the deployment failed")
		}

		return found.State == generated.DeploymentStateSucceeded
	})
}

func (e *estate) remove() {
	var id string
	if err := e.control.Pool.QueryRow(context.Background(), "SELECT id FROM agents").Scan(&id); err != nil {
		return
	}

	for _, kind := range [][]string{{"container", "ls", "-aq"}, {"network", "ls", "-q"}} {
		found, err := exec.Command("docker", append(kind, "--filter", "label=com.vontask.runtime.agent="+id)...).Output()
		if err != nil {
			continue
		}

		for name := range strings.FieldsSeq(string(found)) {
			_ = exec.Command("docker", kind[0], "rm", "-f", name).Run()
		}
	}
}

func (e *estate) container() string {
	e.Helper()
	output, err := exec.Command("docker", "ps", "-q", "--filter", "label=com.vontask.runtime.instance="+e.instanceID.String()).Output()

	if err != nil {
		e.Fatal(err)
	}

	return strings.TrimSpace(string(output))
}

func (e *estate) live(rel string) string {
	return fmt.Sprintf("/workspaces/%s/instances/%s/live/%s", e.slug, e.instanceID, strings.TrimPrefix(rel, "/"))
}

func (e *estate) volume(name, rel string) string {
	return fmt.Sprintf("/workspaces/%s/instances/%s/volumes/%s/%s", e.slug, e.instanceID, name, strings.TrimPrefix(rel, "/"))
}

func (e *estate) sshClientConfig(user string, auth ...ssh.AuthMethod) *ssh.ClientConfig {
	return &ssh.ClientConfig{
		User: user, Auth: auth, HostKeyCallback: ssh.FixedHostKey(e.hostKey), Timeout: 10 * time.Second,
	}
}

func (e *estate) connect(user string, auth ...ssh.AuthMethod) (*ssh.Client, *pkgsftp.Client, error) {
	connection, err := ssh.Dial("tcp", e.address, e.sshClientConfig(user, auth...))
	if err != nil {
		return nil, nil, err
	}

	client, err := pkgsftp.NewClient(connection)
	if err != nil {
		_ = connection.Close()

		return nil, nil, err
	}

	return connection, client, nil
}

func (e *estate) mustConnect(user string, auth ...ssh.AuthMethod) (*ssh.Client, *pkgsftp.Client) {
	e.Helper()
	connection, client, err := e.connect(user, auth...)

	if err != nil {
		e.Fatalf("SFTP sign-in as %s: %v", user, err)
	}

	return connection, client
}

func closeClient(connection *ssh.Client, client *pkgsftp.Client) {
	if client != nil {
		_ = client.Close()
	}

	if connection != nil {
		_ = connection.Close()
	}
}

func (e *estate) member(name string) (*controltest.Caller, generated.Member) {
	e.Helper()
	created := controltest.Expect[generated.Member](e, e.root, 201, post, e.prefix+"/members", object{
		"email": name + "@example.com", "name": name, "password": controltest.Password,
	})

	return e.control.Enter(e, name+"@example.com"), created
}

func (e *estate) grant(memberID uuid.UUID, role string, roleID *uuid.UUID) generated.Grant {
	e.Helper()
	body := object{"subjectKind": "user", "subjectId": memberID, "role": role, "scopeId": e.app}
	if roleID != nil {
		body["roleId"] = *roleID
	}

	return controltest.Expect[generated.Grant](e, e.root, 201, post, e.prefix+"/grants", body)
}

func (e *estate) role(name string, permissions ...string) uuid.UUID {
	e.Helper()
	created := controltest.Expect[generated.RoleDefinition](e, e.root, 201, post, e.prefix+"/roles", object{
		"name": name, "permissions": permissions,
	})

	if created.ID == nil {
		e.Fatal("created role has no ID")
	}

	return *created.ID
}

func (e *estate) addKey(caller *controltest.Caller, name string, signer ssh.Signer, expires *time.Time) generated.SSHKey {
	e.Helper()
	body := object{
		"name": name, "publicKey": strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))),
	}
	if expires != nil {
		body["expiresAt"] = expires.Format(time.RFC3339Nano)
	}

	return controltest.Expect[generated.SSHKey](e, caller, 201, post, "/me/ssh-keys", body)
}

func newClientKey(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}

	return signer, private
}

func (e *estate) auditCount(action string, outcome string) int {
	e.Helper()
	var count int
	if err := e.control.Pool.QueryRow(e.Context(),
		`SELECT count(*) FROM audits WHERE action = $1 AND outcome = $2`, action, outcome,
	).Scan(&count); err != nil {
		e.Fatal(err)
	}

	return count
}

func TestDisabledByDefault(t *testing.T) {
	control := controltest.Start(t)

	if address := control.Server.SFTPAddress(); address != "" {
		t.Fatalf("SFTP listens by default at %s", address)
	}
}

func TestSftpGateway(t *testing.T) {
	e := build(t)

	operator, operatorMember := e.member("olive")
	e.grant(operatorMember.UserID, "operator", nil)
	operatorSigner, _ := newClientKey(t)
	operatorKey := e.addKey(operator, "laptop", operatorSigner, nil)

	// Password and key sign-in both work. A wrong password does not.
	wrongConnection, wrongClient, err := e.connect("olive@example.com", ssh.Password("not the password"))
	if err == nil {
		closeClient(wrongConnection, wrongClient)
		t.Fatal("a wrong password signed in")
	}

	passwordConnection, passwordClient := e.mustConnect("olive@example.com", ssh.Password(controltest.Password))
	defer closeClient(passwordConnection, passwordClient)

	keyConnection, keyClient := e.mustConnect("olive@example.com", ssh.PublicKeys(operatorSigner))
	defer closeClient(keyConnection, keyClient)

	if content, err := readSftpFile(passwordClient, e.live("public.txt")); err != nil || string(content) != "public data" {
		t.Fatalf("password read: %q %v", content, err)
	}

	if content, err := readSftpFile(keyClient, e.live("public.txt")); err != nil || string(content) != "public data" {
		t.Fatalf("key read: %q %v", content, err)
	}

	// The virtual namespace exposes only workspaces the person can reach.
	root, err := keyClient.ReadDir("/")
	if err != nil || len(root) != 1 || root[0].Name() != "workspaces" {
		t.Fatalf("root listing: %v %v", root, err)
	}

	workspaces, err := keyClient.ReadDir("/workspaces")
	if err != nil || len(workspaces) != 1 || workspaces[0].Name() != "main" {
		t.Fatalf("workspace listing: %v %v", workspaces, err)
	}

	instances, err := keyClient.ReadDir("/workspaces/main/instances")
	if err != nil || len(instances) != 1 || instances[0].Name() != e.instanceID.String() {
		t.Fatalf("instance listing: %v %v", instances, err)
	}

	rootEntries, err := keyClient.ReadDir(fmt.Sprintf("/workspaces/main/instances/%s", e.instanceID))
	if err != nil || len(rootEntries) != 2 {
		t.Fatalf("instance namespace: %v %v", rootEntries, err)
	}

	volumes, err := keyClient.ReadDir(fmt.Sprintf("/workspaces/main/instances/%s/volumes", e.instanceID))
	if err != nil || len(volumes) != 1 || volumes[0].Name() != "world" {
		t.Fatalf("volume listing: %v %v", volumes, err)
	}

	info, err := keyClient.Stat(e.live("public.txt"))
	if err != nil || info.Size() != int64(len("public data")) || info.IsDir() {
		t.Fatalf("stat: %v %v", info, err)
	}

	// Files, folders, rename, remove, and volumes.
	if err := keyClient.Mkdir(e.live("sftp-folder")); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if err := writeSftpFile(keyClient, e.live("sftp-folder/hello.txt"), []byte("hello sftp")); err != nil {
		t.Fatalf("write: %v", err)
	}

	if content, err := readSftpFile(keyClient, e.live("sftp-folder/hello.txt")); err != nil || string(content) != "hello sftp" {
		t.Fatalf("read written: %q %v", content, err)
	}

	if err := keyClient.Rename(e.live("sftp-folder/hello.txt"), e.live("sftp-folder/renamed.txt")); err != nil {
		t.Fatalf("rename: %v", err)
	}

	if _, err := keyClient.Stat(e.live("sftp-folder/hello.txt")); err == nil {
		t.Fatal("renamed source still exists")
	}

	if err := keyClient.Remove(e.live("sftp-folder/renamed.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}

	if err := keyClient.RemoveDirectory(e.live("sftp-folder")); err != nil {
		t.Fatalf("rmdir: %v", err)
	}

	if err := keyClient.RemoveDirectory(e.live("")); err == nil {
		t.Fatal("removed the live root")
	}

	if err := keyClient.Mkdir(e.live("nonempty")); err != nil {
		t.Fatal(err)
	}

	if err := writeSftpFile(keyClient, e.live("nonempty/a"), []byte("a")); err != nil {
		t.Fatal(err)
	}

	if err := keyClient.RemoveDirectory(e.live("nonempty")); err == nil {
		t.Fatal("removed a non-empty folder")
	}

	if err := keyClient.Remove(e.live("nonempty")); err == nil {
		t.Fatal("Remove deleted a directory")
	}

	if err := writeSftpFile(keyClient, e.volume("world", "sftp.txt"), []byte("volume data")); err != nil {
		t.Fatalf("volume write: %v", err)
	}

	if content, err := readSftpFile(keyClient, e.volume("world", "sftp.txt")); err != nil || string(content) != "volume data" {
		t.Fatalf("volume read: %q %v", content, err)
	}

	if _, err := keyClient.Stat(e.live("sftp.txt")); err == nil {
		t.Fatal("a volume file appeared in the live directory")
	}

	// Rendered files require secret.reveal; managed files refuse SFTP writes.
	if _, err := readSftpFile(keyClient, e.live("secret.txt")); err == nil {
		t.Fatal("operator read a rendered file without secret.reveal")
	}

	rootConnection, rootClient := e.mustConnect("root@example.com", ssh.Password(controltest.Password))
	rendered, err := readSftpFile(rootClient, e.live("secret.txt"))
	closeClient(rootConnection, rootClient)

	if err != nil || !bytes.Contains(rendered, []byte("hunter-two-three")) {
		t.Fatalf("root rendered read: %q %v", rendered, err)
	}

	if err := writeSftpFile(keyClient, e.live("settings.txt"), []byte("level=2\n")); err == nil {
		t.Fatal("SFTP overwrote a managed file")
	}

	if err := writeSftpFile(keyClient, e.live("secret.txt"), []byte("changed\n")); err == nil {
		t.Fatal("SFTP overwrote a rendered managed file")
	}

	if text := controltest.Expect[generated.FileText](t, e.root, 200, get, e.instance+"/files/text?path=settings.txt", nil); text.Content != "level=1\n" {
		t.Fatalf("managed file changed: %q", text.Content)
	}

	// Traversal, symlinks, and unsupported operations are refused.
	if _, err := readSftpFile(keyClient, e.live("../../../../etc/passwd")); err == nil {
		t.Fatal("traversal escaped the namespace")
	}

	if output, err := exec.Command("docker", "exec", e.container(), "ln", "-sf", "/etc/passwd", "/data/escape").CombinedOutput(); err != nil {
		t.Fatalf("create symlink: %s %v", output, err)
	}

	if _, err := readSftpFile(keyClient, e.live("escape")); err == nil {
		t.Fatal("read through a symlink")
	}

	if err := keyClient.Symlink("/etc/passwd", e.live("bad-link")); err == nil {
		t.Fatal("created a symlink")
	}

	if err := keyClient.Chmod(e.live("public.txt"), 0o777); err == nil {
		t.Fatal("changed a mode")
	}

	// Permission separation: a reader cannot write, and a writer cannot read or list.
	readerID := e.role("Reader", "file.read")
	_, readerMember := e.member("rita")
	e.grant(readerMember.UserID, "custom", &readerID)
	readerConnection, readerClient := e.mustConnect("rita@example.com", ssh.Password(controltest.Password))

	if content, err := readSftpFile(readerClient, e.live("public.txt")); err != nil || string(content) != "public data" {
		t.Fatalf("reader read: %q %v", content, err)
	}

	if err := writeSftpFile(readerClient, e.live("rita.txt"), []byte("no")); err == nil {
		t.Fatal("reader wrote a file")
	}

	if err := readerClient.Mkdir(e.live("rita-dir")); err == nil {
		t.Fatal("reader made a folder")
	}

	closeClient(readerConnection, readerClient)

	writerID := e.role("Writer", "file.write")
	_, writerMember := e.member("wade")
	e.grant(writerMember.UserID, "custom", &writerID)
	writerConnection, writerClient := e.mustConnect("wade@example.com", ssh.Password(controltest.Password))

	if err := writeSftpFile(writerClient, e.live("wade.txt"), []byte("written")); err != nil {
		t.Fatalf("writer write: %v", err)
	}

	if err := writerClient.Rename(e.live("wade.txt"), e.live("wade2.txt")); err != nil {
		t.Fatalf("writer rename: %v", err)
	}

	if _, err := readSftpFile(writerClient, e.live("public.txt")); err == nil {
		t.Fatal("writer read a file")
	}

	if _, err := writerClient.ReadDir(e.live("")); err == nil {
		t.Fatal("writer listed a folder")
	}

	closeClient(writerConnection, writerClient)

	if listing := controltest.Expect[generated.FileListing](t, e.root, 200, get, e.instance+"/files", nil); !hasEntry(listing, "wade2.txt") {
		t.Fatalf("writer file is missing: %+v", listing)
	}

	// Audit records name the transport, file, and session.
	var reads, writes int
	query := `SELECT
		count(*) FILTER (WHERE action = 'file.downloaded' AND details->>'transport' = 'sftp'
			AND details->>'path' = 'public.txt' AND details->>'sessionId' <> ''),
		count(*) FILTER (WHERE action = 'file.change_requested' AND details->>'transport' = 'sftp'
			AND details->'paths' @> '["wade.txt"]'::jsonb AND details->>'sessionId' <> '')
		FROM audits WHERE workspace_id = $1 AND resource_id = $2`

	if err := e.control.Pool.QueryRow(e.Context(), query, e.workspace.ID, e.instanceID).Scan(&reads, &writes); err != nil {
		t.Fatal(err)
	}

	if reads == 0 || writes == 0 {
		t.Fatalf("audited reads %d and writes %d", reads, writes)
	}

	if e.auditCount("sftp.authenticated", "succeeded") == 0 {
		t.Error("SFTP sign-ins were not audited")
	}

	if e.auditCount("sftp.authentication_failed", "denied") == 0 {
		t.Error("failed SFTP sign-ins were not audited")
	}

	// A revoked key ends new operations at once.
	if err := writeSftpFile(keyClient, e.live("temporary.txt"), []byte("x")); err != nil {
		t.Fatal(err)
	}

	controltest.Expect[any](t, operator, 204, http.MethodDelete, "/me/ssh-keys/"+operatorKey.ID.String(), nil)

	if _, err := keyClient.ReadDir(e.live("")); err == nil {
		t.Fatal("a revoked key still worked")
	}

	if connection, client, err := e.connect("olive@example.com", ssh.PublicKeys(operatorSigner)); err == nil {
		closeClient(connection, client)
		t.Fatal("a revoked key signed in")
	}

	// An expired key ends operations at once as well.
	expirySigner, _ := newClientKey(t)
	expires := time.Now().Add(time.Hour)
	expiringKey := e.addKey(operator, "temporary", expirySigner, &expires)
	expiryConnection, expiryClient := e.mustConnect("olive@example.com", ssh.PublicKeys(expirySigner))

	if _, err := expiryClient.ReadDir(e.live("")); err != nil {
		t.Fatalf("temporary key: %v", err)
	}

	if _, err := e.control.Pool.Exec(e.Context(), "UPDATE ssh_keys SET expires_at = now() - interval '1 second' WHERE id = $1", expiringKey.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := expiryClient.ReadDir(e.live("")); err == nil {
		t.Fatal("an expired key still worked")
	}

	closeClient(expiryConnection, expiryClient)

	// Changing a password ends password-authenticated SFTP work.
	piper, piperMember := e.member("piper")
	e.grant(piperMember.UserID, "operator", nil)
	piperConnection, piperClient := e.mustConnect("piper@example.com", ssh.Password(controltest.Password))

	if _, err := piperClient.ReadDir(e.live("")); err != nil {
		t.Fatalf("piper: %v", err)
	}

	controltest.Expect[any](t, piper, 204, put, "/me/password", object{
		"currentPassword": controltest.Password, "newPassword": "a different correct horse",
	})

	if _, err := piperClient.ReadDir(e.live("")); err == nil {
		t.Fatal("an old password still worked after a change")
	}

	closeClient(piperConnection, piperClient)

	// An imported password opens several connections at once, as file managers do, and all of them outlive its
	// conversion.
	_, ivyMember := e.member("ivy")
	e.grant(ivyMember.UserID, "operator", nil)

	imported, err := bcrypt.GenerateFromPassword([]byte("panel password"), 10)
	if err != nil {
		t.Fatal(err)
	}

	if err := identity.ImportPassword(t.Context(), e.control.Pool, "ivy@example.com", string(imported), false); err != nil {
		t.Fatal(err)
	}

	if connection, client, err := e.connect("ivy@example.com", ssh.Password(controltest.Password)); err == nil {
		closeClient(connection, client)
		t.Fatal("the password from before the import signed in")
	}

	var group sync.WaitGroup
	failures := make([]error, 3)

	for index := range failures {
		group.Go(func() {
			connection, client, err := e.connect("ivy@example.com", ssh.Password("panel password"))
			if err == nil {
				defer closeClient(connection, client)
				_, err = client.ReadDir(e.live(""))
			}

			failures[index] = err
		})
	}

	group.Wait()

	if err := errors.Join(failures...); err != nil {
		t.Fatalf("imported password: %v", err)
	}

	if count := e.auditCount("password.converted", "succeeded"); count != 1 {
		t.Fatalf("%d conversions", count)
	}

	// Confirming a second factor ends work that a password alone had opened.
	_, fernMember := e.member("fern")
	e.grant(fernMember.UserID, "operator", nil)
	fernConnection, fernClient := e.mustConnect("fern@example.com", ssh.Password(controltest.Password))

	if _, err := fernClient.ReadDir(e.live("")); err != nil {
		t.Fatalf("fern: %v", err)
	}

	if _, err := e.control.Pool.Exec(e.Context(), `
		INSERT INTO second_factors (id, user_id, kind, name, credential_id, credential, confirmed_at)
		VALUES (gen_random_uuid(), $1, 'passkey', 'key', '\x01', '{}', now())`, fernMember.UserID); err != nil {
		t.Fatal(err)
	}

	if _, err := fernClient.ReadDir(e.live("")); err == nil {
		t.Fatal("a password session outlived the second factor")
	}

	closeClient(fernConnection, fernClient)

	// Removing a grant ends access for a connected session.
	_, ginaMember := e.member("gina")
	grant := e.grant(ginaMember.UserID, "operator", nil)
	ginaConnection, ginaClient := e.mustConnect("gina@example.com", ssh.Password(controltest.Password))

	if _, err := ginaClient.ReadDir(e.live("")); err != nil {
		t.Fatalf("gina before removal: %v", err)
	}

	controltest.Expect[any](t, e.root, 204, http.MethodDelete, e.prefix+"/grants/"+grant.ID.String(), nil)

	if _, err := ginaClient.ReadDir(e.live("")); err == nil {
		t.Fatal("a removed grant still allowed access")
	}

	closeClient(ginaConnection, ginaClient)

	// A source that keeps failing fills its budget of records, not the audit log.
	strangers := make([]ssh.Signer, 5)

	for index := range strangers {
		strangers[index], _ = newClientKey(t)
	}

	for range 25 {
		if connection, client, err := e.connect("olive@example.com", ssh.PublicKeys(strangers...)); err == nil {
			closeClient(connection, client)
			t.Fatal("an unknown key signed in")
		}
	}

	if got := e.auditCount("sftp.authentication_failed", "denied"); got > 100 {
		t.Fatalf("one source recorded %d refused sign-ins", got)
	}

	// Bounds: per-user connections, channels, open files, and handshakes.
	closeClient(passwordConnection, passwordClient)
	closeClient(keyConnection, keyClient)

	t.Run("connection limit per user", func(t *testing.T) {
		var held []*ssh.Client
		var clients []*pkgsftp.Client
		defer func() {
			for index := range held {
				closeClient(held[index], clients[index])
			}
		}()

		for range 4 {
			connection, client, err := e.connect("olive@example.com", ssh.Password(controltest.Password))
			if err != nil {
				t.Fatalf("connection %d: %v", len(held)+1, err)
			}
			held = append(held, connection)
			clients = append(clients, client)
		}

		if connection, client, err := e.connect("olive@example.com", ssh.Password(controltest.Password)); err == nil {
			closeClient(connection, client)
			t.Fatal("a fifth connection for one person was accepted")
		}
	})

	t.Run("channel limit", func(t *testing.T) {
		connection, client := e.mustConnect("olive@example.com", ssh.Password(controltest.Password))
		defer closeClient(connection, client)

		var sessions []*ssh.Session
		defer func() {
			for _, session := range sessions {
				_ = session.Close()
			}
		}()

		for range 3 {
			session, err := connection.NewSession()
			if err != nil {
				t.Fatalf("channel %d: %v", len(sessions)+2, err)
			}
			sessions = append(sessions, session)
		}

		if extra, err := connection.NewSession(); err == nil {
			_ = extra.Close()
			t.Fatal("a channel beyond the limit was accepted")
		}
	})

	t.Run("open file limit", func(t *testing.T) {
		connection, client := e.mustConnect("olive@example.com", ssh.Password(controltest.Password))
		defer closeClient(connection, client)

		var files []*pkgsftp.File
		defer func() {
			for _, file := range files {
				_ = file.Close()
			}
		}()

		for range 4 {
			file, err := client.Open(e.live("public.txt"))
			if err != nil {
				t.Fatalf("open %d: %v", len(files)+1, err)
			}
			files = append(files, file)
		}

		if extra, err := client.Open(e.live("public.txt")); err == nil {
			_ = extra.Close()
			t.Fatal("an open file beyond the limit was accepted")
		}

		_ = files[0].Close()
		files = files[1:]

		if fresh, err := client.Open(e.live("public.txt")); err != nil {
			t.Fatalf("after closing one: %v", err)
		} else {
			_ = fresh.Close()
		}
	})

	t.Run("handshake limit", func(t *testing.T) {
		var raw []net.Conn
		defer func() {
			for _, connection := range raw {
				_ = connection.Close()
			}
		}()

		for range 8 {
			connection, err := net.DialTimeout("tcp", e.address, 5*time.Second)
			if err != nil {
				t.Fatalf("raw connection %d: %v", len(raw)+1, err)
			}
			raw = append(raw, connection)

			_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))

			banner, err := bufio.NewReader(connection).ReadString('\n')
			if err != nil || !strings.HasPrefix(banner, "SSH-") {
				t.Fatalf("raw connection %d did not begin its handshake: %q, %v", len(raw), banner, err)
			}
		}

		if connection, client, err := e.connect("olive@example.com", ssh.Password(controltest.Password)); err == nil {
			closeClient(connection, client)
			t.Fatal("a handshake beyond the limit was accepted")
		}

		for _, connection := range raw {
			_ = connection.Close()
		}
		raw = nil

		deadline := time.Now().Add(5 * time.Second)

		for {
			connection, client, err := e.connect("olive@example.com", ssh.Password(controltest.Password))
			if err == nil {
				closeClient(connection, client)

				break
			}

			if time.Now().After(deadline) {
				t.Fatalf("after releasing handshakes: %v", err)
			}

			time.Sleep(10 * time.Millisecond)
		}
	})
}

func readSftpFile(client *pkgsftp.Client, name string) ([]byte, error) {
	file, err := client.Open(name)

	if err != nil {
		return nil, err
	}

	defer file.Close()

	return io.ReadAll(file)
}

func writeSftpFile(client *pkgsftp.Client, name string, content []byte) error {
	file, err := client.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)

	if err != nil {
		return err
	}

	if _, err := file.Write(content); err != nil {
		_ = file.Close()

		return err
	}

	return file.Close()
}

func hasEntry(listing generated.FileListing, name string) bool {
	for _, entry := range listing.Entries {
		if entry.Name == name {
			return true
		}
	}

	return false
}
