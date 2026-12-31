package backups_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestBackupsAndRestoresIncludeProtectedData(t *testing.T) {
	s := startSite(t)

	controltest.Expect[generated.ProtectedPath](t, s.root, 201, "POST", s.prefix+"/protected-paths",
		object{"instanceId": s.instance, "path": "world/level.dat", "note": "protected world"})

	email := "olive@example.com"
	member := controltest.Expect[generated.Member](t, s.root, 201, "POST", s.prefix+"/members",
		object{"email": email, "name": "Olive", "password": controltest.Password})
	controltest.Expect[any](t, s.root, 201, "POST", s.prefix+"/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "operator", "scopeId": s.scope})
	operator := s.Enter(t, email)

	created := controltest.Expect[generated.Backup](t, operator, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{"label": "protected data"})
	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		t.Fatalf("backup of protected data = %+v", done)
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte("changed world"), 0o600); err != nil {
		t.Fatal(err)
	}

	restore := controltest.Expect[generated.BackupRestore](t, operator, 201, "POST",
		s.prefix+"/backups/"+created.ID.String()+"/restore", object{})
	restored := s.waitRestore(restore.ID, generated.BackupRestoreStateRestored)

	if restored.State != generated.BackupRestoreStateRestored {
		t.Fatalf("restore of protected data = %+v", restored)
	}

	content, err := os.ReadFile(filepath.Join(s.instanceAt, "world", "level.dat"))

	if err != nil || string(content) != "original world" {
		t.Fatalf("restored protected file = %q, %v", content, err)
	}

	controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST",
		s.prefix+"/restores/"+restore.ID.String()+"/accept", nil)
}
