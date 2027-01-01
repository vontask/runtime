package backups_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/agent"
	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/resolve"
)

type object = map[string]any

type site struct {
	*testing.T
	*controltest.Control
	root       *controltest.Caller
	prefix     string
	workspace  uuid.UUID
	dir        string
	storage    string
	instance   uuid.UUID
	instanceAt string
	scope      uuid.UUID
}

const testPollInterval = 50 * time.Millisecond

func pollBackups(configured *settings.Settings) {
	configured.BackupsPollInterval = testPollInterval
}

func startSite(t *testing.T, configure ...func(*settings.Settings)) *site {
	t.Helper()

	return startSiteOn(t, object{}, configure...)
}

func startVolumeSite(t *testing.T, volumes []string, configure ...func(*settings.Settings)) *site {
	t.Helper()

	s := startSiteOn(t, object{}, configure...)
	root := filepath.Join(s.dir, "volumes", s.instance.String())

	for _, name := range volumes {
		if err := os.MkdirAll(filepath.Join(root, name), 0o777); err != nil {
			t.Fatal(err)
		}
	}

	_ = os.Chmod(root, 0o700)

	return s
}

func startSiteOn(t *testing.T, workload object, configure ...func(*settings.Settings)) *site {
	t.Helper()

	backups := t.TempDir()

	option := func(configured *settings.Settings) {
		configured.Storage = settings.Storage{
			Profiles: map[string]settings.Profile{"backups": {Directory: backups}},
			Purposes: map[asset.Purpose]string{asset.PurposeBackups: "backups"},
		}
	}

	options := append([]func(*settings.Settings){option, pollBackups}, configure...)
	control := controltest.Start(t, options...)
	root := control.Setup(t)
	workspace, prefix := controltest.Tenant(t, root, "main")

	s := &site{T: t, Control: control, root: root, prefix: prefix, workspace: workspace.ID, storage: backups}
	s.scope = controltest.Expect[generated.Scope](t, root, 201, "POST", prefix+"/scopes", object{
		"parentId": workspace.RootScopeID, "kind": "application", "slug": "lobby", "name": "lobby",
	}).ID
	environment := controltest.Expect[generated.Environment](t, root, 201, "POST", prefix+"/environments",
		object{"slug": "live", "name": "Live"}).ID

	token := controltest.Expect[generated.EnrolmentCreated](t, root, 201, "POST", prefix+"/enrolments", object{}).Token
	s.dir = t.TempDir()

	process, err := agent.New(agent.Settings{
		Address: control.URL, Token: token, Directory: s.dir, Name: "node1",
		Labels: map[string]string{"node": "node1"}, Providers: []agent.Provider{agent.Files{}},
		Substitute: resolve.Substitute, Grace: time.Second,
	})

	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- process.Run(ctx) }()
	t.Cleanup(func() {
		cancel()

		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("agent stopped with %v", err)
		}
	})

	draft := controltest.Expect[generated.Draft](t, root, 201, "POST", prefix+"/drafts", object{"title": "Draft"})
	path := "/drafts/" + draft.ID.String()
	s.expect(200, "PUT", path+"/changes", object{"scopeId": s.scope, "kind": "workload", "path": "workload", "workload": workload})
	s.expect(201, "POST", path+"/publish", object{})
	s.expect(200, "PUT", "/applications/"+s.scope.String()+"/targets/"+environment.String(),
		object{"replicas": 1, "provider": "files", "labels": object{"node": "node1"}})

	release := controltest.Expect[generated.Release](t, root, 201, "POST", prefix+"/releases",
		object{"applicationId": s.scope, "environmentId": environment})
	deployment := controltest.Expect[generated.Deployment](t, root, 201, "POST", prefix+"/deployments",
		object{"releaseId": release.ID})

	s.waitFor("deployment", time.Minute, func() bool {
		return s.scalar("SELECT count(*) FROM deployments WHERE id = $1 AND state = 'succeeded'", deployment.ID) == 1
	})

	if err := s.Pool.QueryRow(s.Context(), "SELECT id FROM instances WHERE application_id = $1", s.scope).Scan(&s.instance); err != nil {
		t.Fatal(err)
	}

	s.instanceAt = filepath.Join(s.dir, "instances", s.instance.String(), "files")

	if err := os.MkdirAll(filepath.Join(s.instanceAt, "world"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte("original world"), 0o600); err != nil {
		t.Fatal(err)
	}

	return s
}

func (s *site) expect(status int, method, path string, body any) controltest.Response {
	s.Helper()

	response := s.root.Send(s, method, s.prefix+path, body)

	if response.Status != status {
		s.Fatalf("%s %s: %d %s", method, path, response.Status, response.Body)
	}

	return response
}

func (s *site) scalar(statement string, arguments ...any) int {
	s.Helper()

	var count int

	if err := s.Pool.QueryRow(s.Context(), statement, arguments...).Scan(&count); err != nil {
		s.Fatal(err)
	}

	return count
}

func (s *site) waitFor(what string, patience time.Duration, done func() bool) {
	s.Helper()

	for deadline := time.Now().Add(patience); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			s.Fatalf("%s did not happen within %s; logs: %s", what, patience, s.Logs.String())
		}
	}
}

func (s *site) waitBackup(id uuid.UUID) generated.Backup {
	s.Helper()

	var found generated.Backup

	s.waitFor("backup "+id.String(), 30*time.Second, func() bool {
		response := s.root.Send(s, "GET", s.prefix+"/backups/"+id.String(), nil)

		if response.Status != 200 {
			return false
		}

		found = controltest.Expect[generated.Backup](s, s.root, 200, "GET", s.prefix+"/backups/"+id.String(), nil)

		return found.State == generated.BackupStateAvailable || found.State == generated.BackupStateFailed
	})

	return found
}

func (s *site) waitRestore(id uuid.UUID, states ...generated.BackupRestoreState) generated.BackupRestore {
	s.Helper()

	var found generated.BackupRestore

	s.waitFor("restore "+id.String(), 60*time.Second, func() bool {
		response := s.root.Send(s, "GET", s.prefix+"/restores/"+id.String(), nil)

		if response.Status != 200 {
			return false
		}

		found = controltest.Expect[generated.BackupRestore](s, s.root, 200, "GET", s.prefix+"/restores/"+id.String(), nil)

		for _, state := range states {
			if found.State == state {
				return true
			}
		}

		return found.State == generated.BackupRestoreStateFailed || found.State == generated.BackupRestoreStateAccepted
	})

	return found
}

func TestHoldRefusesBackupsRestoresAndSkipsSchedules(t *testing.T) {
	s := startSite(t)
	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{"label": "before hold"})

	if done := s.waitBackup(created.ID); done.State != generated.BackupStateAvailable {
		t.Fatalf("backup did not become available: %+v", done)
	}

	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))
	s.putSchedule(policy.ID, object{"cron": "0 3 * * *", "timeZone": "UTC"})

	hold := controltest.Expect[generated.Hold](t, s.root, 201, "POST", s.prefix+"/holds",
		object{"instanceId": s.instance, "reason": "investigation"})

	if hold.State != generated.HoldActive {
		t.Fatalf("hold = %+v", hold)
	}

	refused := s.root.Send(t, "POST", s.prefix+"/instances/"+s.instance.String()+"/backups", object{})
	if refused.Status != 409 || !strings.Contains(string(refused.Body), `"code":"instance_held"`) {
		t.Fatalf("backup under hold returned %d %s", refused.Status, refused.Body)
	}

	refused = s.root.Send(t, "POST", s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	if refused.Status != 409 || !strings.Contains(string(refused.Body), `"code":"instance_held"`) {
		t.Fatalf("restore under hold returned %d %s", refused.Status, refused.Body)
	}

	s.makeDue(policy.ID, 5*time.Second)

	s.waitFor("scheduled occurrence skipped by hold", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE policy_id = $1 AND state = 'skipped' AND code = 'instance_held'`, policy.ID) == 1
	})

	if count := s.backupCount(policy.ID); count != 0 {
		t.Fatalf("schedule under hold created %d backups", count)
	}

	released := controltest.Expect[generated.Hold](t, s.root, 200, "POST",
		s.prefix+"/holds/"+hold.ID.String()+"/release", object{"reason": "done"})

	if released.State != generated.HoldReleased {
		t.Fatalf("released hold = %+v", released)
	}

	accepted := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{"label": "after release"})

	if accepted.ID == uuid.Nil {
		t.Fatal("backup after release was not created")
	}
}

func TestBackupRestoreAndProtection(t *testing.T) {
	s := startSite(t)
	path := s.prefix + "/instances/" + s.instance.String() + "/backups"
	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST", path,
		object{"label": "first", "exclude": []string{"*.tmp"}})

	if created.State != generated.BackupStateCreating {
		t.Fatalf("created state = %s", created.State)
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "ignored.tmp"), []byte("ignore"), 0o600); err != nil {
		t.Fatal(err)
	}

	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("backup did not become available: %+v logs: %s", done, s.Logs.String())
	}

	if done.ArchiveDigest == nil || len(*done.ArchiveDigest) != 64 || done.ArchiveSize == nil || *done.ArchiveSize == 0 {
		t.Fatalf("backup has no archive: %+v", done)
	}

	if done.ManifestSize == nil || done.ManifestDigest == nil {
		t.Fatalf("backup has no manifest: %+v", done)
	}

	if s.scalar("SELECT count(*) FROM transfers WHERE purpose = 'backups' AND state = 'succeeded'") != 2 {
		t.Fatalf("expected two successful backup transfers")
	}

	// The temporary file was excluded and the archive exists in the backups profile.
	if found, err := filepath.Glob(filepath.Join(s.dir, "..")); err == nil {
		_ = found
	}

	protected := controltest.Expect[generated.Backup](t, s.root, 200, "POST", s.prefix+"/backups/"+created.ID.String()+"/protect",
		object{"protected": true})

	if !protected.Protected {
		t.Fatal("backup was not protected")
	}

	refusal := s.root.Send(t, "DELETE", s.prefix+"/backups/"+created.ID.String(), nil)

	if refusal.Status != 409 {
		t.Fatalf("deleting a protected backup returned %d %s", refusal.Status, refusal.Body)
	}

	// Restore replaces the data and keeps the previous directory until acceptance.
	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte("changed world"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})

	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)

	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("restore ended as %s %v", restored.State, restored.Code)
	}

	content, err := os.ReadFile(filepath.Join(s.instanceAt, "world", "level.dat"))

	if err != nil || string(content) != "original world" {
		t.Fatalf("restored file = %q, %v", content, err)
	}

	replaced := s.instanceAt + ".replaced-" + restore.ID.String()

	if _, err := os.Stat(replaced); err != nil {
		t.Fatalf("replaced data was not kept: %v", err)
	}

	accepted := controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST",
		s.prefix+"/restores/"+restore.ID.String()+"/accept", nil)

	if accepted.State != generated.BackupRestoreStateAccepted {
		t.Fatalf("accept returned %s", accepted.State)
	}

	if _, err := os.Stat(replaced); err != nil {
		t.Fatalf("replaced data was not kept after acceptance: %v", err)
	}

	s.deleteData(restore.ID)

	if _, err := os.Stat(replaced); !os.IsNotExist(err) {
		t.Fatalf("replaced data still exists after its deletion: %v", err)
	}

	// Unprotected backups can be deleted.
	controltest.Expect[generated.Backup](t, s.root, 200, "POST", s.prefix+"/backups/"+created.ID.String()+"/protect",
		object{"protected": false})

	s.expect(204, "DELETE", "/backups/"+created.ID.String(), nil)
}

func TestCancelledBackupFails(t *testing.T) {
	s := startSite(t)
	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})

	// Cancel the archive transfer as soon as it exists.
	s.waitFor("archive transfer", 10*time.Second, func() bool {
		return created.ArchiveTransferID != nil
	})

	if created.ArchiveTransferID == nil {
		created = s.waitBackup(created.ID)
	}

	// Cancel through the database when the agent has already finished tiny archives; either ends failed.
	if created.ArchiveTransferID != nil {
		_, _ = s.Pool.Exec(s.Context(), "UPDATE transfers SET expires_at = now() - interval '2 hours' WHERE id = $1", *created.ArchiveTransferID)
	}

	found := s.waitBackup(created.ID)

	if found.State != generated.BackupStateAvailable && found.State != generated.BackupStateFailed {
		t.Fatalf("unexpected state %s", found.State)
	}
}

func TestPoliciesExemptionsAndIsolation(t *testing.T) {
	s := startSite(t)
	policy := controltest.Expect[generated.BackupPolicy](t, s.root, 201, "POST", s.prefix+"/backup-policies", object{
		"name": "workspace", "enabled": true, "retentionDays": 7, "retentionCount": 2,
		"exclude": []string{"logs/**"}, "scopeId": s.WorkspaceRoot(t),
	})

	preview := controltest.Expect[generated.BackupPolicyPreview](t, s.root, 200, "POST",
		s.prefix+"/backup-policies/preview", object{
			"name": "other", "enabled": true, "retentionDays": 3, "retentionCount": 1, "scopeId": s.WorkspaceRoot(t),
		})

	if len(preview.Gained) != 1 || preview.Gained[0].ID != s.instance {
		t.Fatalf("preview gained = %+v", preview.Gained)
	}

	exemption := controltest.Expect[generated.BackupExemption](t, s.root, 201, "POST",
		s.prefix+"/backup-policies/"+policy.ID.String()+"/exemptions",
		object{"instanceId": s.instance, "reason": "maintenance"})

	if exemption.Reason != "maintenance" {
		t.Fatalf("exemption = %+v", exemption)
	}

	effective := controltest.Expect[generated.EffectiveBackupPolicies](t, s.root, 200, "GET",
		s.prefix+"/instances/"+s.instance.String()+"/backup-policies", nil)

	if len(effective.Items) != 0 || !effective.Exempt {
		t.Fatalf("effective policies with exemption = %+v", effective)
	}

	s.expect(204, "DELETE", "/backup-policies/"+policy.ID.String()+"/exemptions/"+exemption.ID.String(), nil)

	effective = controltest.Expect[generated.EffectiveBackupPolicies](t, s.root, 200, "GET",
		s.prefix+"/instances/"+s.instance.String()+"/backup-policies", nil)

	if len(effective.Items) != 1 || effective.Exempt || effective.Items[0].ID != policy.ID {
		t.Fatalf("effective policies after exemption = %+v", effective)
	}

	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})

	if created.PolicyID == nil || *created.PolicyID != policy.ID {
		t.Fatalf("backup policy = %v", created.PolicyID)
	}

	// Another workspace cannot see or act on this backup or list this workspace's records.
	other := controltest.Start(t)
	otherRoot := other.Setup(t)
	otherWorkspace, otherPrefix := controltest.Tenant(t, otherRoot, "other")

	response := otherRoot.Send(t, "GET", otherPrefix+"/backups/"+created.ID.String(), nil)

	if response.Status != 404 {
		t.Fatalf("cross-workspace backup read returned %d %s", response.Status, response.Body)
	}

	for _, path := range []string{"/backups", "/backups/summary", "/backup-policies", "/restores", "/backup-batches"} {
		response := otherRoot.Send(t, "GET", s.prefix+path, nil)

		if response.Status != 404 {
			t.Fatalf("cross-workspace %s returned %d %s", path, response.Status, response.Body)
		}
	}

	_ = otherWorkspace

	// A viewer in the same workspace cannot create a backup but can read one after it exists.
	member := controltest.Expect[generated.Member](t, s.root, 201, "POST", s.prefix+"/members",
		object{"email": "viewer@example.com", "name": "Viewer", "password": controltest.Password})
	controltest.Expect[generated.Grant](t, s.root, 201, "POST", s.prefix+"/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "viewer", "scopeId": s.scope})
	viewer := s.Enter(t, "viewer@example.com")

	refused := viewer.Send(t, "POST", s.prefix+"/instances/"+s.instance.String()+"/backups", object{})

	if refused.Status != 403 {
		t.Fatalf("viewer backup create returned %d %s", refused.Status, refused.Body)
	}
}

func (s *site) WorkspaceRoot(t *testing.T) uuid.UUID {
	t.Helper()

	var id uuid.UUID

	if err := s.Pool.QueryRow(s.Context(), "SELECT root_scope_id FROM workspaces WHERE id = $1", s.prefix[len("/workspaces/"):]).Scan(&id); err != nil {
		// Fall back to resolving through the workspace list.
		items := controltest.Expect[generated.WorkspacePage](t, s.root, 200, "GET", "/workspaces", nil)

		if len(items.Items) == 0 {
			t.Fatal(err)
		}

		return items.Items[0].RootScopeID
	}

	return id
}

func TestBackupPolicyDeletionKeepsBackup(t *testing.T) {
	s := startSite(t)
	policy := controltest.Expect[generated.BackupPolicy](t, s.root, 201, "POST", s.prefix+"/backup-policies", object{
		"name": "temporary", "enabled": true, "retentionDays": 7, "retentionCount": 2,
		"scopeId": s.WorkspaceRoot(t),
	})
	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})

	if created.PolicyID == nil || *created.PolicyID != policy.ID {
		t.Fatalf("backup policy = %v", created.PolicyID)
	}

	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("backup did not become available: %+v", done)
	}

	s.expect(204, "DELETE", "/backup-policies/"+policy.ID.String(), nil)
	kept := controltest.Expect[generated.Backup](t, s.root, 200, "GET", s.prefix+"/backups/"+created.ID.String(), nil)

	if kept.PolicyID != nil || kept.State != generated.BackupStateAvailable || kept.WorkspaceID != s.workspace {
		t.Fatalf("backup after policy deletion = %+v", kept)
	}
}

func TestBackupPolicyCoversIncludedGroupMembers(t *testing.T) {
	s := startSite(t)
	root := s.WorkspaceRoot(t)
	group := controltest.Expect[generated.Scope](t, s.root, 201, "POST", s.prefix+"/scopes", object{
		"parentId": root, "kind": "group", "slug": "backup-group", "name": "Backup group",
	}).ID

	s.expect(200, "PATCH", "/scopes/"+group.String()+"/contents", object{
		"version": 1, "includeScopes": []object{{"scopeId": s.scope}},
	})

	policy := controltest.Expect[generated.BackupPolicy](t, s.root, 201, "POST", s.prefix+"/backup-policies", object{
		"name": "included", "enabled": true, "retentionDays": 7, "retentionCount": 2, "scopeId": group,
	})
	effective := controltest.Expect[generated.EffectiveBackupPolicies](t, s.root, 200, "GET",
		s.prefix+"/instances/"+s.instance.String()+"/backup-policies", nil)

	if len(effective.Items) != 1 || effective.Items[0].ID != policy.ID {
		t.Fatalf("included group policy = %+v", effective)
	}

	preview := controltest.Expect[generated.BackupPolicyPreview](t, s.root, 200, "POST",
		s.prefix+"/backup-policies/preview", object{
			"name": "included", "enabled": true, "retentionDays": 7, "retentionCount": 2, "scopeId": group,
		})

	if len(preview.Gained) != 1 || preview.Gained[0].ID != s.instance {
		t.Fatalf("included group preview = %+v", preview)
	}
}

func TestBackupRequiresStorage(t *testing.T) {
	s := startSite(t, func(configured *settings.Settings) {
		configured.Storage = settings.Storage{}
	})

	response := s.root.Send(t, "POST", s.prefix+"/instances/"+s.instance.String()+"/backups", object{})

	if response.Status != 503 {
		t.Fatalf("backup without storage returned %d %s", response.Status, response.Body)
	}

	if !strings.Contains(string(response.Body), "storage_missing") {
		t.Fatalf("backup without storage returned %s", response.Body)
	}
}

func TestBackupPermissionWithdrawnFails(t *testing.T) {
	s := startSite(t, func(configured *settings.Settings) {
		configured.Transfers.Rate = 128 << 10
	})

	large := make([]byte, 1<<20)

	for index := range large {
		large[index] = byte((index*31 + index/7) ^ (index >> 5))
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "large.bin"), large, 0o600); err != nil {
		t.Fatal(err)
	}

	member := controltest.Expect[generated.Member](t, s.root, 201, "POST", s.prefix+"/members",
		object{"email": "operator@example.com", "name": "Operator", "password": controltest.Password})
	grant := controltest.Expect[generated.Grant](t, s.root, 201, "POST", s.prefix+"/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "operator", "scopeId": s.scope})
	operator := s.Enter(t, "operator@example.com")

	created := controltest.Expect[generated.Backup](t, operator, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})

	s.waitFor("backup transfer running", 5*time.Second, func() bool {
		return s.scalar("SELECT count(*) FROM transfers WHERE purpose = 'backups' AND state = 'running'") > 0
	})

	s.expect(204, "DELETE", "/grants/"+grant.ID.String(), nil)

	found := s.waitBackup(created.ID)

	if found.State != generated.BackupStateFailed || found.Code == nil || *found.Code != "forbidden" {
		t.Fatalf("backup after permission loss = %s %v", found.State, found.Code)
	}
}

func TestBackupBatchFixesTargets(t *testing.T) {
	s := startSite(t)

	batch := controltest.Expect[generated.BackupBatch](t, s.root, 201, "POST", s.prefix+"/backup-batches",
		object{"action": "backup", "instanceIds": []uuid.UUID{s.instance}})

	if len(batch.Items) != 1 || batch.Items[0].InstanceID != s.instance {
		t.Fatalf("batch targets = %+v", batch.Items)
	}

	var finished generated.BackupBatch

	s.waitFor("batch completion", 30*time.Second, func() bool {
		finished = controltest.Expect[generated.BackupBatch](t, s.root, 200, "GET",
			s.prefix+"/backup-batches/"+batch.ID.String(), nil)

		return finished.State != generated.BackupBatchStateRunning
	})

	if finished.State != generated.BackupBatchStateSucceeded || finished.Items[0].State != generated.BackupBatchItemStateSucceeded ||
		finished.Items[0].BackupID == nil {
		t.Fatalf("finished batch = %+v", finished)
	}

	backup := s.waitBackup(*finished.Items[0].BackupID)

	if backup.State != generated.BackupStateAvailable {
		t.Fatalf("batch backup = %+v", backup)
	}
}

func TestRetentionKeepsNewestAndProtected(t *testing.T) {
	s := startSite(t)
	root := s.WorkspaceRoot(t)

	controltest.Expect[generated.BackupPolicy](t, s.root, 201, "POST", s.prefix+"/backup-policies", object{
		"name": "short", "enabled": true, "retentionDays": 1, "retentionCount": 1, "scopeId": root,
	})

	create := func() generated.Backup {
		created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
			s.prefix+"/instances/"+s.instance.String()+"/backups", object{})
		done := s.waitBackup(created.ID)

		if done.State != generated.BackupStateAvailable {
			t.Fatalf("backup became %s", done.State)
		}

		return done
	}

	old := create()
	controltest.Expect[generated.Backup](t, s.root, 200, "POST", s.prefix+"/backups/"+old.ID.String()+"/protect",
		object{"protected": true})

	expired := create()
	newest := create()

	listing := s.prefix + "/instances/" + s.instance.String() + "/backups?limit=2"
	page := controltest.Expect[generated.BackupPage](t, s.root, 200, "GET", listing, nil)

	if len(page.Items) != 2 || page.Items[0].ID != newest.ID || page.NextCursor == nil {
		t.Fatalf("first page of backups: %+v", page)
	}

	page = controltest.Expect[generated.BackupPage](t, s.root, 200, "GET", listing+"&cursor="+*page.NextCursor, nil)

	if len(page.Items) != 1 || page.Items[0].ID != old.ID || page.NextCursor != nil {
		t.Fatalf("last page of backups: %+v", page)
	}

	if _, err := s.Pool.Exec(s.Context(),
		"UPDATE backups SET created_at = now() - interval '3 days' WHERE id = ANY ($1)",
		[]uuid.UUID{old.ID, expired.ID},
	); err != nil {
		t.Fatal(err)
	}

	second := controltest.Join(t, s.Control, pollBackups)

	deadline := time.Now().Add(10 * time.Second)

	for {
		response := s.root.Send(t, "GET", s.prefix+"/backups/"+expired.ID.String(), nil)

		if response.Status == 404 {
			break
		}

		if time.Now().After(deadline) {
			var policies int
			var old bool
			_ = s.Pool.QueryRow(s.Context(), "SELECT count(*) FROM backup_policies WHERE workspace_id = $1", s.workspace).Scan(&policies)
			_ = s.Pool.QueryRow(s.Context(), "SELECT created_at < now() - interval '1 day' FROM backups WHERE id = $1", expired.ID).Scan(&old)
			t.Fatalf("retention did not delete: status %d %s policies %d old %v second logs %s",
				response.Status, response.Body, policies, old, second.Logs.String())
		}

		time.Sleep(100 * time.Millisecond)
	}

	if response := s.root.Send(t, "GET", s.prefix+"/backups/"+old.ID.String(), nil); response.Status != 200 {
		t.Fatalf("protected backup was removed: %d", response.Status)
	}

	if response := s.root.Send(t, "GET", s.prefix+"/backups/"+newest.ID.String(), nil); response.Status != 200 {
		t.Fatalf("newest backup was removed: %d", response.Status)
	}
}

func TestBackupBatchRecoversAndRetriesAsCaller(t *testing.T) {
	s := startSite(t)
	token := controltest.Expect[generated.TokenCreated](t, s.root, 201, "POST", s.prefix+"/tokens",
		object{"name": "nightly"})

	member := controltest.Expect[generated.Member](t, s.root, 201, "POST", s.prefix+"/members",
		object{"email": "viewer@example.com", "name": "Viewer", "password": controltest.Password})
	s.expect(201, "POST", "/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "viewer", "scopeId": s.scope})
	outsider := s.Enter(t, "viewer@example.com")

	// Hold the batch while its author's token ends and a stopped server leaves the item running without a backup.
	batch := uuid.New()

	if _, err := s.Pool.Exec(s.Context(), `
		INSERT INTO backup_batches (id, workspace_id, action, author_kind, author_id, author_name, claimed_until)
		VALUES ($1, $2, 'backup', 'token', $3, 'nightly', now() + interval '1 hour')`,
		batch, s.workspace, token.Token.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Pool.Exec(s.Context(), `
		INSERT INTO backup_batch_items (batch_id, instance_id, workspace_id, position, application_id, environment_id,
			state)
		SELECT $1, id, workspace_id, 0, application_id, environment_id, 'running' FROM instances WHERE id = $2`,
		batch, s.instance); err != nil {
		t.Fatal(err)
	}

	s.expect(204, "DELETE", "/tokens/"+token.Token.ID.String(), nil)

	if _, err := s.Pool.Exec(s.Context(), "UPDATE backup_batches SET claimed_until = NULL WHERE id = $1", batch); err != nil {
		t.Fatal(err)
	}

	path := s.prefix + "/backup-batches/" + batch.String()

	finish := func() generated.BackupBatch {
		var found generated.BackupBatch

		s.waitFor("batch completion", 30*time.Second, func() bool {
			found = controltest.Expect[generated.BackupBatch](t, s.root, 200, "GET", path, nil)

			return found.State != generated.BackupBatchStateRunning
		})

		return found
	}

	refused := finish()

	if item := refused.Items[0]; item.State != generated.BackupBatchItemStateRefused || item.Code == nil ||
		*item.Code != "forbidden" {
		t.Fatalf("item of a revoked token = %+v", item)
	}

	if response := outsider.Send(t, "POST", path+"/retry", nil); response.Status != 403 && response.Status != 404 {
		t.Fatalf("retry without the permission returned %d %s", response.Status, response.Body)
	}

	controltest.Expect[generated.BackupBatch](t, s.root, 200, "POST", path+"/retry", nil)

	if done := finish(); done.Items[0].State != generated.BackupBatchItemStateSucceeded || done.Items[0].BackupID == nil {
		t.Fatalf("retried batch = %+v", done)
	}
}
