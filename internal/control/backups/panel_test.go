package backups_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

type archiveFile struct {
	Path string

	Content string

	Link string
}

func tarGz(t *testing.T, files ...archiveFile) []byte {
	t.Helper()

	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(compressed)

	for _, file := range files {
		header := &tar.Header{
			Name: file.Path, Mode: 0o644, ModTime: time.Unix(1700000000, 0).UTC(),
		}

		if file.Link != "" {
			header.Typeflag = tar.TypeSymlink
			header.Linkname = file.Link
		} else {
			header.Typeflag = tar.TypeReg
			header.Size = int64(len(file.Content))
		}

		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}

		if file.Link == "" {
			if _, err := writer.Write([]byte(file.Content)); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}

	return buffer.Bytes()
}

func panelSite(t *testing.T) (*site, *assettest.Fake, asset.Access) {
	t.Helper()

	fake := &assettest.Fake{}
	access := fake.Serve(t)
	backupsDir := t.TempDir()

	start := startSite(t, func(configured *settings.Settings) {
		configured.Storage = settings.Storage{
			Profiles: map[string]settings.Profile{
				"backups": {Directory: backupsDir},
				"panel": {
					Remotes: map[asset.Purpose]asset.Access{asset.PurposeImports: access},
				},
			},
			Purposes: map[asset.Purpose]string{asset.PurposeBackups: "backups"},
		}
	})

	return start, fake, access
}

func saveOriginal(t *testing.T, access asset.Access, key string, content []byte) {
	t.Helper()

	if err := asset.NewRemote(access).Save(t.Context(), key, content); err != nil {
		t.Fatal(err)
	}
}

func readOnly(fake *assettest.Fake) {
	fake.Denied = []string{
		"s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListBucketMultipartUploads",
		"s3:ListMultipartUploadParts",
	}
}

func importPanel(
	t *testing.T,
	site *site,
	panel string,
	backupID, serverID uuid.UUID,
	name string,
	content []byte,
	checksum, profile, key string,
	locked bool,
) generated.Backup {
	t.Helper()

	return controltest.Expect[generated.Backup](t, site.root, 201, "POST", site.prefix+"/backups/imports", object{
		"instanceId": site.instance, "panel": panel, "panelBackupId": backupID, "serverId": serverID,
		"name": name, "size": len(content), "checksum": checksum,
		"completedAt": time.Now().UTC().Format(time.RFC3339), "locked": locked,
		"ignoredFiles": []string{"logs/**"}, "profile": profile, "key": key,
	})
}

func TestPanelBackupImportRestoreHandoverAndDeletion(t *testing.T) {
	s, fake, access := panelSite(t)
	original := tarGz(t,
		archiveFile{Path: ".pelicanconfig", Content: "SECRET=value"},
		archiveFile{Path: "world/level.dat", Content: "panel world"},
		archiveFile{Path: "world/readme.txt", Content: "hello"},
	)

	serverID, backupID := uuid.New(), uuid.New()
	key := serverID.String() + "/" + backupID.String() + ".tar.gz"

	saveOriginal(t, access, key, original)
	readOnly(fake)

	sum := sha1.Sum(original)
	checksum := "sha1:" + hex.EncodeToString(sum[:])

	imported := importPanel(t, s, "pterodactyl", backupID, serverID, "panel first", original, checksum, "panel", key, false)

	if imported.Owner != generated.External || imported.Source != generated.BackupSourceImport ||
		imported.State != generated.BackupStateAvailable {
		t.Fatalf("imported = %+v", imported)
	}

	if imported.ExternalPanel == nil || *imported.ExternalPanel != generated.BackupExternalPanelPterodactyl ||
		imported.ExternalChecksum == nil || *imported.ExternalChecksum != checksum ||
		imported.ArchiveDigest == nil || len(*imported.ArchiveDigest) != 64 ||
		imported.ManifestDigest == nil || len(*imported.ManifestDigest) != 64 {
		t.Fatalf("imported metadata = %+v", imported)
	}

	// A repeated import updates the same record.
	again := controltest.Expect[generated.Backup](t, s.root, 200, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": backupID, "serverId": serverID,
		"name": "panel renamed", "size": len(original), "checksum": checksum,
		"completedAt": time.Now().UTC().Format(time.RFC3339), "profile": "panel", "key": key,
	})
	if again.ID != imported.ID || again.ExternalName == nil || *again.ExternalName != "panel renamed" {
		t.Fatalf("repeated import = %+v", again)
	}

	if s.scalar("SELECT count(*) FROM backups WHERE workspace_id = $1", s.workspace) != 1 {
		t.Fatal("repeated import created a second record")
	}

	// Restore directly from the read-only import profile.
	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+imported.ID.String()+"/restore", object{})

	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)
	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("external restore = %s %v logs %s", restored.State, restored.Code, s.Logs.String())
	}

	content, err := os.ReadFile(filepath.Join(s.instanceAt, "world", "level.dat"))
	if err != nil || string(content) != "panel world" {
		t.Fatalf("restored file = %q, %v", content, err)
	}

	if _, err := os.Stat(filepath.Join(s.instanceAt, ".pelicanconfig")); !os.IsNotExist(err) {
		t.Fatalf("Pelican settings entry was restored: %v", err)
	}

	controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST",
		s.prefix+"/restores/"+restore.ID.String()+"/accept", nil)
	s.waitRestore(restore.ID, generated.BackupRestoreStateAccepted)

	// A locked panel backup is protected until it is unprotected or handed over.
	second := tarGz(t, archiveFile{Path: "world/level.dat", Content: "second panel world"})
	secondID := uuid.New()
	secondKey := serverID.String() + "/" + secondID.String() + ".tar.gz"
	fake.Denied = nil
	saveOriginal(t, access, secondKey, second)
	readOnly(fake)

	sum = sha1.Sum(second)
	locked := importPanel(
		t, s, "pelican", secondID, serverID, "locked backup", second, "sha1:"+hex.EncodeToString(sum[:]),
		"panel", secondKey, true,
	)

	if !locked.Protected || locked.ExternalLocked == nil || !*locked.ExternalLocked {
		t.Fatalf("locked import = %+v", locked)
	}

	controltest.Refuse(t, s.root, "backup_protected", "DELETE", s.prefix+"/backups/"+locked.ID.String(), nil)

	handed := controltest.Expect[generated.Backup](t, s.root, 200, "POST",
		s.prefix+"/backups/"+locked.ID.String()+"/handover", object{})

	if handed.Owner != generated.Runtime || handed.OriginalProfile == nil || *handed.OriginalProfile != "panel" ||
		handed.ArchiveProfile == nil || *handed.ArchiveProfile != "backups" ||
		handed.ManifestProfile == nil || *handed.ManifestProfile != "backups" || handed.HandoverAt == nil ||
		!handed.Protected {
		t.Fatalf("handed over = %+v", handed)
	}

	if !looseContains(fake.Keys(), secondKey) {
		t.Fatalf("original archive disappeared after handover: %v", fake.Keys())
	}

	// The Runtime copy restores without the original archive.
	fake.Denied = nil
	_ = asset.NewRemote(access).Discard(t.Context(), secondKey)
	readOnly(fake)

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte("changed again"), 0o600); err != nil {
		t.Fatal(err)
	}

	restore = controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+locked.ID.String()+"/restore", object{})
	restored = s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)

	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("handover restore = %s %v logs %s", restored.State, restored.Code, s.Logs.String())
	}

	content, err = os.ReadFile(filepath.Join(s.instanceAt, "world", "level.dat"))
	if err != nil || string(content) != "second panel world" {
		t.Fatalf("handover restored file = %q, %v", content, err)
	}

	controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST",
		s.prefix+"/restores/"+restore.ID.String()+"/accept", nil)
	s.waitRestore(restore.ID, generated.BackupRestoreStateAccepted)

	// Deleting the Runtime copy removes its copies but never a panel original.
	controltest.Expect[generated.Backup](t, s.root, 200, "POST",
		s.prefix+"/backups/"+locked.ID.String()+"/protect", object{"protected": false})
	s.expect(204, "DELETE", "/backups/"+locked.ID.String(), nil)

	// The first external record can be deleted, leaving the original archive in place.
	s.expect(204, "DELETE", "/backups/"+imported.ID.String(), nil)

	if fake.Keys() == nil || !looseContains(fake.Keys(), key) {
		t.Fatalf("deleting the external record removed the original: %v", fake.Keys())
	}

	if s.scalar("SELECT count(*) FROM backups WHERE workspace_id = $1", s.workspace) != 0 {
		t.Fatal("records were not deleted")
	}
}

func looseContains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}

	return false
}

func TestPanelBackupImportFailuresMissingAndUnverified(t *testing.T) {
	s, fake, access := panelSite(t)
	archive := tarGz(t, archiveFile{Path: "world/level.dat", Content: "world"})
	serverID := uuid.New()

	save := func(name string, content []byte) (uuid.UUID, string) {
		id := uuid.New()
		key := serverID.String() + "/" + id.String() + ".tar.gz"
		fake.Denied = nil
		saveOriginal(t, access, key, content)
		readOnly(fake)

		return id, key
	}

	// Missing object is imported as missing, with a stable code and no readable archive.
	missingID := uuid.New()
	missingKey := serverID.String() + "/" + missingID.String() + ".tar.gz"

	missing := controltest.Expect[generated.Backup](t, s.root, 201, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": missingID, "serverId": serverID,
		"name": "gone", "size": len(archive), "completedAt": time.Now().UTC().Format(time.RFC3339),
		"profile": "panel", "key": missingKey,
	})
	if missing.State != generated.BackupStateMissing || missing.Code == nil || *missing.Code != "backup_missing" {
		t.Fatalf("missing import = %+v", missing)
	}

	controltest.Refuse(t, s.root, "backup_missing", "POST", s.prefix+"/backups/"+missing.ID.String()+"/restore",
		object{})

	// A wrong checksum is refused and creates no record.
	badID, badKey := save("bad", archive)
	sum := sha256.Sum256([]byte("something else"))
	response := s.root.Send(t, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": badID, "serverId": serverID,
		"name": "bad", "size": len(archive), "checksum": "sha256:" + hex.EncodeToString(sum[:]),
		"completedAt": time.Now().UTC().Format(time.RFC3339), "profile": "panel", "key": badKey,
	})
	if response.Status != 422 || !strings.Contains(string(response.Body), "digest_mismatch") {
		t.Fatalf("checksum mismatch returned %d %s", response.Status, response.Body)
	}

	if s.scalar("SELECT count(*) FROM backups WHERE external_uuid = $1", badID) != 0 {
		t.Fatal("a mismatched archive created a record")
	}

	// A recorded size that differs from the object is refused.
	sizeID, sizeKey := save("size", archive)
	response = s.root.Send(t, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": sizeID, "serverId": serverID,
		"name": "size", "size": len(archive) + 1, "completedAt": time.Now().UTC().Format(time.RFC3339),
		"profile": "panel", "key": sizeKey,
	})
	if response.Status != 422 || !strings.Contains(string(response.Body), "size_mismatch") {
		t.Fatalf("size mismatch returned %d %s", response.Status, response.Body)
	}

	// A profile without imports credentials is not an import source.
	response = s.root.Send(t, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": uuid.New(), "serverId": serverID,
		"name": "wrong profile", "size": len(archive), "completedAt": time.Now().UTC().Format(time.RFC3339),
		"profile": "backups", "key": "some/key.tar.gz",
	})
	if response.Status != 503 || !strings.Contains(string(response.Body), "storage_missing") {
		t.Fatalf("wrong profile returned %d %s", response.Status, response.Body)
	}

	// Links cannot be verified or unpacked safely.
	linked := tarGz(t, archiveFile{Path: "world/link", Link: "/etc/passwd"})
	linkID, linkKey := save("link", linked)
	response = s.root.Send(t, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": linkID, "serverId": serverID,
		"name": "link", "size": len(linked), "completedAt": time.Now().UTC().Format(time.RFC3339),
		"profile": "panel", "key": linkKey,
	})
	if response.Status != 422 || !strings.Contains(string(response.Body), "archive_invalid") {
		t.Fatalf("link archive returned %d %s", response.Status, response.Body)
	}

	// A known checksum with an unverified (missing) checksum needs explicit confirmation to restore.
	unverifiedID, unverifiedKey := save("unverified", archive)
	unverified := importPanel(t, s, "pelican", unverifiedID, serverID, "unverified", archive, "", "panel", unverifiedKey, false)

	if unverified.State != generated.BackupStateAvailable || unverified.ExternalChecksum != nil {
		t.Fatalf("unverified import = %+v", unverified)
	}

	controltest.Refuse(t, s.root, "backup_unverified", "POST",
		s.prefix+"/backups/"+unverified.ID.String()+"/restore", object{})

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+unverified.ID.String()+"/restore", object{"confirmUnverified": true})
	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)
	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("confirmed restore = %s %v logs %s", restored.State, restored.Code, s.Logs.String())
	}

	// A viewer cannot import, and the attempts are audited without archive contents.
	member := controltest.Expect[generated.Member](t, s.root, 201, "POST", s.prefix+"/members",
		object{"email": "panel-viewer@example.com", "name": "Viewer", "password": controltest.Password})
	controltest.Expect[generated.Grant](t, s.root, 201, "POST", s.prefix+"/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "viewer", "scopeId": s.scope})
	viewer := s.Enter(t, "panel-viewer@example.com")

	response = viewer.Send(t, "POST", s.prefix+"/backups/imports", object{
		"instanceId": s.instance, "panel": "pterodactyl", "panelBackupId": uuid.New(), "serverId": serverID,
		"name": "forbidden", "size": len(archive), "completedAt": time.Now().UTC().Format(time.RFC3339),
		"profile": "panel", "key": "some/key.tar.gz",
	})
	if response.Status != 403 {
		t.Fatalf("viewer import returned %d %s", response.Status, response.Body)
	}

	var audits int
	if err := s.Pool.QueryRow(s.Context(),
		"SELECT count(*) FROM audits WHERE workspace_id = $1 AND action = 'backup.imported' AND resource_id = $2",
		s.workspace, unverified.ID,
	).Scan(&audits); err != nil || audits == 0 {
		t.Fatalf("import audit = %d, %v", audits, err)
	}
}

func TestBackupProfileS3CompatibleAndExternalRetention(t *testing.T) {
	fake := &assettest.Fake{}
	access := fake.Serve(t)

	s := startSite(t, func(configured *settings.Settings) {
		configured.Storage = settings.Storage{
			Profiles: map[string]settings.Profile{
				"objects": {Remotes: map[asset.Purpose]asset.Access{asset.PurposeBackups: access}},
			},
			Purposes: map[asset.Purpose]string{asset.PurposeBackups: "objects"},
		}
	})

	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})
	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable || done.ArchiveProfile == nil || *done.ArchiveProfile != "objects" {
		t.Fatalf("S3 backup = %+v logs %s", done, s.Logs.String())
	}

	foundArchive := false

	for _, key := range fake.Keys() {
		if strings.HasPrefix(key, "backups/"+s.workspace.String()+"/archive/") {
			foundArchive = true
		}
	}

	if !foundArchive {
		t.Fatalf("backup objects = %v", fake.Keys())
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)
	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("S3 restore = %s %v logs %s", restored.State, restored.Code, s.Logs.String())
	}

	content, err := os.ReadFile(filepath.Join(s.instanceAt, "world", "level.dat"))
	if err != nil || string(content) != "original world" {
		t.Fatalf("S3 restored file = %q, %v", content, err)
	}

	controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST",
		s.prefix+"/restores/"+restore.ID.String()+"/accept", nil)
	s.waitRestore(restore.ID, generated.BackupRestoreStateAccepted)

	s.expect(204, "DELETE", "/backups/"+created.ID.String(), nil)

	left := 0

	for _, key := range fake.Keys() {
		if strings.HasPrefix(key, "backups/"+s.workspace.String()+"/") {
			left++
		}
	}

	if left != 0 {
		t.Fatalf("deleted backup left %d objects: %v", left, fake.Keys())
	}
}

func TestExternalBackupsIgnoreRetention(t *testing.T) {
	s, fake, access := panelSite(t)
	archive := tarGz(t, archiveFile{Path: "world/level.dat", Content: "keep me"})
	serverID, backupID := uuid.New(), uuid.New()
	key := serverID.String() + "/" + backupID.String() + ".tar.gz"

	saveOriginal(t, access, key, archive)
	readOnly(fake)

	sum := sha1.Sum(archive)
	imported := importPanel(
		t, s, "pterodactyl", backupID, serverID, "old external", archive,
		"sha1:"+hex.EncodeToString(sum[:]), "panel", key, false,
	)

	controltest.Expect[generated.BackupPolicy](t, s.root, 201, "POST", s.prefix+"/backup-policies", object{
		"name": "short", "enabled": true, "retentionDays": 1, "retentionCount": 1,
		"scopeId": s.WorkspaceRoot(t),
	})

	if _, err := s.Pool.Exec(s.Context(),
		"UPDATE backups SET created_at = now() - interval '90 days' WHERE id = $1", imported.ID); err != nil {
		t.Fatal(err)
	}

	probe := uuid.New()

	if _, err := s.Pool.Exec(s.Context(), `
		INSERT INTO backups (id, workspace_id, instance_id, application_id, environment_id, source, owner, state,
			author_kind, author_id, author_name, created_at, updated_at)
		SELECT $1, workspace_id, instance_id, application_id, environment_id, 'manual', 'runtime', 'failed',
			author_kind, author_id, author_name, now() - interval '60 days', now() - interval '60 days'
		FROM backups WHERE id = $2`, probe, imported.ID); err != nil {
		t.Fatal(err)
	}

	_ = controltest.Join(t, s.Control, pollBackups)

	s.waitFor("the retention sweep to remove an expired runtime backup", 10*time.Second, func() bool {
		return s.scalar("SELECT count(*) FROM backups WHERE id = $1", probe) == 0
	})

	if response := s.root.Send(t, "GET", s.prefix+"/backups/"+imported.ID.String(), nil); response.Status != 200 {
		t.Fatalf("retention removed an external backup: %d %s", response.Status, response.Body)
	}
}
