package backups_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/asset/assettest"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

func TestBackupImportReadsAProfileOfItsWorkspace(t *testing.T) {
	access := assettest.Start(t, "")
	s := startSite(t, func(configured *settings.Settings) {
		configured.Networks = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	})

	s.Seeds().Add(access.Secret)

	profile := controltest.Expect[generated.ImportProfile](t, s.root, 201, "POST", s.prefix+"/import-profiles", object{
		"name": "panel", "endpoint": access.Endpoint, "region": access.Region, "bucket": access.Bucket,
		"prefix": access.Prefix, "pathStyle": access.Path, "accessKeyId": access.Identifier,
		"secretAccessKey": access.Secret,
	})
	path := "/import-profiles/" + profile.ID.String()

	server, backup := uuid.New(), uuid.New()
	key := server.String() + "/" + backup.String() + ".tar.gz"
	original := tarGz(t, archiveFile{Path: "world/level.dat", Content: "panel world"})
	sum := sha256.Sum256(original)

	saveOriginal(t, access, key, original)

	imported := importPanel(t, s, "pterodactyl", backup, server, "panel", original,
		"sha256:"+hex.EncodeToString(sum[:]), profile.Reference, key, false)

	if imported.State != generated.BackupStateAvailable || imported.ArchiveProfile == nil ||
		*imported.ArchiveProfile != profile.Reference {
		t.Fatalf("imported %+v", imported)
	}

	// The record depends on the profile, whatever it is called.
	s.expect(200, "PATCH", path, object{"name": "renamed"})

	refusal := controltest.Refuse(t, s.root, "import_profile_in_use", "DELETE", s.prefix+path, nil)

	if refusal.Details == nil || (*refusal.Details)["backups"] != float64(1) {
		t.Errorf("the refusal is %+v", refusal)
	}

	restore := func() {
		t.Helper()

		level := filepath.Join(s.instanceAt, "world", "level.dat")

		if err := os.WriteFile(level, []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}

		begun := controltest.Expect[generated.BackupRestore](
			t, s.root, 201, "POST", s.prefix+"/backups/"+imported.ID.String()+"/restore", object{},
		)

		if ended := s.waitRestore(begun.ID, generated.BackupRestoreStateRestored); ended.State != generated.BackupRestoreStateRestored {
			t.Fatalf("the restore ended as %+v: %s", ended, s.Logs.String())
		}

		if content, err := os.ReadFile(level); err != nil || string(content) != "panel world" {
			t.Fatalf("restored %q, %v", content, err)
		}

		s.expect(200, "POST", "/restores/"+begun.ID.String()+"/accept", nil)
		s.waitRestore(begun.ID, generated.BackupRestoreStateAccepted)
	}

	restore()

	handed := controltest.Expect[generated.Backup](
		t, s.root, 200, "POST", s.prefix+"/backups/"+imported.ID.String()+"/handover", object{},
	)

	if handed.Owner != generated.Runtime || handed.OriginalProfile == nil || *handed.OriginalProfile != profile.Reference {
		t.Fatalf("handed over %+v", handed)
	}

	// Runtime has its own copy now, so the profile can go and the backup still restores.
	s.expect(204, "DELETE", path, nil)
	restore()
}
