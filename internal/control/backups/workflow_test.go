package backups_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

func TestWorkflowBackupStepUsesRealBackupAndResumesWithoutDuplicate(t *testing.T) {
	s := startSite(t)

	workflow := controltest.Expect[generated.Workflow](t, s.root, 201, "POST", s.prefix+"/workflows", object{
		"scopeId": s.WorkspaceRoot(t),
		"name":    "nightly backup",
		"steps": []any{
			object{"kind": "backup", "label": "workflow nightly", "timeoutSeconds": 120, "retries": 0},
		},
		"targets": []any{
			object{"kind": "instance", "id": s.instance},
		},
	})

	run := controltest.Expect[generated.WorkflowRun](t, s.root, 202, "POST",
		s.prefix+"/workflows/"+workflow.ID.String()+"/runs", object{})

	s.waitFor("workflow backup run", 60*time.Second, func() bool {
		var state string

		err := s.Pool.QueryRow(s.Context(), "SELECT state FROM workflow_runs WHERE id = $1", run.ID).Scan(&state)

		return err == nil && state == "succeeded"
	})

	var backupID uuid.UUID

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT backup_id FROM workflow_instance_results
		WHERE run_id = $1 AND position = 0 AND instance_id = $2`, run.ID, s.instance).Scan(&backupID); err != nil {
		t.Fatal(err)
	}

	if backupID == uuid.Nil {
		t.Fatal("workflow result did not record its backup ID")
	}

	done := s.waitBackup(backupID)

	if done.State != generated.BackupStateAvailable || done.Source != generated.BackupSourceWorkflow {
		t.Fatalf("workflow backup = %+v", done)
	}

	if done.Label == nil || *done.Label != "workflow nightly" {
		t.Fatalf("workflow backup label = %v", done.Label)
	}

	if s.scalar(`SELECT count(*) FROM backups WHERE source = 'workflow'`) != 1 {
		t.Fatal("workflow backup step created more than one backup")
	}

	// Simulate a server that died after the backup was created but before the step finished. The resumed run keeps
	// the same workflow key and adopts the existing backup.
	if _, err := s.Pool.Exec(s.Context(), `
		UPDATE workflow_runs SET state = 'running', finished_at = NULL, code = NULL, message = NULL,
			claimed_until = now() - interval '1 minute'
		WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Pool.Exec(s.Context(), `
		UPDATE workflow_run_steps SET state = 'pending', code = NULL, message = NULL, finished_at = NULL
		WHERE run_id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Pool.Exec(s.Context(), `
		UPDATE workflow_instance_results SET state = 'pending', code = NULL, message = NULL, finished_at = NULL
		WHERE run_id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}

	s.waitFor("resumed workflow backup run", 60*time.Second, func() bool {
		var state string

		err := s.Pool.QueryRow(s.Context(), "SELECT state FROM workflow_runs WHERE id = $1", run.ID).Scan(&state)

		return err == nil && state == "succeeded"
	})

	var resumedID uuid.UUID

	if err := s.Pool.QueryRow(s.Context(), `
		SELECT backup_id FROM workflow_instance_results
		WHERE run_id = $1 AND position = 0 AND instance_id = $2`, run.ID, s.instance).Scan(&resumedID); err != nil {
		t.Fatal(err)
	}

	if resumedID != backupID {
		t.Fatalf("resumed result backup = %s, want %s", resumedID, backupID)
	}

	if count := s.scalar(`SELECT count(*) FROM backups WHERE source = 'workflow'`); count != 1 {
		t.Fatalf("resumed workflow run created %d backups, want 1", count)
	}
}
