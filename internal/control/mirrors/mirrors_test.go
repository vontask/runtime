package mirrors_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete

	// secretValue is stored as a secret, and plantedValue is a literal variable that somebody allowed.
	secretValue  = "stored-SECRET-value-77c1"
	plantedValue = "planted-LITERAL-credential-18ab"

	testPollInterval = 50 * time.Millisecond
)

var loopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

type object = map[string]any

// estate is a workspace with the application network/lobby and the environment production.
type estate struct {
	control *controltest.Control

	root *controltest.Caller

	workspace generated.Workspace

	prefix, path string

	network, lobby, production uuid.UUID
}

func open(t *testing.T, host *host) *estate {
	t.Helper()

	control := controltest.Start(t, host.trust)

	control.Seeds().Add(gitToken)

	return enter(t, control, control.Setup(t), "main")
}

func enter(t *testing.T, control *controltest.Control, root *controltest.Caller, slug string) *estate {
	t.Helper()

	workspace, prefix := controltest.Tenant(t, root, slug)
	estate := &estate{control: control, root: root, workspace: workspace, prefix: prefix, path: prefix + "/mirror"}

	estate.network = estate.scope(t, workspace.RootScopeID, "group", "network")
	estate.lobby = estate.scope(t, estate.network, "application", "lobby")
	estate.production = controltest.Expect[generated.Environment](
		t, root, 201, post, prefix+"/environments", object{"slug": "production", "name": "Production"},
	).ID

	return estate
}

func (estate *estate) scope(t *testing.T, parent uuid.UUID, kind string, slug string) uuid.UUID {
	t.Helper()

	return controltest.Expect[generated.Scope](t, estate.root, 201, post, estate.prefix+"/scopes", object{
		"parentId": parent, "kind": kind, "slug": slug, "name": strings.ToUpper(slug[:1]) + slug[1:],
	}).ID
}

func (estate *estate) publish(t *testing.T, changes ...object) generated.Revision {
	t.Helper()

	draft := controltest.Expect[generated.Draft](
		t, estate.root, 201, post, estate.prefix+"/drafts", object{"title": "Change"},
	)
	path := estate.prefix + "/drafts/" + draft.ID.String()

	for _, change := range changes {
		controltest.Expect[any](t, estate.root, 200, put, path+"/changes", change)
	}

	return controltest.Expect[generated.Revision](t, estate.root, 201, post, path+"/publish", object{})
}

func (estate *estate) secret(t *testing.T, scope uuid.UUID, name string, value string) uuid.UUID {
	t.Helper()

	return controltest.Expect[generated.Secret](t, estate.root, 201, post, estate.prefix+"/secrets", object{
		"scopeId": scope, "name": name, "value": value,
	}).ID
}

func (estate *estate) upload(t *testing.T, scope uuid.UUID, name string, content []byte) generated.AssetVersion {
	t.Helper()

	digest := sha256.Sum256(content)
	upload := controltest.Expect[generated.Upload](t, estate.root, 201, post, estate.prefix+"/uploads", object{
		"scopeId": scope, "name": name, "digest": hex.EncodeToString(digest[:]), "size": len(content),
	})
	path := estate.prefix + "/uploads/" + upload.ID.String()

	request, err := http.NewRequestWithContext(
		t.Context(), put, estate.control.URL+"/api/v1"+path+"/content?offset=0", strings.NewReader(string(content)),
	)

	if err != nil {
		t.Fatal(err)
	}

	estate.root.Authorise(request)
	request.Header.Set("Content-Type", "application/octet-stream")

	response, err := http.DefaultClient.Do(request)

	if err != nil {
		t.Fatal(err)
	}

	_ = response.Body.Close()

	return controltest.Expect[generated.AssetVersion](t, estate.root, 201, post, path+"/complete", nil)
}

func (estate *estate) status(t *testing.T) generated.Mirror {
	t.Helper()

	return controltest.Expect[generated.Mirror](t, estate.root, 200, get, estate.path, nil)
}

// reach waits for a state with every revision that is published now.
func (estate *estate) reach(t *testing.T, state generated.MirrorState) generated.Mirror {
	t.Helper()

	var found generated.Mirror

	eventually(t, func() string {
		return fmt.Sprintf("the state %s, got %s", state, encode(found))
	}, func() bool {
		found = estate.status(t)

		return found.State == state
	})

	return found
}

func (estate *estate) connect(t *testing.T, repository *repository) generated.Mirror {
	t.Helper()

	return controltest.Expect[generated.Mirror](t, estate.root, 201, post, estate.path, object{
		"url": repository.web(), "enabled": true, "credential": tokenCredential(gitToken),
	})
}

func tokenCredential(token string) object {
	return object{"kind": "token", "username": gitUser, "token": token}
}

func (estate *estate) execute(t *testing.T, statement string, arguments ...any) {
	t.Helper()

	if _, err := estate.control.Pool.Exec(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}

func (estate *estate) count(t *testing.T, statement string, arguments ...any) int {
	t.Helper()

	var count int

	if err := estate.control.Pool.QueryRow(t.Context(), statement, arguments...).Scan(&count); err != nil {
		t.Fatal(err)
	}

	return count
}

func eventually(t *testing.T, what func() string, done func() bool) {
	t.Helper()

	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if done() {
			return
		}
	}

	t.Fatalf("waited in vain for %s", what())
}

func encode(value any) string {
	content, _ := json.Marshal(value)

	return string(content)
}

func file(scope uuid.UUID, path string, text string, options ...object) object {
	return merge(object{"scopeId": scope, "kind": "file", "path": path, "file": object{"text": text}}, options...)
}

func merge(target object, options ...object) object {
	for _, option := range options {
		for name, value := range option {
			target[name] = value
		}
	}

	return target
}

// furnish publishes one entry of every kind, among them a secret reference and a literal credential.
func (estate *estate) furnish(t *testing.T) {
	t.Helper()

	stored := estate.secret(t, estate.network, "database", secretValue)
	asset := estate.upload(t, estate.network, "plugin.jar", []byte("binary content of a plugin"))
	template := controltest.Expect[generated.Template](t, estate.root, 201, post, estate.prefix+"/templates", object{
		"scopeId": estate.network, "name": "Paper", "definition": object{
			"workload": object{"image": "example/paper:1", "mount": "/data"},
			"files":    []object{{"path": "eula.txt", "text": "eula=true\n"}},
		},
	})

	estate.publish(
		t,
		file(estate.network, "config/server.yml", "motd: hello\nlimit: 10\n"),
		file(estate.network, ".gitignore", "logs\n", object{"mandatory": true}),
		file(estate.lobby, "notes/Größe %.txt", "text with ${motd}\n", object{
			"file": object{"text": "text with ${motd}\r\n", "template": true},
		}),
		object{
			"scopeId": estate.lobby, "environmentId": estate.production, "kind": "patch", "path": "config/server.yml",
			"patch": object{"operations": []object{{"op": "set", "path": []string{"limit"}, "value": 50}}},
		},
		object{"scopeId": estate.network, "kind": "variable", "path": "motd", "variable": object{"literal": "welcome"}},
		object{
			"scopeId": estate.network, "kind": "variable", "path": "database.password",
			"variable": object{"secret": object{"id": stored, "version": 1}},
		},
		object{
			"scopeId": estate.lobby, "kind": "variable", "path": "api.token",
			"variable": object{"literal": plantedValue}, "credentials": object{"all": "allow"},
		},
		object{
			"scopeId": estate.network, "kind": "asset", "path": "plugins/plugin.jar",
			"asset": object{"id": asset.AssetID, "version": asset.Version},
		},
		object{
			"scopeId": estate.network, "kind": "workload", "path": "workload", "workload": object{
				"template": object{"id": template.ID, "version": 1}, "resources": object{"memoryBytes": 1 << 30},
			},
		},
	)
}

func TestRevisionsBecomeCommits(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	// An allowed literal is no secret for people who read configuration, so only the repository is searched for it.
	estate.furnish(t)
	estate.publish(t, file(estate.lobby, "second.txt", "second\n"))
	estate.connect(t, target)

	mirror := estate.reach(t, generated.MirrorCurrent)

	if mirror.MirroredRevision != 2 || mirror.PendingRevisions != 0 || *mirror.Commit != target.head(t) {
		t.Errorf("got %s for the branch at %s", encode(mirror), target.head(t))
	}

	target.git(t, "fsck", "--strict", "--full")

	if count := target.git(t, "rev-list", "--count", "main"); count != "2" {
		t.Errorf("got %s commits for 2 revisions:\n%s", count, target.git(t, "log", "--stat"))
	}

	everything := target.everything(t)

	for _, value := range []string{secretValue, plantedValue, gitToken, "binary content of a plugin"} {
		if strings.Contains(everything, value) {
			t.Errorf("the repository holds %q", value)
		}
	}

	if got := target.read(t, "scopes/children/network/general/files/config/server.yml"); got != "motd: hello\nlimit: 10" {
		t.Errorf("got the file %q", got)
	}

	// A name that Git gives a meaning is encoded.
	if got := target.read(t, "scopes/children/network/general/files/%2Egitignore"); got != "logs" {
		t.Errorf("got the file %q", got)
	}

	if got := target.read(t, "secrets.json"); !strings.Contains(got, `"database"`) {
		t.Errorf("got the references %s", got)
	}

	digest := sha256.Sum256([]byte("binary content of a plugin"))

	if got := target.read(t, "assets.json"); !strings.Contains(got, hex.EncodeToString(digest[:])) {
		t.Errorf("got the references %s", got)
	}

	withheld := controltest.Expect[struct{ Items []generated.MirrorOmission }](
		t, estate.root, 200, get, estate.path+"/withheld", nil,
	).Items

	if len(withheld) != 1 || withheld[0].Path != "api.token" || withheld[0].Reason != "allowed_credential" {
		t.Errorf("got the omissions %+v", withheld)
	}

	// Each later revision adds one commit on top of the last.
	before := target.head(t)

	estate.publish(t, file(estate.lobby, "third.txt", "third\n"))
	eventually(t, func() string { return "a third commit" }, func() bool { return target.head(t) != before })

	if parent := target.git(t, "rev-parse", "main^"); parent != before {
		t.Errorf("the third commit follows %s instead of %s", parent, before)
	}

	if changed := target.git(t, "diff", "--name-only", before, "main"); strings.Count(changed, "\n") > 2 {
		t.Errorf("one file changed more than itself, its list, and the revision:\n%s", changed)
	}

	estate.reach(t, generated.MirrorCurrent)

	if count := estate.count(t, "SELECT count(*) FROM events WHERE type = 'mirror.advanced'"); count == 0 {
		t.Error("no event says that the mirror advanced")
	}
}

func TestPublicationContinuesWithoutHost(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	estate.connect(t, target)
	estate.reach(t, generated.MirrorCurrent)
	host.set(func() { host.down = true })

	started := time.Now()

	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))

	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("publishing took %s while the host was down", elapsed)
	}

	failing := estate.reach(t, generated.MirrorFailing)

	if failing.Code == nil || *failing.Code != "unreachable" || failing.NextAttemptAt == nil || failing.FailingSince == nil ||
		failing.PendingRevisions != 1 || failing.BehindSince == nil {
		t.Errorf("got %s", encode(failing))
	}

	host.set(func() { host.down = false })
	controltest.Expect[any](t, estate.root, 200, post, estate.path+"/sync", nil)

	found := estate.reach(t, generated.MirrorCurrent)

	if found.Attempts != 0 || found.Code != nil || found.MirroredRevision != 1 {
		t.Errorf("got %s after the host returned", encode(found))
	}
}

func TestLostAnswerIsNoDivergence(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	estate.connect(t, target)
	estate.reach(t, generated.MirrorCurrent)
	host.set(func() { host.dropped = true })
	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))
	estate.reach(t, generated.MirrorFailing)

	// The host has the commit although nobody heard of it.
	arrived := target.head(t)

	controltest.Expect[any](t, estate.root, 200, post, estate.path+"/sync", nil)

	found := estate.reach(t, generated.MirrorCurrent)

	if *found.Commit != arrived || target.head(t) != arrived || found.MirroredRevision != 1 {
		t.Errorf("got %s, and the branch ends with %s instead of %s", encode(found), target.head(t), arrived)
	}
}

func TestServersShareTheWork(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	controltest.Join(t, estate.control, host.trust)
	controltest.Join(t, estate.control, host.trust)
	estate.connect(t, target)
	estate.reach(t, generated.MirrorCurrent)

	before := host.count()

	for number := range 5 {
		estate.publish(t, file(estate.lobby, "a.txt", fmt.Sprintf("%d\n", number)))

		found := estate.reach(t, generated.MirrorCurrent)

		if found.MirroredRevision != int64(number+1) {
			t.Fatalf("got %s after revision %d", encode(found), number+1)
		}
	}

	// A push to the host costs one request over HTTPS, so more of them than revisions means repeated work.
	if pushes := host.count() - before; pushes > 5 {
		t.Errorf("three servers pushed 5 revisions %d times", pushes)
	}

	if failures := estate.count(t, "SELECT attempts FROM mirrors"); failures != 0 {
		t.Errorf("%d attempts failed", failures)
	}

	target.git(t, "fsck", "--strict")
}

// A person's correction resets the count of attempts, and whoever heard of the failure still has to hear of its end.
func TestCorrectionIsAnnouncedAsRecovery(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	controltest.Join(t, estate.control, host.trust)
	controltest.Join(t, estate.control, host.trust)
	controltest.Expect[any](t, estate.root, 201, post, estate.path, object{
		"url": target.web(), "enabled": true, "credential": tokenCredential("wrong-token"),
	})

	recorded := func(action string) int {
		listed := estate.root.Send(t, get, estate.prefix+"/audit?action="+action, nil)

		return strings.Count(string(listed.Body), `"action":"`+action+`"`)
	}

	eventually(t, func() string { return "an announced failure" }, func() bool {
		estate.root.Send(t, post, estate.path+"/sync", nil)

		return recorded("mirror.failed") == 1
	})

	controltest.Expect[any](t, estate.root, 200, patch, estate.path, object{"credential": tokenCredential(gitToken)})
	estate.reach(t, generated.MirrorCurrent)
	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))
	estate.reach(t, generated.MirrorCurrent)

	if count := recorded("mirror.recovered"); count != 1 {
		t.Fatalf("the corrected credential was announced %d times", count)
	}

	foreign := target.intrude(t, "README.md", "changed by hand\n")

	estate.publish(t, file(estate.lobby, "a.txt", "b\n"))
	estate.reach(t, generated.MirrorDiverged)
	controltest.Expect[any](t, estate.root, 200, post, estate.path+"/accept", object{"commit": foreign})
	estate.reach(t, generated.MirrorCurrent)

	eventually(t, func() string { return "the accepted divergence to be announced" }, func() bool {
		return recorded("mirror.recovered") == 2
	})
}

func TestForeignCommitStopsTheMirror(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))
	estate.connect(t, target)
	estate.reach(t, generated.MirrorCurrent)

	foreign := target.intrude(t, "README.md", "changed by hand\n")

	estate.publish(t, file(estate.lobby, "a.txt", "b\n"))

	diverged := estate.reach(t, generated.MirrorDiverged)

	if diverged.Divergence == nil || diverged.Divergence.Code != "foreign_commits" ||
		diverged.Divergence.Commit != foreign || !diverged.Divergence.Acceptable {
		t.Fatalf("got %s", encode(diverged))
	}

	if target.head(t) != foreign {
		t.Fatal("the mirror wrote over a foreign commit")
	}

	controltest.Refuse(t, estate.root, "mirror_moved", post, estate.path+"/accept", object{
		"commit": strings.Repeat("a", 40),
	})
	controltest.Expect[any](t, estate.root, 200, post, estate.path+"/accept", object{"commit": foreign})
	estate.reach(t, generated.MirrorCurrent)

	// The foreign commit stays in the history, and the next one restores what it changed.
	if target.git(t, "merge-base", foreign, "main") != foreign {
		t.Error("the foreign commit is no longer part of the branch")
	}

	if strings.Contains(target.read(t, "README.md"), "changed by hand") {
		t.Error("the change by hand is still there")
	}
}

func TestForeignRepositoryIsRefused(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	source := t.TempDir()

	run(t, source, "init", "--quiet", "--initial-branch=main")
	run(t, source, "-c", "user.name=Ada", "-c", "user.email=ada@example.com", "commit", "--quiet", "--allow-empty", "-m", "Own")
	run(t, source, "push", "--quiet", target.folder, "main")

	before := target.head(t)
	estate := open(t, host)

	estate.connect(t, target)

	diverged := estate.reach(t, generated.MirrorDiverged)

	if diverged.Divergence.Code != "foreign_repository" || diverged.Divergence.Acceptable || target.head(t) != before {
		t.Errorf("got %s", encode(diverged))
	}

	controltest.Refuse(t, estate.root, "mirror_foreign", post, estate.path+"/accept", object{"commit": before})

	// A test of the connection says what is wrong with the branch and what to do about it.
	if tested := estate.root.Send(t, post, estate.path+"/test", nil); !strings.Contains(string(tested.Body), "Choose another") {
		t.Errorf("got %s", tested.Body)
	}
}

func TestShellWithGeneratedKey(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	controltest.Refuse(t, estate.root, "invalid_request", post, estate.path, object{
		"url": target.shell(), "credential": object{"kind": "ssh_key"},
	})

	scanned := controltest.Expect[struct{ Items []generated.MirrorHostKey }](
		t, estate.root, 200, post, estate.path+"/host-keys", object{"url": target.shell()},
	).Items

	if len(scanned) != 1 || scanned[0].PublicKey != host.hostKey() {
		t.Fatalf("got the keys %+v instead of %s", scanned, host.hostKey())
	}

	created := controltest.Expect[generated.Mirror](t, estate.root, 201, post, estate.path, object{
		"url": target.shell(), "credential": object{"kind": "ssh_key"}, "hostKeys": []string{scanned[0].PublicKey},
	})

	if created.Credential == nil || created.Credential.PublicKey == nil {
		t.Fatalf("got no public key with %s", encode(created))
	}

	tested := controltest.Expect[generated.MirrorTest](t, estate.root, 200, post, estate.path+"/test", nil)

	if tested.Passed {
		t.Errorf("the test passed before the host knew the key: %+v", tested)
	}

	host.set(func() { host.authorised = append(host.authorised, *created.Credential.PublicKey) })

	tested = controltest.Expect[generated.MirrorTest](t, estate.root, 200, post, estate.path+"/test", nil)

	if !tested.Passed || target.head(t) != "" {
		t.Errorf("got %+v, and the branch ends with %q", tested, target.head(t))
	}

	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))
	controltest.Expect[any](t, estate.root, 200, patch, estate.path, object{"enabled": true})

	if found := estate.reach(t, generated.MirrorCurrent); *found.Commit != target.head(t) {
		t.Errorf("got %s", encode(found))
	}

	target.git(t, "fsck", "--strict")

	// A host that identifies itself with another key gets neither a signature nor a commit.
	other := serveGit(t)

	controltest.Expect[any](t, estate.root, 200, patch, estate.path, object{
		"hostKeys": []string{other.hostKey()},
	})
	estate.publish(t, file(estate.lobby, "a.txt", "b\n"))

	if found := estate.reach(t, generated.MirrorFailing); *found.Code != "host_key_mismatch" {
		t.Errorf("got %s", encode(found))
	}
}

func TestRefusedCredentialIsNeverShown(t *testing.T) {
	const wrong = "wrong-token-SECRET-0b7e"

	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)

	estate.control.Seeds().Add(wrong)
	controltest.Expect[any](t, estate.root, 201, post, estate.path, object{
		"url": target.web(), "enabled": true, "credential": tokenCredential(wrong),
	})

	// The host repeats the credential in its answer. Seeds fail the test if it reaches a response, a log, or a table.
	found := estate.reach(t, generated.MirrorFailing)

	if *found.Code != "access_denied" || strings.Contains(encode(found), wrong) {
		t.Errorf("got %s", encode(found))
	}

	// A person who reads the message has to learn what to do about either kind of credential.
	if message := *found.Message; !strings.Contains(message, "Enter a token") || !strings.Contains(message, "deploy key") {
		t.Errorf("the message names no remedy: %q", message)
	}

	tested := estate.root.Send(t, post, estate.path+"/test", nil)

	if strings.Contains(string(tested.Body), wrong) || strings.Contains(estate.control.Logs.String(), wrong) {
		t.Error("the credential was shown")
	}

	if !host.received(wrong) {
		t.Fatal("the host never received the credential, so this test proves nothing")
	}
}

func TestApprovedRedirectionNeedsNewCredential(t *testing.T) {
	const fresh = "fresh-token-SECRET-91dd"

	host, other := serveGit(t), serveGit(t)
	target, next := host.create(t, "main"), other.create(t, "next")
	control := controltest.Start(t, host.trust, func(configured *settings.Settings) {
		configured.Roots.AddCert(other.web.Certificate())
	})

	control.Seeds().Add(gitToken)
	control.Seeds().Add(fresh)

	estate := enter(t, control, control.Setup(t), "main")

	estate.publish(t, file(estate.lobby, "a.txt", "a\n"))
	estate.connect(t, target)
	estate.reach(t, generated.MirrorCurrent)
	controltest.Expect[any](t, estate.root, 201, post, estate.prefix+"/policies", object{
		"kind": "administration", "scopeId": estate.workspace.RootScopeID,
		"settings": object{"mandatory": false, "approvals": 1, "separateAuthors": true, "separatePublisher": false},
	})

	redirection := object{"url": next.web()}

	controltest.Refuse(t, estate.root, "approval_required", patch, estate.path, merge(object{
		"credential": tokenCredential(fresh),
	}, redirection))
	controltest.Refuse(t, estate.root, "approval_required", remove, estate.path, nil)

	change := object{"action": "mirror.update", "resourceId": estate.status(t).ID, "mirror": redirection}
	refused := estate.root.Send(t, post, estate.prefix+"/proposals", object{"reason": "Move", "change": object{
		"action": "mirror.update", "resourceId": estate.status(t).ID,
		"mirror": object{"url": next.web(), "credential": tokenCredential(fresh)},
	}})

	if refused.Status < 400 || refused.Status >= 500 {
		t.Errorf("a proposal with a credential got the status %d", refused.Status)
	}

	member := controltest.Expect[generated.Member](t, estate.root, 201, post, estate.prefix+"/members", object{
		"email": "ben@example.com", "name": "Ben", "password": controltest.Password,
	})

	estate.execute(t, `INSERT INTO grants (id, workspace_id, user_id, role, scope_id)
		SELECT gen_random_uuid(), $1, $2, 'admin', $3`, estate.workspace.ID, member.UserID, estate.workspace.RootScopeID)

	proposal := controltest.Expect[generated.Proposal](t, estate.root, 201, post, estate.prefix+"/proposals", object{
		"reason": "Move", "change": change,
	})
	path := estate.prefix + "/proposals/" + proposal.ID.String()
	reviewer := control.Enter(t, "ben@example.com")
	seen := controltest.Expect[generated.Proposal](t, reviewer, 200, get, path, nil)

	controltest.Expect[any](t, reviewer, 200, post, path+"/approve", object{
		"content": seen.Readiness.Content, "impact": seen.Readiness.Impact,
	})
	controltest.Expect[any](t, estate.root, 200, post, path+"/publish", object{})

	found := estate.reach(t, generated.MirrorCredentialRequired)

	if found.Credential != nil || found.URL != next.web() {
		t.Errorf("got %s", encode(found))
	}

	if stored := estate.count(t, "SELECT count(*) FROM mirrors WHERE ciphertext IS NOT NULL"); stored != 0 {
		t.Error("the old credential is still stored")
	}

	// Several polls pass, and neither a test nor a request to try again uses the old credential.
	estate.root.Send(t, post, estate.path+"/test", nil)
	estate.root.Send(t, post, estate.path+"/sync", nil)
	time.Sleep(5 * testPollInterval)

	if other.received(gitToken) {
		t.Fatal("the new host received the old credential")
	}

	other.set(func() { other.token = fresh })
	controltest.Expect[any](t, estate.root, 200, patch, estate.path, object{"credential": tokenCredential(fresh)})

	if found := estate.reach(t, generated.MirrorCurrent); *found.Commit != next.head(t) {
		t.Errorf("got %s", encode(found))
	}

	if other.received(gitToken) || host.received(fresh) {
		t.Error("a credential reached the wrong host")
	}
}

func TestPermissionsAndAddresses(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	estate := open(t, host)
	body := object{"url": target.web(), "credential": tokenCredential(gitToken)}

	for _, address := range []string{
		"http://example.com/a.git", "file:///etc/passwd", "https://user:pass@example.com/a.git", "ext::sh -c id", "/srv/git",
	} {
		response := estate.root.Send(t, post, estate.path, merge(object{"credential": tokenCredential(gitToken)}, object{
			"url": address,
		}))

		if response.Status != 400 && response.Status != 422 {
			t.Errorf("the address %s got the status %d", address, response.Status)
		}
	}

	member := controltest.Expect[generated.Member](t, estate.root, 201, post, estate.prefix+"/members", object{
		"email": "eve@example.com", "name": "Eve", "password": controltest.Password,
	})

	controltest.Expect[any](t, estate.root, 201, post, estate.prefix+"/grants", object{
		"subjectId": member.UserID, "subjectKind": "user", "role": "admin", "scopeId": estate.network,
	})

	partial := estate.control.Enter(t, "eve@example.com")

	controltest.Refuse(t, partial, "forbidden", post, estate.path, body)
	controltest.Expect[any](t, estate.root, 201, post, estate.path, body)
	controltest.Refuse(t, estate.root, "mirror_exists", post, estate.path, body)

	for _, call := range []struct {
		method, path string
		body         any
	}{
		{get, "", nil}, {patch, "", object{"enabled": true}}, {remove, "", nil}, {get, "/withheld", nil},
		{post, "/test", nil}, {post, "/sync", nil}, {post, "/accept", object{"commit": strings.Repeat("a", 40)}},
		{get, "-recoveries", nil}, {post, "-recoveries", object{}},
	} {
		if response := partial.Send(t, call.method, estate.path+call.path, call.body); response.Status != 403 {
			t.Errorf("%s %s of an administrator of one group got the status %d", call.method, call.path, response.Status)
		}
	}

	controltest.Expect[any](t, estate.root, 204, remove, estate.path, nil)
	controltest.Refuse(t, estate.root, "not_found", get, estate.path, nil)
}

// Without the exception for a local network, the address of the host is one that Runtime never connects to.
func TestPrivateAddressesAreRefused(t *testing.T) {
	host := serveGit(t)
	target := host.create(t, "main")
	control := controltest.Start(t, host.trust, func(configured *settings.Settings) { configured.Networks = nil })
	estate := enter(t, control, control.Setup(t), "main")

	controltest.Refuse(t, estate.root, "address_forbidden", post, estate.path+"/host-keys", object{"url": target.shell()})
	controltest.Refuse(t, estate.root, "address_forbidden", post, estate.path, object{
		"url": target.web(), "enabled": true, "credential": tokenCredential(gitToken),
	})

	// A name passes the first check, and only the address that it resolves to shows where it leads.
	named := strings.Replace(target.web(), "127.0.0.1", "localhost", 1)

	controltest.Expect[any](t, estate.root, 201, post, estate.path, object{
		"url": named, "enabled": true, "credential": tokenCredential(gitToken),
	})

	if found := estate.reach(t, generated.MirrorFailing); *found.Code != "address_forbidden" {
		t.Errorf("got %s", encode(found))
	}

	if host.received(gitToken) {
		t.Error("a private address received the credential")
	}
}
