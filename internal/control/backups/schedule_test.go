package backups_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

func (s *site) createPolicy(name string, enabled bool, scopeID uuid.UUID) generated.BackupPolicy {
	s.Helper()

	return controltest.Expect[generated.BackupPolicy](s, s.root, 201, "POST", s.prefix+"/backup-policies", object{
		"name": name, "enabled": enabled, "retentionDays": 7, "retentionCount": 3, "scopeId": scopeID,
	})
}

func (s *site) putSchedule(policy uuid.UUID, body object) generated.BackupSchedule {
	s.Helper()

	return controltest.Expect[generated.BackupSchedule](s, s.root, 200, "PUT",
		s.prefix+"/backup-policies/"+policy.String()+"/schedule", body)
}

func (s *site) makeDue(policy uuid.UUID, ago time.Duration) {
	s.Helper()

	if _, err := s.Pool.Exec(s.Context(), `
		UPDATE backup_schedules SET next_run_at = now() - $2::interval WHERE policy_id = $1`,
		policy, ago); err != nil {
		s.Fatal(err)
	}
}

func (s *site) backupCount(policy uuid.UUID) int {
	s.Helper()

	return s.scalar("SELECT count(*) FROM backups WHERE policy_id = $1", policy)
}

func TestBackupPolicyScheduleContractAndPreview(t *testing.T) {
	s := startSite(t)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))

	missing := s.root.Send(t, "GET", s.prefix+"/backup-policies/"+policy.ID.String()+"/schedule", nil)

	if missing.Status != 404 {
		t.Fatalf("schedule before creation returned %d %s", missing.Status, missing.Body)
	}

	created := s.putSchedule(policy.ID, object{
		"cron": "0 3 * * *", "timeZone": "Australia/Brisbane", "enabled": true,
		"missedRun": "run_once", "overlap": "cancel",
	})

	if created.PolicyID != policy.ID || created.NextRunAt == nil || created.MissedRun != generated.BackupMissedRunRunOnce {
		t.Fatalf("schedule = %+v", created)
	}

	read := controltest.Expect[generated.BackupSchedule](s, s.root, 200, "GET",
		s.prefix+"/backup-policies/"+policy.ID.String()+"/schedule", nil)

	if read.ID != created.ID || read.Overlap != generated.BackupOverlapCancel {
		t.Fatalf("read schedule = %+v", read)
	}

	withSchedule := controltest.Expect[generated.BackupPolicy](s, s.root, 200, "GET",
		s.prefix+"/backup-policies/"+policy.ID.String(), nil)

	if withSchedule.Schedule == nil || withSchedule.Schedule.ID != created.ID {
		t.Fatalf("policy schedule = %+v", withSchedule.Schedule)
	}

	page := controltest.Expect[generated.BackupPolicyList](s, s.root, 200, "GET", s.prefix+"/backup-policies", nil)

	if len(page.Items) != 1 || page.Items[0].Schedule == nil || page.Items[0].Schedule.Cron != "0 3 * * *" {
		t.Fatalf("listed policies = %+v", page.Items)
	}

	preview := controltest.Expect[generated.BackupNextRuns](s, s.root, 200, "GET",
		s.prefix+"/backup-policies/"+policy.ID.String()+"/schedule/next-runs?count=3", nil)

	if len(preview.Items) != 3 {
		t.Fatalf("preview items = %d", len(preview.Items))
	}

	for index, item := range preview.Items {
		if index > 0 && !item.After(preview.Items[index-1]) {
			t.Fatalf("preview is not increasing: %v", preview.Items)
		}
	}

	invalid := s.root.Send(t, "PUT", s.prefix+"/backup-policies/"+policy.ID.String()+"/schedule",
		object{"cron": "not cron", "timeZone": "UTC"})

	if invalid.Status != 400 {
		t.Fatalf("invalid schedule returned %d %s", invalid.Status, invalid.Body)
	}

	disabled := s.putSchedule(policy.ID, object{"cron": "0 3 * * *", "timeZone": "UTC", "enabled": false})

	if disabled.NextRunAt != nil {
		t.Fatalf("disabled schedule has next run %v", disabled.NextRunAt)
	}

	s.expect(204, "DELETE", "/backup-policies/"+policy.ID.String()+"/schedule", nil)
	s.expect(404, "GET", "/backup-policies/"+policy.ID.String()+"/schedule", nil)

	if s.scalar("SELECT count(*) FROM backup_schedules WHERE policy_id = $1", policy.ID) != 0 {
		t.Fatal("schedule row remained after deletion")
	}
}

func TestScheduledBackupCreatesNormalBackup(t *testing.T) {
	s := startSite(t)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))

	created := s.putSchedule(policy.ID, object{"cron": "0 3 * * *", "timeZone": "UTC"})
	s.makeDue(policy.ID, 5*time.Second)

	s.waitFor("scheduled backup occurrence", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE policy_id = $1 AND state = 'succeeded' AND backup_id IS NOT NULL`, policy.ID) == 1
	})

	var backupID uuid.UUID

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT backup_id FROM backup_schedule_runs WHERE policy_id = $1`, policy.ID).Scan(&backupID); err != nil {
		t.Fatal(err)
	}

	done := s.waitBackup(backupID)

	if done.State != generated.BackupStateAvailable || done.Source != generated.BackupSourcePolicy {
		t.Fatalf("scheduled backup = %+v", done)
	}

	if done.PolicyID == nil || *done.PolicyID != policy.ID {
		t.Fatalf("scheduled backup policy = %v", done.PolicyID)
	}

	updated := controltest.Expect[generated.BackupSchedule](s, s.root, 200, "GET",
		s.prefix+"/backup-policies/"+policy.ID.String()+"/schedule", nil)

	if updated.LastBackupID == nil || *updated.LastBackupID != backupID {
		t.Fatalf("schedule last backup = %v", updated.LastBackupID)
	}

	if updated.NextRunAt == nil || !updated.NextRunAt.After(time.Now()) {
		t.Fatalf("schedule next run = %v, want future", updated.NextRunAt)
	}

	if s.backupCount(policy.ID) != 1 {
		t.Fatalf("backup count = %d, want 1", s.backupCount(policy.ID))
	}

	if s.scalar("SELECT count(*) FROM backups WHERE id = $1 AND scheduled_for IS NOT NULL AND schedule_id = $2",
		backupID, created.ID) != 1 {
		t.Fatal("scheduled backup did not record its occurrence")
	}
}

func TestScheduledBackupMissedRunRules(t *testing.T) {
	s := startSite(t)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))

	s.putSchedule(policy.ID, object{
		"cron": "0 3 * * *", "timeZone": "UTC", "missedRun": "skip", "overlap": "skip",
	})
	s.makeDue(policy.ID, 10*time.Minute)

	s.waitFor("missed occurrence skipped", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedules
			WHERE policy_id = $1 AND next_run_at > now()`, policy.ID) == 1
	})

	if s.backupCount(policy.ID) != 0 {
		t.Fatalf("missed skip created %d backups", s.backupCount(policy.ID))
	}

	s.putSchedule(policy.ID, object{
		"cron": "0 3 * * *", "timeZone": "UTC", "missedRun": "run_once", "overlap": "skip",
	})
	s.makeDue(policy.ID, 10*time.Minute)

	s.waitFor("catch-up occurrence", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE policy_id = $1 AND state = 'succeeded'`, policy.ID) == 1
	})

	if s.backupCount(policy.ID) != 1 {
		t.Fatalf("missed run_once created %d backups, want 1", s.backupCount(policy.ID))
	}
}

func TestScheduledBackupRespectsExemptionAndDisabledState(t *testing.T) {
	s := startSite(t)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))

	controltest.Expect[generated.BackupExemption](s, s.root, 201, "POST",
		s.prefix+"/backup-policies/"+policy.ID.String()+"/exemptions",
		object{"instanceId": s.instance, "reason": "maintenance"})
	s.putSchedule(policy.ID, object{"cron": "0 3 * * *", "timeZone": "UTC"})
	s.makeDue(policy.ID, 5*time.Second)

	s.waitFor("exempted occurrence", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE policy_id = $1 AND state = 'skipped' AND code = 'exempted'`, policy.ID) == 1
	})

	if s.backupCount(policy.ID) != 0 {
		t.Fatalf("exempted instance created %d backups", s.backupCount(policy.ID))
	}

	disabled := s.createPolicy("paused", false, s.WorkspaceRoot(t))
	s.putSchedule(disabled.ID, object{"cron": "0 3 * * *", "timeZone": "UTC"})
	s.makeDue(disabled.ID, 5*time.Second)

	s.waitFor("disabled policy advances its schedule", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedules
			WHERE policy_id = $1 AND next_run_at > now()`, disabled.ID) == 1
	})

	if s.backupCount(disabled.ID) != 0 {
		t.Fatalf("disabled policy created %d backups", s.backupCount(disabled.ID))
	}

	if s.scalar(`SELECT count(*) FROM backup_schedule_runs WHERE policy_id = $1`, disabled.ID) != 0 {
		t.Fatal("disabled policy created occurrence rows")
	}
}

func TestScheduledBackupTwoServersNoDuplicates(t *testing.T) {
	s := startSite(t)
	controltest.Join(t, s.Control, pollBackups)

	policy := s.createPolicy("first", true, s.WorkspaceRoot(t))
	s.putSchedule(policy.ID, object{"cron": "0 3 * * *", "timeZone": "UTC"})
	s.makeDue(policy.ID, 5*time.Second)

	s.waitFor("one scheduled backup", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backups
			WHERE policy_id = $1 AND state = 'available'`, policy.ID) == 1
	})

	if count := s.backupCount(policy.ID); count != 1 {
		t.Fatalf("policy created %d backups across two servers", count)
	}

	if count := s.scalar(`SELECT count(*) FROM backup_schedule_runs
		WHERE policy_id = $1 AND state = 'succeeded'`, policy.ID); count != 1 {
		t.Fatalf("policy recorded %d occurrences across two servers", count)
	}

	if count := s.scalar(`SELECT count(*) FROM backup_schedule_runs
		WHERE policy_id = $1 AND state IN ('pending', 'running', 'failed')`, policy.ID); count != 0 {
		t.Fatalf("policy left %d unfinished occurrences", count)
	}
}

func slowSite(t *testing.T, rate int64) *site {
	t.Helper()

	s := startSite(t, func(configured *settings.Settings) {
		configured.Transfers.Rate = rate
	})

	large := make([]byte, 2<<20)

	for index := range large {
		large[index] = byte((index*37 + index/11) ^ (index >> 3))
	}

	if err := os.WriteFile(filepath.Join(s.instanceAt, "world", "large.bin"), large, 0o600); err != nil {
		t.Fatal(err)
	}

	return s
}

func TestScheduledBackupOverlapSkip(t *testing.T) {
	s := slowSite(t, 32<<10)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))

	s.putSchedule(policy.ID, object{
		"cron": "0 3 * * *", "timeZone": "UTC", "overlap": "skip", "missedRun": "skip",
	})
	s.makeDue(policy.ID, 10*time.Second)

	s.waitFor("first scheduled backup", 30*time.Second, func() bool {
		return s.backupCount(policy.ID) == 1
	})

	s.makeDue(policy.ID, 2*time.Second)

	s.waitFor("overlap skipped occurrence", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE policy_id = $1 AND state = 'skipped' AND code = 'overlap_skipped'`, policy.ID) == 1
	})

	if s.backupCount(policy.ID) != 1 {
		t.Fatalf("overlap skip created %d backups, want 1", s.backupCount(policy.ID))
	}
}

func TestScheduledBackupOverlapCancel(t *testing.T) {
	s := slowSite(t, 32<<10)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))

	s.putSchedule(policy.ID, object{
		"cron": "0 3 * * *", "timeZone": "UTC", "overlap": "cancel", "missedRun": "skip",
	})
	s.makeDue(policy.ID, 10*time.Second)

	s.waitFor("first scheduled backup", 30*time.Second, func() bool {
		return s.backupCount(policy.ID) == 1
	})

	s.makeDue(policy.ID, 2*time.Second)

	s.waitFor("replacement scheduled backup", 30*time.Second, func() bool {
		return s.backupCount(policy.ID) == 2 &&
			s.scalar(`SELECT count(*) FROM backups
				WHERE policy_id = $1 AND state = 'failed' AND code = 'overlap_cancelled'`, policy.ID) == 1
	})

	var cancelled int

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT count(*) FROM backups WHERE policy_id = $1 AND state = 'failed' AND code = 'overlap_cancelled'`,
		policy.ID).Scan(&cancelled); err != nil {
		t.Fatal(err)
	}

	if cancelled != 1 {
		t.Fatalf("cancelled backups = %d, want 1", cancelled)
	}
}

func TestScheduledBackupResumesInterruptedOccurrence(t *testing.T) {
	s := startSite(t)
	policy := s.createPolicy("nightly", true, s.WorkspaceRoot(t))
	s.putSchedule(policy.ID, object{"cron": "0 3 * * *", "timeZone": "UTC"})

	var scheduleID, application, environment, authorID uuid.UUID
	var authorKind, authorName string

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT s.id FROM backup_schedules s WHERE s.policy_id = $1`, policy.ID).Scan(&scheduleID); err != nil {
		t.Fatal(err)
	}

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT application_id, environment_id FROM instances WHERE id = $1`, s.instance).Scan(
		&application, &environment); err != nil {
		t.Fatal(err)
	}

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT author_kind, author_id, author_name FROM backup_policies WHERE id = $1`, policy.ID).Scan(
		&authorKind, &authorID, &authorName); err != nil {
		t.Fatal(err)
	}

	occurrence := uuid.New()

	if _, err := s.Pool.Exec(s.Context(), `
		INSERT INTO backup_schedule_runs (id, workspace_id, schedule_id, policy_id, instance_id, application_id,
			environment_id, scheduled_for, state, author_kind, author_id, author_name, claimed_until)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() - interval '2 minutes', 'running', $8, $9, $10,
			now() - interval '1 minute')`,
		occurrence, s.workspace, scheduleID, policy.ID, s.instance, application, environment,
		authorKind, authorID, authorName,
	); err != nil {
		t.Fatal(err)
	}

	s.waitFor("resumed occurrence", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE id = $1 AND state = 'succeeded' AND backup_id IS NOT NULL`, occurrence) == 1
	})

	var backupID uuid.UUID

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT backup_id FROM backup_schedule_runs WHERE id = $1`, occurrence).Scan(&backupID); err != nil {
		t.Fatal(err)
	}

	done := s.waitBackup(backupID)

	if done.State != generated.BackupStateAvailable || done.Source != generated.BackupSourcePolicy {
		t.Fatalf("resumed backup = %+v", done)
	}

	// Simulate a server that created the backup and died before recording it. The resumed occurrence adopts the
	// same backup instead of creating a second one or failing with backup_in_progress.
	if _, err := s.Pool.Exec(s.Context(), `
		UPDATE backup_schedule_runs SET state = 'running', backup_id = NULL, finished_at = NULL,
			claimed_until = now() - interval '1 minute'
		WHERE id = $1`, occurrence); err != nil {
		t.Fatal(err)
	}

	s.waitFor("adopted occurrence", 30*time.Second, func() bool {
		return s.scalar(`SELECT count(*) FROM backup_schedule_runs
			WHERE id = $1 AND state = 'succeeded' AND backup_id = $2`, occurrence, backupID) == 1
	})

	if count := s.backupCount(policy.ID); count != 1 {
		t.Fatalf("adopted occurrence created %d backups, want 1", count)
	}
}
