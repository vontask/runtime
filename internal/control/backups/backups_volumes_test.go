package backups_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (s *site) volumeDir(name string) string {
	return filepath.Join(s.dir, "volumes", s.instance.String(), name)
}

func (s *site) write(path string, content string) {
	s.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		s.Fatal(err)
	}
}

func (s *site) read(path string) string {
	s.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		return ""
	}

	return string(content)
}

func (s *site) exists(path string) bool {
	s.Helper()

	_, err := os.Lstat(path)
	return err == nil
}

func TestBackupRestoreWithVolumes(t *testing.T) {
	s := startVolumeSite(t, []string{"world", "empty"})
	world := s.volumeDir("world")
	empty := s.volumeDir("empty")

	for _, dir := range []string{world, empty} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Fatalf("volume directory %s = %v, %v", dir, info, err)
		}
	}

	s.write(filepath.Join(s.instanceAt, "world", "level.dat"), "original world")
	s.write(filepath.Join(world, "keep.dat"), "world original")
	s.write(filepath.Join(world, "skip", "drop.dat"), "excluded volume file")
	// Entries the instance does not own as volumes must never be archived.
	unmanagedDir := filepath.Join(s.dir, "volumes", s.instance.String(), "Not_A_Volume")
	s.write(filepath.Join(unmanagedDir, "kept.txt"), "unmanaged")
	loose := filepath.Join(s.dir, "volumes", s.instance.String(), "loose.txt")
	s.write(loose, "loose")

	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups",
		object{"label": "with volumes", "exclude": []string{"volume:world/skip/**"}})
	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("backup did not become available: %+v logs: %s", done, s.Logs.String())
	}

	s.write(filepath.Join(s.instanceAt, "world", "level.dat"), "changed world")
	s.write(filepath.Join(s.instanceAt, "world", "new.txt"), "new live")
	s.write(filepath.Join(world, "keep.dat"), "world changed")
	s.write(filepath.Join(world, "new.dat"), "new volume")
	s.write(filepath.Join(empty, "junk.dat"), "junk")

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)

	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("restore ended as %s %v logs: %s", restored.State, restored.Code, s.Logs.String())
	}

	if got := s.read(filepath.Join(s.instanceAt, "world", "level.dat")); got != "original world" {
		t.Fatalf("live file = %q", got)
	}

	if s.exists(filepath.Join(s.instanceAt, "world", "new.txt")) {
		t.Fatal("live file added after the backup survived the restore")
	}

	if got := s.read(filepath.Join(world, "keep.dat")); got != "world original" {
		t.Fatalf("volume file = %q", got)
	}

	if s.exists(filepath.Join(world, "new.dat")) {
		t.Fatal("volume file added after the backup survived the restore")
	}

	if s.exists(filepath.Join(world, "skip", "drop.dat")) {
		t.Fatal("an excluded volume file was restored")
	}

	if info, err := os.Stat(empty); err != nil || !info.IsDir() {
		t.Fatalf("empty volume was not restored: %v, %v", info, err)
	}

	if s.exists(filepath.Join(empty, "junk.dat")) {
		t.Fatal("an empty backed-up volume kept later content")
	}

	if got := s.read(filepath.Join(unmanagedDir, "kept.txt")); got != "unmanaged" {
		t.Fatalf("unmanaged directory changed: %q", got)
	}

	if got := s.read(loose); got != "loose" {
		t.Fatalf("unmanaged file changed: %q", got)
	}

	liveReplaced := s.instanceAt + ".replaced-" + restore.ID.String()
	worldReplaced := world + ".replaced-" + restore.ID.String()

	if got := s.read(filepath.Join(worldReplaced, "keep.dat")); got != "world changed" {
		t.Fatalf("replaced volume data = %q", got)
	}

	if !s.exists(liveReplaced) || !s.exists(worldReplaced) {
		t.Fatal("replaced data was not kept until acceptance")
	}

	controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST",
		s.prefix+"/restores/"+restore.ID.String()+"/accept", nil)
	s.waitRestore(restore.ID, generated.BackupRestoreStateAccepted)

	for _, gone := range []string{liveReplaced, worldReplaced, empty + ".replaced-" + restore.ID.String()} {
		if s.exists(gone) {
			t.Fatalf("replaced data still exists after acceptance: %s", gone)
		}
	}

	if !s.exists(filepath.Join(unmanagedDir, "kept.txt")) {
		t.Fatal("acceptance removed unmanaged data")
	}
}

func TestBackupSelectsVolumesAndRefusesUnowned(t *testing.T) {
	s := startVolumeSite(t, []string{"world", "data"})
	world := s.volumeDir("world")
	data := s.volumeDir("data")
	s.write(filepath.Join(world, "keep.dat"), "world original")
	s.write(filepath.Join(data, "keep.dat"), "data original")

	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{"volumes": []string{"world"}})

	if created.Volumes == nil || len(*created.Volumes) != 1 || (*created.Volumes)[0] != "world" {
		t.Fatalf("selected volumes were not recorded: %+v", created.Volumes)
	}

	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("selected backup failed: %+v logs: %s", done, s.Logs.String())
	}

	s.write(filepath.Join(world, "keep.dat"), "world changed")
	s.write(filepath.Join(data, "keep.dat"), "data changed")

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)

	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("restore ended as %s %v logs: %s", restored.State, restored.Code, s.Logs.String())
	}

	if got := s.read(filepath.Join(world, "keep.dat")); got != "world original" {
		t.Fatalf("selected volume = %q", got)
	}

	if got := s.read(filepath.Join(data, "keep.dat")); got != "data changed" {
		t.Fatalf("unselected volume was changed: %q", got)
	}

	invalid := s.root.Send(t, "POST", s.prefix+"/instances/"+s.instance.String()+"/backups",
		object{"volumes": []string{"../outside"}})

	if invalid.Status != 422 {
		t.Fatalf("invalid volume name returned %d %s", invalid.Status, invalid.Body)
	}

	missing := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{"volumes": []string{"missing"}})
	failed := s.waitBackup(missing.ID)

	if failed.State != generated.BackupStateFailed || failed.Code == nil || *failed.Code != "volume_invalid" {
		t.Fatalf("backup of an unowned volume = %s %v logs: %s", failed.State, failed.Code, s.Logs.String())
	}
}

func TestRestoreLiveOnlyBackupLeavesVolumes(t *testing.T) {
	s := startSite(t)
	s.write(filepath.Join(s.instanceAt, "world", "level.dat"), "original live")

	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})
	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("live-only backup failed: %+v logs: %s", done, s.Logs.String())
	}

	volume := s.volumeDir("world")
	s.write(filepath.Join(volume, "kept.dat"), "later volume")
	s.write(filepath.Join(s.instanceAt, "world", "level.dat"), "changed live")

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)

	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("restore ended as %s %v logs: %s", restored.State, restored.Code, s.Logs.String())
	}

	if got := s.read(filepath.Join(s.instanceAt, "world", "level.dat")); got != "original live" {
		t.Fatalf("live file = %q", got)
	}

	if got := s.read(filepath.Join(volume, "kept.dat")); got != "later volume" {
		t.Fatalf("live-only restore touched a volume: %q", got)
	}

	if s.exists(volume + ".replaced-" + restore.ID.String()) {
		t.Fatal("a live-only restore kept replaced volume data")
	}
}

func TestRestoreDamagingArchiveCleansStaging(t *testing.T) {
	s := startVolumeSite(t, []string{"world"})
	world := s.volumeDir("world")
	s.write(filepath.Join(s.instanceAt, "level.dat"), "live")
	s.write(filepath.Join(world, "keep.dat"), "volume")

	created := controltest.Expect[generated.Backup](t, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})
	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("backup failed: %+v logs: %s", done, s.Logs.String())
	}

	var key string

	if err := s.Pool.QueryRow(s.Context(), "SELECT archive_key FROM backups WHERE id = $1", created.ID).Scan(&key); err != nil {
		t.Fatal(err)
	}

	corrupt := []byte("not a gzip archive")
	location := filepath.Join(s.storage, "objects", filepath.FromSlash(key))

	if err := os.WriteFile(location, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(corrupt)
	digest := hex.EncodeToString(sum[:])

	if _, err := s.Pool.Exec(s.Context(),
		"UPDATE backups SET archive_digest = $2, archive_size = $3 WHERE id = $1",
		created.ID, digest, int64(len(corrupt)),
	); err != nil {
		t.Fatal(err)
	}

	restore := controltest.Expect[generated.BackupRestore](t, s.root, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	failed := s.waitRestore(restore.ID, generated.BackupRestoreStateFailed)

	if failed.State != generated.BackupRestoreStateFailed || failed.Code == nil || *failed.Code != "archive_invalid" {
		t.Fatalf("damaged restore = %s %v logs: %s", failed.State, failed.Code, s.Logs.String())
	}

	if got := s.read(filepath.Join(s.instanceAt, "level.dat")); got != "live" {
		t.Fatalf("live data changed: %q", got)
	}

	if got := s.read(filepath.Join(world, "keep.dat")); got != "volume" {
		t.Fatalf("volume data changed: %q", got)
	}

	for _, leftover := range []string{
		s.instanceAt + ".restore-" + restore.ID.String(),
		world + ".restore-" + restore.ID.String(),
		filepath.Join(s.dir, "instances", s.instance.String(), "restores", restore.ID.String()+".journal"),
	} {
		if s.exists(leftover) {
			t.Fatalf("failed restore left staging behind: %s", leftover)
		}
	}
}
