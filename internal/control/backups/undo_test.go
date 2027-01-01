package backups_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func (s *site) execute(statement string, arguments ...any) {
	s.Helper()

	if _, err := s.Pool.Exec(s.Context(), statement, arguments...); err != nil {
		s.Fatal(err)
	}
}

func (s *site) executeAll(statements string) {
	s.Helper()

	for statement := range strings.SplitSeq(statements, "; ") {
		s.execute(statement)
	}
}

func (s *site) level() string {
	s.Helper()

	return s.read(filepath.Join(s.instanceAt, "world", "level.dat"))
}

func (s *site) writeLevel(content string) {
	s.Helper()

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "level.dat"), []byte(content), 0o600); err != nil {
		s.Fatal(err)
	}
}

func (s *site) at(restore uuid.UUID, action string) string {
	path := s.prefix + "/restores/" + restore.String()

	if action != "" {
		path += "/" + action
	}

	return path
}

func (s *site) show(restore uuid.UUID) generated.BackupRestore {
	s.Helper()

	return controltest.Expect[generated.BackupRestore](s, s.root, 200, "GET", s.at(restore, ""), nil)
}

// until waits without treating any state as the end, because an undone restore leaves the states that end a restore.
func (s *site) until(restore uuid.UUID, what string, done func(generated.BackupRestore) bool) generated.BackupRestore {
	s.Helper()

	var found generated.BackupRestore

	s.waitFor(what, 60*time.Second, func() bool {
		found = s.show(restore)

		return done(found)
	})

	return found
}

func (s *site) deleteData(restore uuid.UUID) {
	s.Helper()

	queued := controltest.Expect[generated.BackupRestore](s, s.root, 202, "DELETE", s.at(restore, "data"), nil)

	if !queued.DataDeleting || queued.Undoable {
		s.Fatalf("queued deletion = %+v", queued)
	}

	s.until(restore, "deletion of the replaced data", func(found generated.BackupRestore) bool {
		return !found.DataKept && found.DataDeletedAt != nil
	})
}

// backup makes an available backup of the level "original world" and then changes it.
func (s *site) backup() generated.Backup {
	s.Helper()

	created := controltest.Expect[generated.Backup](s, s.root, 201, "POST",
		s.prefix+"/instances/"+s.instance.String()+"/backups", object{})
	done := s.waitBackup(created.ID)

	if done.State != generated.BackupStateAvailable {
		s.Fatalf("backup = %+v", done)
	}

	s.writeLevel("before the restore")

	return done
}

func (s *site) restoreAs(caller *controltest.Caller, backup uuid.UUID) generated.BackupRestore {
	s.Helper()

	created := controltest.Expect[generated.BackupRestore](s, caller, 201, "POST",
		s.prefix+"/backups/"+backup.String()+"/restore", object{})

	return s.waitRestore(created.ID, generated.BackupRestoreStateRestored)
}

func (s *site) restored(backup uuid.UUID) generated.BackupRestore {
	s.Helper()

	restore := s.restoreAs(s.root, backup)

	if restore.State != generated.BackupRestoreStateRestored || !restore.Undoable || !restore.DataKept ||
		restore.UndoUntil != nil || restore.KeptUntil != nil {
		s.Fatalf("restore = %+v, logs %s", restore, s.Logs.String())
	}

	s.writeLevel("after the restore")

	return restore
}

func (s *site) undo(restore uuid.UUID) generated.BackupRestore {
	s.Helper()

	queued := controltest.Expect[generated.BackupRestore](s, s.root, 202, "POST", s.at(restore, "undo"),
		object{"reason": "wrong backup"})

	if queued.State != generated.BackupRestoreStateUndoing {
		s.Fatalf("queued undo = %+v", queued)
	}

	return s.until(restore, "undo", func(found generated.BackupRestore) bool {
		return found.State != generated.BackupRestoreStateUndoing
	})
}

func (s *site) refuseUndo(code string, restore uuid.UUID) {
	s.Helper()

	controltest.Refuse(s, s.root, code, "POST", s.at(restore, "undo"), object{"reason": "wrong backup"})
}

func (s *site) audited(action, outcome string) int {
	s.Helper()

	return s.scalar("SELECT count(*) FROM audits WHERE workspace_id = $1 AND action = $2 AND outcome = $3",
		s.workspace, action, outcome)
}

// operator returns a token that may restore, and its ID.
func (s *site) operator() (*controltest.Caller, uuid.UUID) {
	s.Helper()

	token := controltest.Expect[generated.TokenCreated](s, s.root, 201, "POST", s.prefix+"/tokens",
		object{"name": "restorer"})
	s.expect(201, "POST", "/grants",
		object{"subjectId": token.Token.ID, "subjectKind": "token", "role": "operator", "scopeId": s.scope})

	return s.Bearer(token.Value), token.Token.ID
}

// during runs a statement in the transaction that reaches a step of a restore.
func (s *site) during(step, statement string) {
	s.Helper()

	event := map[string]string{
		"claim":  "AFTER UPDATE OF state ON operations FOR EACH ROW WHEN (NEW.kind = 'restore' AND NEW.state = 'leased')",
		"permit": "AFTER UPDATE OF permitted_at ON backup_restores FOR EACH ROW WHEN (NEW.permitted_at IS NOT NULL)",
	}[step]

	s.execute("CREATE FUNCTION withdraw() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + statement + "; RETURN NULL; END $$")
	s.execute("CREATE TRIGGER withdraw " + event + " EXECUTE FUNCTION withdraw()")
	s.Cleanup(func() { _, _ = s.Pool.Exec(s.Context(), "DROP FUNCTION IF EXISTS withdraw() CASCADE") })
}

func TestWithdrawnAuthorCannotReplaceData(t *testing.T) {
	withdrawals := map[string]string{
		"revoked token": "UPDATE tokens SET revoked_at = now() WHERE name = 'restorer'",
		"expired token": "UPDATE tokens SET expires_at = now() - interval '1 second' WHERE name = 'restorer'",
		"lost grant":    "DELETE FROM grants WHERE role = 'operator'",
	}

	for name, statement := range withdrawals {
		t.Run(name, func(t *testing.T) {
			s := startSite(t)
			backup := s.backup()
			caller, _ := s.operator()
			s.during("claim", statement)

			restore := s.restoreAs(caller, backup.ID)

			if restore.State != generated.BackupRestoreStateFailed || restore.Code == nil || *restore.Code != "forbidden" ||
				restore.DataKept || restore.Undoable {
				t.Fatalf("restore = %+v, logs %s", restore, s.Logs.String())
			}

			if got := s.level(); got != "before the restore" {
				t.Fatalf("level = %q", got)
			}

			for _, suffix := range []string{".restore-", ".replaced-"} {
				if s.exists(s.instanceAt + suffix + restore.ID.String()) {
					t.Fatalf("%s data remained", suffix)
				}
			}

			if s.audited("backup.restore_failed", "denied") != 1 {
				t.Fatal("the refusal was not recorded")
			}

			controltest.Refuse(t, s.root, "restore_not_ready", "POST", s.at(restore.ID, "undo"), object{"reason": "x"})
			controltest.Refuse(t, s.root, "restore_not_ready", "POST", s.at(restore.ID, "accept"), nil)
		})
	}
}

func TestBatchRestoreChecksAuthorAgain(t *testing.T) {
	s := startSite(t)
	backup := s.backup()
	caller, _ := s.operator()
	s.during("claim", "UPDATE tokens SET revoked_at = now() WHERE name = 'restorer'")

	batch := controltest.Expect[generated.BackupBatch](t, caller, 201, "POST", s.prefix+"/backup-batches",
		object{"action": "restore", "backupId": backup.ID, "instanceIds": []uuid.UUID{s.instance}})

	s.waitFor("batch", time.Minute, func() bool {
		return s.scalar("SELECT count(*) FROM backup_batch_items WHERE batch_id = $1 AND state = 'failed' AND code = 'forbidden'",
			batch.ID) == 1
	})

	if got := s.level(); got != "before the restore" {
		t.Fatalf("level = %q", got)
	}
}

func TestRevocationDuringSwapDoesNotStopIt(t *testing.T) {
	s := startSite(t)
	backup := s.backup()
	caller, _ := s.operator()
	s.during("permit", "UPDATE tokens SET revoked_at = now() WHERE name = 'restorer'")

	restore := s.restoreAs(caller, backup.ID)

	if restore.State != generated.BackupRestoreStateRestored || !restore.Undoable {
		t.Fatalf("restore = %+v", restore)
	}

	if got := s.level(); got != "original world" {
		t.Fatalf("level = %q", got)
	}
}

func TestUndoBeforeAndAfterAcceptance(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		s := startSite(t)
		backup := s.backup()
		restore := s.restored(backup.ID)

		if accepted {
			shown := controltest.Expect[generated.BackupRestore](t, s.root, 200, "POST", s.at(restore.ID, "accept"), nil)

			if shown.UndoUntil == nil || time.Until(*shown.UndoUntil) < 6*24*time.Hour || time.Until(*shown.UndoUntil) > 8*24*time.Hour {
				t.Fatalf("accepted = %+v", shown)
			}

			// The restore no longer needs the backup.
			s.expect(204, "DELETE", "/backups/"+backup.ID.String(), nil)
		}

		undone := s.undo(restore.ID)

		if undone.State != generated.BackupRestoreStateUndone || undone.UndoneAt == nil || undone.KeptUntil == nil ||
			!undone.DataKept || undone.Undoable || undone.UndoReason == nil || *undone.UndoReason != "wrong backup" {
			t.Fatalf("accepted = %t: undone = %+v, logs %s", accepted, undone, s.Logs.String())
		}

		if got := s.level(); got != "before the restore" {
			t.Fatalf("level = %q", got)
		}

		displaced := s.instanceAt + ".displaced-" + restore.ID.String()

		if got := s.read(filepath.Join(displaced, "world", "level.dat")); got != "after the restore" {
			t.Fatalf("displaced level = %q", got)
		}

		if s.audited("backup.restore_undo_requested", "succeeded") != 1 || s.audited("backup.restore_undone", "succeeded") != 1 {
			t.Fatal("the undo was not recorded")
		}

		s.refuseUndo("restore_undone", restore.ID)
		s.deleteData(restore.ID)

		if s.exists(displaced) {
			t.Fatal("the displaced data remained after its deletion")
		}

		s.refuseUndo("restore_undone", restore.ID)
	}
}

func TestWithdrawnAuthorCannotUndo(t *testing.T) {
	s := startSite(t)
	backup := s.backup()
	restore := s.restored(backup.ID)
	caller, _ := s.operator()
	s.during("claim", "UPDATE tokens SET revoked_at = now() WHERE name = 'restorer'")
	controltest.Expect[generated.BackupRestore](t, caller, 202, "POST", s.at(restore.ID, "undo"), object{"reason": "mistake"})

	after := s.until(restore.ID, "undo", func(found generated.BackupRestore) bool {
		return found.State != generated.BackupRestoreStateUndoing
	})

	if after.State != generated.BackupRestoreStateRestored || after.Code == nil || *after.Code != "forbidden" || !after.Undoable {
		t.Fatalf("restore = %+v", after)
	}

	if got := s.level(); got != "after the restore" {
		t.Fatalf("level = %q", got)
	}

	if s.audited("backup.restore_undo_failed", "denied") != 1 {
		t.Fatal("the refusal was not recorded")
	}
}

func TestKeptDataExpiresOnceWithTwoServers(t *testing.T) {
	s := startSite(t)
	second := controltest.Join(t, s.Control)
	backup := s.backup()
	restore := s.restored(backup.ID)
	controltest.Expect[generated.BackupRestore](t, second.Enter(t, "root@example.com"), 200, "POST", s.at(restore.ID, "accept"), nil)
	s.execute("UPDATE backup_restores SET kept_until = now() - interval '1 minute' WHERE id = $1", restore.ID)

	s.until(restore.ID, "expiry", func(found generated.BackupRestore) bool { return found.DataDeletedAt != nil })

	if s.exists(s.instanceAt + ".replaced-" + restore.ID.String()) {
		t.Fatal("the replaced data remained after its window")
	}

	if got := s.scalar("SELECT count(*) FROM operations WHERE kind = 'restore' AND restore ->> 'accept' = 'true'"); got != 1 {
		t.Fatalf("%d deletions were queued", got)
	}

	if s.audited("backup.restore_data_deleted", "succeeded") != 1 {
		t.Fatal("the deletion was not recorded exactly once")
	}

	s.refuseUndo("restore_data_deleted", restore.ID)

	// The instance keeps the restored data.
	if got := s.level(); got != "after the restore" {
		t.Fatalf("level = %q", got)
	}
}

func TestConcurrentUndoRequestsQueueOne(t *testing.T) {
	s := startSite(t)
	second := controltest.Join(t, s.Control)
	backup := s.backup()
	restore := s.restored(backup.ID)
	callers := []*controltest.Caller{s.root, second.Enter(t, "root@example.com")}

	var group sync.WaitGroup

	statuses := make([]int, 6)

	for index := range statuses {
		group.Go(func() {
			statuses[index] = callers[index%2].Send(t, "POST", s.at(restore.ID, "undo"), object{"reason": "race"}).Status
		})
	}

	group.Wait()

	accepted := 0

	for _, status := range statuses {
		switch status {
		case 202:
			accepted++
		case 409:
		default:
			t.Fatalf("statuses = %v", statuses)
		}
	}

	if accepted != 1 {
		t.Fatalf("statuses = %v", statuses)
	}

	s.until(restore.ID, "undo", func(found generated.BackupRestore) bool {
		return found.State == generated.BackupRestoreStateUndone
	})

	if got := s.level(); got != "before the restore" {
		t.Fatalf("level = %q", got)
	}
}

func TestUndoIsRefusedWhenUnsafe(t *testing.T) {
	s := startSite(t)
	backup := s.backup()
	restore := s.restored(backup.ID)

	controltest.Refuse(t, s.root, "restore_not_ready", "DELETE", s.at(restore.ID, "data"), nil)
	controltest.Refuse(t, s.root, "invalid_request", "POST", s.at(restore.ID, "undo"), object{"reason": "  "})

	// A member who may only read backups can neither undo nor delete.
	member := controltest.Expect[generated.Member](t, s.root, 201, "POST", s.prefix+"/members",
		object{"email": "viewer@example.com", "name": "Viewer", "password": controltest.Password})
	s.expect(201, "POST", "/grants",
		object{"subjectId": member.UserID, "subjectKind": "user", "role": "viewer", "scopeId": s.scope})
	viewer := s.Enter(t, "viewer@example.com")
	controltest.Refuse(t, viewer, "forbidden", "POST", s.at(restore.ID, "undo"), object{"reason": "no"})
	controltest.Refuse(t, viewer, "forbidden", "DELETE", s.at(restore.ID, "data"), nil)

	// Each case changes what the undo depends on, and changes it back.
	changes := map[string][2]string{
		"restore_moved":      {"UPDATE backup_restores SET placement = placement + 1", "UPDATE backup_restores SET placement = placement - 1"},
		"undo_expired":       {"UPDATE backup_restores SET kept_until = now() - interval '1 second'", "UPDATE backup_restores SET kept_until = NULL"},
		"undo_unavailable":   {"UPDATE backup_restores SET undoable = false", "UPDATE backup_restores SET undoable = true"},
		"restore_superseded": {"UPDATE operations SET kind = 'reinstall' WHERE kind = 'deploy'; UPDATE backup_restores SET swapped_at = now() - interval '1 day'", "UPDATE operations SET kind = 'deploy' WHERE kind = 'reinstall'"},
	}

	for code, change := range changes {
		s.executeAll(change[0])
		s.refuseUndo(code, restore.ID)
		s.executeAll(change[1])

		// Meanwhile the sweep may have stopped tracking data that seemed to be on another machine.
		s.execute("UPDATE backup_restores SET kept = true")
	}

	hold := controltest.Expect[generated.Hold](t, s.root, 201, "POST", s.prefix+"/holds",
		object{"instanceId": s.instance, "reason": "investigation"})
	s.waitFor("the hold's stop", 30*time.Second, func() bool {
		return s.scalar("SELECT count(*) FROM operations WHERE state IN ('queued', 'leased')") == 0
	})
	s.refuseUndo("instance_held", restore.ID)
	s.expect(200, "POST", "/holds/"+hold.ID.String()+"/release", object{"reason": "done"})
	s.waitFor("the release", 30*time.Second, func() bool {
		return s.scalar("SELECT count(*) FROM operations WHERE state IN ('queued', 'leased')") == 0
	})

	// A later restore replaces the same data. Undoing it makes the earlier one possible again.
	later := s.restoreAs(s.root, backup.ID)

	if later.State != generated.BackupRestoreStateRestored {
		t.Fatalf("later restore = %+v", later)
	}

	s.refuseUndo("restore_superseded", restore.ID)

	if undone := s.undo(later.ID); undone.State != generated.BackupRestoreStateUndone {
		t.Fatalf("later undo = %+v", undone)
	}

	if undone := s.undo(restore.ID); undone.State != generated.BackupRestoreStateUndone {
		t.Fatalf("earlier undo = %+v", undone)
	}

	if got := s.level(); got != "before the restore" {
		t.Fatalf("level = %q", got)
	}
}

func TestOutdatedAgentRefusesRestore(t *testing.T) {
	s := startSite(t)
	backup := s.backup()
	s.execute(`CREATE FUNCTION outdate() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		NEW.capabilities = array_remove(NEW.capabilities, 'restore_undo'); RETURN NEW; END $$`)
	s.execute("CREATE TRIGGER outdate BEFORE UPDATE ON agents FOR EACH ROW EXECUTE FUNCTION outdate()")
	s.execute("UPDATE agents SET capabilities = capabilities")
	controltest.Refuse(t, s.root, "agent_unsupported", "POST", s.prefix+"/backups/"+backup.ID.String()+"/restore", object{})
}

func TestRemovalForgetsKeptData(t *testing.T) {
	s := startSite(t)
	backup := s.backup()
	restore := s.restored(backup.ID)
	s.execute("UPDATE instances SET removed_at = now() WHERE id = $1", s.instance)
	s.until(restore.ID, "release of the data", func(found generated.BackupRestore) bool { return !found.DataKept })
	s.refuseUndo("instance_removing", restore.ID)
}
